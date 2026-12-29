package target

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/Khan/genqlient/graphql"
	"github.com/RobBrazier/readflow/internal/config"
	"github.com/RobBrazier/readflow/internal/source"
	"github.com/RobBrazier/readflow/internal/target/hardcover"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

//go:generate go tool genqlient ../../schemas/hardcover/genqlient.yaml

type HardcoverTarget struct {
	Target
	GraphQLTarget
	ctx    context.Context
	client graphql.Client
	// the account's privacy setting, fetched once per run and passed to
	// the writes that create books, so readflow follows the user's choice
	privacy *int
	log     zerolog.Logger
}

type hardcoverProgress struct {
	bookId     int
	userBookId int
	readId     *int
	status     int
	pages      int
	progress   float32
	startTime  *time.Time
	edition    int
}

// ErrNotTracked: the book has hardcover identifiers, but the account
// doesn't track it, so there is nothing to update
var ErrNotTracked = errors.New("book is not tracked on this target")

func (t *HardcoverTarget) getClient() graphql.Client {
	if t.client == nil {
		t.client = t.GraphQLTarget.getClient(t.ApiUrl, t.GetToken())
	}
	return t.client
}

// getPrivacySetting returns the account's privacy setting id, fetched once
// per run; the account defaults to public (1) when it can't be read, the
// same fallback calibre-web-automated uses
func (t *HardcoverTarget) getPrivacySetting() (int, error) {
	if t.privacy != nil {
		return *t.privacy, nil
	}
	response, err := hardcover.GetAccountPrivacy(t.ctx, t.getClient())
	if err != nil {
		return 0, err
	}
	privacy := 1
	if me := response.GetMe(); len(me) > 0 {
		privacy = me[0].GetAccountPrivacySettingId()
	}
	t.privacy = &privacy
	t.log.Debug().Int("privacySettingId", privacy).Msg("Hardcover account privacy setting")
	return privacy, nil
}

func (t HardcoverTarget) GetToken() string {
	return config.Get().String("target.hardcover.token")
}

// hardcoverIdentifiers holds the hardcover identifiers a calibre book
// can carry: numeric book and edition ids (hardcover-id, hardcover-edition)
// and the legacy hardcover slug
type hardcoverIdentifiers struct {
	bookID    *int
	editionID *int
	slug      *string
}

func (i hardcoverIdentifiers) present() bool {
	return i.bookID != nil || i.editionID != nil || i.slug != nil
}

// parseHardcoverIdentifiers reads the identifier values into numbers where
// they should be numeric; anything unparseable is dropped with a warning so
// a typo in one identifier doesn't take the whole book out of sync
func (t *HardcoverTarget) parseHardcoverIdentifiers(book source.Book) hardcoverIdentifiers {
	ids := hardcoverIdentifiers{slug: book.HardcoverSlug}
	raw := map[string]*string{
		"hardcover-id":      book.HardcoverBookID,
		"hardcover-edition": book.HardcoverEditionID,
	}
	for identifier, value := range raw {
		if value == nil || strings.TrimSpace(*value) == "" {
			continue
		}
		parsed, err := strconv.Atoi(strings.TrimSpace(*value))
		if err != nil {
			t.log.Warn().
				Str("identifier", identifier).
				Str("value", *value).
				Msg("Expected a number for the hardcover identifier - ignoring it")
			continue
		}
		switch identifier {
		case "hardcover-id":
			ids.bookID = &parsed
		case "hardcover-edition":
			ids.editionID = &parsed
		}
	}
	return ids
}

func (t HardcoverTarget) ShouldProcess(book source.BookContext) bool {
	ids := t.parseHardcoverIdentifiers(book.Current)
	return ids.present()
}

// getCurrentBookProgress looks up the user's book, matching on whichever
// identifiers the calibre book carries. Edition and book id are preferred;
// with both, either may match, since a user has a book once, in the edition
// they picked, which may not be ours
func (t *HardcoverTarget) getCurrentBookProgress(ids hardcoverIdentifiers) (*hardcoverProgress, error) {
	ctx := t.ctx
	client := t.getClient()

	var books []hardcover.UserBook
	var err error
	switch {
	case ids.editionID != nil && ids.bookID != nil:
		response, lookupErr := hardcover.GetUserBookByEditionAndBookId(ctx, client, *ids.editionID, *ids.bookID)
		err = lookupErr
		if err == nil {
			books = hardcover.AsUserBooks(response.GetMe()[0].GetUserBooks())
		}
	case ids.editionID != nil:
		response, lookupErr := hardcover.GetUserBookByEdition(ctx, client, *ids.editionID)
		err = lookupErr
		if err == nil {
			books = hardcover.AsUserBooks(response.GetMe()[0].GetUserBooks())
		}
	case ids.bookID != nil:
		response, lookupErr := hardcover.GetUserBookByBookId(ctx, client, *ids.bookID)
		err = lookupErr
		if err == nil {
			books = hardcover.AsUserBooks(response.GetMe()[0].GetUserBooks())
		}
	default:
		response, lookupErr := hardcover.GetUserBookBySlug(ctx, client, *ids.slug)
		err = lookupErr
		if err == nil {
			books = hardcover.AsUserBooks(response.GetMe()[0].GetUserBooks())
		}
	}
	if err != nil {
		return nil, err
	}
	if len(books) == 0 {
		return nil, ErrNotTracked
	}
	userBook := books[0]

	result := hardcoverProgress{
		bookId:     userBook.GetBookId(),
		userBookId: userBook.GetId(),
		status:     userBook.GetStatusId(),
		pages:      userBook.GetEdition().Pages,
		edition:    userBook.GetEdition().Id,
	}

	reads := userBook.GetUserBookReads()
	if len(reads) == 0 {
		// book hasn't been started yet - assuming 0 progress
		return &result, nil
	}
	read := reads[0]
	id := read.Id
	result.readId = &id
	if read.Edition.Id != 0 {
		result.edition = read.Edition.Id
		result.pages = read.Edition.Pages
	}

	result.startTime = &read.StartedAt
	progress := read.Progress
	result.progress = progress
	return &result, nil
}

func (t *HardcoverTarget) updateProgress(
	readId, bookId, pages, edition, status, privacy int,
	startTime time.Time,
) error {
	ctx := t.ctx
	client := t.getClient()
	if status != 2 { // in progress
		_, err := hardcover.ChangeBookStatus(ctx, client, bookId, 2, privacy)
		if err != nil {
			return err
		}
	}
	_, err := hardcover.UpdateBookProgress(ctx, client, readId, pages, edition, startTime)
	return err
}

func (t *HardcoverTarget) finishProgress(
	readId, bookId, pages, edition, privacy int,
	startTime, finishedAt time.Time,
) error {
	ctx := t.ctx
	client := t.getClient()
	_, err := hardcover.FinishBookProgress(
		ctx,
		client,
		readId,
		pages,
		edition,
		startTime,
		finishedAt,
	)
	if err != nil {
		return err
	}
	_, err = hardcover.ChangeBookStatus(ctx, client, bookId, 3, privacy) // finished
	return err
}

func (t *HardcoverTarget) startProgress(bookId, userBookId, pages, edition, status, privacy int, startTime time.Time) error {
	ctx := t.ctx
	client := t.getClient()
	if status != 2 { // in progress
		_, err := hardcover.ChangeBookStatus(ctx, client, bookId, 2, privacy)
		if err != nil {
			return err
		}
	}
	// the read hangs off the user's book, not the book itself
	_, err := hardcover.StartBookProgress(ctx, client, userBookId, pages, edition, startTime)
	return err
}

// resolveBookID works out which Hardcover book a calibre book refers to
// when the account doesn't track it yet: the hardcover-id identifier is
// used directly, and otherwise the book is looked up by its edition id
// or slug. It returns 0 when nothing resolves to a book id
func (t *HardcoverTarget) resolveBookID(ids hardcoverIdentifiers) (int, error) {
	ctx := t.ctx
	client := t.getClient()
	switch {
	case ids.bookID != nil:
		return *ids.bookID, nil
	case ids.editionID != nil:
		response, err := hardcover.GetBookIdByEdition(ctx, client, *ids.editionID)
		if err != nil {
			return 0, err
		}
		if editions := response.GetEditions(); len(editions) > 0 {
			return editions[0].GetBookId(), nil
		}
	case ids.slug != nil:
		response, err := hardcover.GetBookIdBySlug(ctx, client, *ids.slug)
		if err != nil {
			return 0, err
		}
		if books := response.GetBooks(); len(books) > 0 {
			return books[0].GetId(), nil
		}
	}
	return 0, nil
}

// startTracking adds a book the account doesn't track yet: it creates the
// user's book with the account's privacy setting and the status matching
// the local progress, then records that progress as the first read, so
// the next run finds and updates the book like any other. The read's
// dates come from the source when it knows them
func (t *HardcoverTarget) startTracking(book source.Book, ids hardcoverIdentifiers, localProgress float64) (Outcome, error) {
	log := t.log.With().Str("book", book.BookName).Logger()

	bookID, err := t.resolveBookID(ids)
	if err != nil {
		return OutcomeUpdated, err
	}
	if bookID == 0 {
		log.Warn().Msg("No hardcover-id and the book could not be found by edition or slug - cannot start tracking it")
		return OutcomeSkipped, nil
	}

	if t.DryRun {
		log.Info().Float64("local", localProgress).Msg("Would add book to Hardcover")
		return OutcomeUpdated, nil
	}

	// adding the book creates it on the account, which inherits
	// the account's privacy setting
	privacy, err := t.getPrivacySetting()
	if err != nil {
		return OutcomeUpdated, err
	}

	status := 2 // in progress
	if localProgress >= 100 {
		status = 3 // finished
	}
	editionID := 0
	if ids.editionID != nil {
		editionID = *ids.editionID
	}
	created, err := hardcover.TrackUserBook(t.ctx, t.getClient(), bookID, editionID, status, privacy)
	if err != nil {
		log.Error().Err(err).Msg("error adding book to Hardcover")
		return OutcomeUpdated, err
	}
	insert := created.GetInsertUserBook()
	userBook := insert.GetUserBook()
	if userBook.GetId() == 0 {
		err = fmt.Errorf("hardcover refused to add the book: %s", insert.GetError())
		log.Error().Err(err).Msg("error adding book to Hardcover")
		return OutcomeUpdated, err
	}

	// the progress lives on a read of the user's book; the edition
	// comes back on the created book, so page counts work even when
	// the calibre book only knew the hardcover-id. The read starts
	// when the source says reading started, not now
	edition := userBook.GetEdition().Id
	pages := int(math.Round(float64(userBook.GetEdition().Pages) * (localProgress / 100)))
	startedAt := time.Now()
	if started := sourceStarted(book); !started.IsZero() {
		startedAt = started
	}
	started, err := hardcover.StartBookProgress(t.ctx, t.getClient(), userBook.GetId(), pages, edition, startedAt)
	if err != nil {
		log.Error().Err(err).Msg("error starting progress")
		return OutcomeUpdated, err
	}

	if localProgress >= 100 {
		// the book was created as finished, so only the read
		// needs closing
		finishedAt := time.Now()
		if finished := sourceFinished(book); !finished.IsZero() {
			finishedAt = finished
		}
		readId := started.InsertUserBookRead.Id
		_, err = hardcover.FinishBookProgress(t.ctx, t.getClient(), readId, pages, edition, startedAt, finishedAt)
		if err != nil {
			log.Error().Err(err).Msg("error finishing book")
			return OutcomeUpdated, err
		}
	}

	summary(log, localProgress, 0).Int("pages", pages).Msg("Added book to Hardcover")
	return OutcomeUpdated, nil
}

// UpdateReadStatus brings Hardcover in line with the local progress. It
// returns the outcome, and any error encountered.
func (t *HardcoverTarget) UpdateReadStatus(book source.BookContext) (Outcome, error) {
	localProgressPointer := book.Current.ProgressPercent
	if localProgressPointer == nil {
		// no error, but nothing to update as we have no progress
		t.log.Debug().
			Str("book", book.Current.BookName).
			Msg("No progress reported")
		return OutcomeSkipped, nil
	}
	localProgress := *localProgressPointer
	ids := t.parseHardcoverIdentifiers(book.Current)
	bookProgress, err := t.getCurrentBookProgress(ids)
	if err != nil {
		if errors.Is(err, ErrNotTracked) {
			// the book isn't on the account yet - add it, and the
			// next run will find and update it like any other
			return t.startTracking(book.Current, ids, localProgress)
		}
		return OutcomeUpdated, err
	}
	// round to 0 decimal places to match the source progress
	remoteProgress := math.Round(float64(bookProgress.progress))
	log := t.log.With().Str("book", book.Current.BookName).Logger()

	if localProgress <= remoteProgress {
		summary(log, localProgress, remoteProgress).Msg("Up to date")
		return OutcomeUpToDate, nil
	}
	// the writes below may create the book on the account, which
	// inherits the account's privacy setting
	privacy, err := t.getPrivacySetting()
	if err != nil {
		return OutcomeUpdated, err
	}
	pages := float64(bookProgress.pages)
	progress := float64(localProgress / 100)
	newPagesCount := int(math.Round(pages * progress))
	// the read times come from the source when it knows them: a read
	// that doesn't exist yet starts when the user started reading (or
	// when progress last changed), an in-progress update keeps the
	// remote start, and finishing uses the source's finished time
	startTime := time.Now()
	if bookProgress.startTime != nil {
		startTime = *bookProgress.startTime
	}
	if started := sourceStarted(book.Current); !started.IsZero() {
		if bookProgress.readId == nil || localProgress >= 100 {
			startTime = started
		}
	}
	finishedAt := time.Now()
	if finished := sourceFinished(book.Current); !finished.IsZero() {
		finishedAt = finished
	}

	// one info line per book carries the outcome; anything more
	// detailed belongs to debug level
	if bookProgress.readId != nil {
		if progress == 1 { // 100%
			if t.DryRun {
				summary(log, localProgress, remoteProgress).Int("pages", newPagesCount).Msg("Would finish book")
				return OutcomeUpdated, nil
			}
			err := t.finishProgress(
				*bookProgress.readId,
				bookProgress.bookId,
				newPagesCount,
				bookProgress.edition,
				privacy,
				startTime,
				finishedAt,
			)
			if err != nil {
				log.Error().Err(err).Msg("error finishing book")
				return OutcomeUpdated, err
			}
			summary(log, localProgress, remoteProgress).Int("pages", newPagesCount).Msg("Finished book")
			return OutcomeUpdated, nil
		}
		if t.DryRun {
			summary(log, localProgress, remoteProgress).Int("pages", newPagesCount).Msg("Would update progress")
			return OutcomeUpdated, nil
		}
		err = t.updateProgress(*bookProgress.readId, bookProgress.bookId, newPagesCount, bookProgress.edition, bookProgress.status, privacy, startTime)
		if err != nil {
			log.Error().Err(err).Msg("error updating progress")
			return OutcomeUpdated, err
		}
		summary(log, localProgress, remoteProgress).Int("pages", newPagesCount).Msg("Updated progress")
		return OutcomeUpdated, nil
	}
	if t.DryRun {
		summary(log, localProgress, remoteProgress).Int("pages", newPagesCount).Msg("Would start progress")
		return OutcomeUpdated, nil
	}
	err = t.startProgress(bookProgress.bookId, bookProgress.userBookId, newPagesCount, bookProgress.edition, bookProgress.status, privacy, startTime)
	if err != nil {
		log.Error().Err(err).Msg("error starting progress")
		return OutcomeUpdated, err
	}
	summary(log, localProgress, remoteProgress).Int("pages", newPagesCount).Msg("Started progress")

	return OutcomeUpdated, nil
}

// summary is the single info line each book gets per target; local and
// remote progress on every line makes up-to-date decisions visible
func summary(log zerolog.Logger, local, remote float64) *zerolog.Event {
	return log.Info().Float64("local", local).Float64("remote", remote)
}

func NewHardcoverTarget(ctx context.Context, dryRun bool) SyncTarget {
	name := "hardcover"
	logger := log.With().Str("target", name).Logger()
	target := &HardcoverTarget{
		ctx:    ctx,
		log:    logger,
		Target: Target{Name: name, ApiUrl: "https://api.hardcover.app/v1/graphql", DryRun: dryRun},
	}
	return target
}
