package target

import (
	"context"
	"errors"
	"math"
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
	bookId    int
	readId    *int
	status    int
	pages     int
	progress  float32
	startTime *time.Time
	edition   int
}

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
		privacy = me[0].GetAccount_privacy_setting_id()
	}
	t.privacy = &privacy
	t.log.Debug().Int("privacySettingId", privacy).Msg("Hardcover account privacy setting")
	return privacy, nil
}

func (t HardcoverTarget) GetToken() string {
	return config.Get().String("target.hardcover.token")
}

func (t HardcoverTarget) ShouldProcess(book source.BookContext) bool {
	id := book.Current.HardcoverID
	if id == nil {
		return false
	}
	if *id == "" {
		return false
	}
	return true
}

// Yes this is absolutely horrible, but the generated code is horrible too...
func (t *HardcoverTarget) getCurrentBookProgress(slug string) (*hardcoverProgress, error) {
	current, err := hardcover.GetUserBooksBySlug(t.ctx, t.getClient(), slug)
	if err != nil {
		return nil, err
	}
	me := current.Me[0]
	userBooks := me.User_books

	if len(userBooks) == 0 {
		return nil, errors.New("Book not found in User Books - Skipping")
	}
	userBook := userBooks[0]
	status := userBook.Status_id
	reads := userBook.User_book_reads
	pages := userBook.Edition.Pages
	bookId := userBook.Book_id
	result := hardcoverProgress{
		bookId:  bookId,
		status:  status,
		pages:   pages,
		edition: userBook.Edition.Id,
	}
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

	result.startTime = &read.Started_at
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
	startTime time.Time,
) error {
	finishTime := time.Now()
	ctx := t.ctx
	client := t.getClient()
	_, err := hardcover.FinishBookProgress(
		ctx,
		client,
		readId,
		pages,
		edition,
		startTime,
		finishTime,
	)
	if err != nil {
		return err
	}
	_, err = hardcover.ChangeBookStatus(ctx, client, bookId, 3, privacy) // finished
	return err
}

func (t *HardcoverTarget) startProgress(bookId, pages, edition, status, privacy int) error {
	startTime := time.Now()
	ctx := t.ctx
	client := t.getClient()
	if status != 2 { // in progress
		_, err := hardcover.ChangeBookStatus(ctx, client, bookId, 2, privacy)
		if err != nil {
			return err
		}
	}
	_, err := hardcover.StartBookProgress(ctx, client, bookId, pages, edition, startTime)
	return err
}

// UpdateReadStatus brings Hardcover in line with the local progress. It
// returns whether the book needed updating (true also for the mutations
// dry-run would have sent), and any error encountered.
func (t *HardcoverTarget) UpdateReadStatus(book source.BookContext) (bool, error) {
	slug := book.Current.HardcoverID
	localProgressPointer := book.Current.ProgressPercent
	if localProgressPointer == nil {
		// no error, but nothing to update as we have no progress
		t.log.Debug().
			Str("book", book.Current.BookName).
			Msg("No progress reported")
		return false, nil
	}
	localProgress := *localProgressPointer
	bookProgress, err := t.getCurrentBookProgress(*slug)
	if err != nil {
		return false, err
	}
	// round to 0 decimal places to match the source progress
	remoteProgress := math.Round(float64(bookProgress.progress))
	log := t.log.With().Str("book", book.Current.BookName).Logger()

	if localProgress <= remoteProgress {
		summary(log, localProgress, remoteProgress).Msg("Up to date")
		return false, nil
	}
	// the writes below may create the book on the account, which
	// inherits the account's privacy setting
	privacy, err := t.getPrivacySetting()
	if err != nil {
		return true, err
	}
	pages := float64(bookProgress.pages)
	progress := float64(localProgress / 100)
	newPagesCount := int(math.Round(pages * progress))
	startTime := time.Now()
	if bookProgress.startTime != nil {
		startTime = *bookProgress.startTime
	}

	// one info line per book carries the outcome; anything more
	// detailed belongs to debug level
	if bookProgress.readId != nil {
		if progress == 1 { // 100%
			if t.DryRun {
				summary(log, localProgress, remoteProgress).Int("pages", newPagesCount).Msg("Would finish book")
				return true, nil
			}
			err := t.finishProgress(
				*bookProgress.readId,
				bookProgress.bookId,
				newPagesCount,
				bookProgress.edition,
				privacy,
				startTime,
			)
			if err != nil {
				log.Error().Err(err).Msg("error finishing book")
				return true, err
			}
			summary(log, localProgress, remoteProgress).Int("pages", newPagesCount).Msg("Finished book")
			return true, nil
		}
		if t.DryRun {
			summary(log, localProgress, remoteProgress).Int("pages", newPagesCount).Msg("Would update progress")
			return true, nil
		}
		err = t.updateProgress(*bookProgress.readId, bookProgress.bookId, newPagesCount, bookProgress.edition, bookProgress.status, privacy, startTime)
		if err != nil {
			log.Error().Err(err).Msg("error updating progress")
			return true, err
		}
		summary(log, localProgress, remoteProgress).Int("pages", newPagesCount).Msg("Updated progress")
		return true, nil
	}
	if t.DryRun {
		summary(log, localProgress, remoteProgress).Int("pages", newPagesCount).Msg("Would start progress")
		return true, nil
	}
	err = t.startProgress(bookProgress.bookId, newPagesCount, bookProgress.edition, bookProgress.status, privacy)
	if err != nil {
		log.Error().Err(err).Msg("error starting progress")
		return true, err
	}
	summary(log, localProgress, remoteProgress).Int("pages", newPagesCount).Msg("Started progress")

	return true, nil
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
