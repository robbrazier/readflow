package target

import (
	"context"
	"fmt"
	"math"
	"strconv"
	"time"

	"github.com/Khan/genqlient/graphql"
	"github.com/RobBrazier/readflow/internal/config"
	"github.com/RobBrazier/readflow/internal/source"
	"github.com/RobBrazier/readflow/internal/target/anilist"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

//go:generate go tool genqlient ../../schemas/anilist/genqlient.yaml

type AnilistTarget struct {
	GraphQLTarget
	Target
	client graphql.Client
	ctx    context.Context
	// media state prefetched by Prepare, keyed by anilist id, so the
	// per-book pass needs no lookups
	media map[int]anilist.GetMediaByIdsPageMedia
	log   zerolog.Logger
}

// the Page query's perPage maximum, so a run's lookups fit in as few
// requests as the API allows
const anilistPerPage = 50

func dereferenceDefault[T any](pointer *T, defaultValue T) T {
	if pointer == nil {
		return defaultValue
	}
	return *pointer
}

// fuzzyDate converts a timestamp into Anilist's fuzzy date input; nil
// when the time is unknown, which leaves whatever Anilist has alone
func fuzzyDate(t time.Time) *anilist.FuzzyDateInput {
	if t.IsZero() {
		return nil
	}
	return &anilist.FuzzyDateInput{
		Year:  t.Year(),
		Month: int(t.Month()),
		Day:   t.Day(),
	}
}

func fuzzyDateString(date *anilist.FuzzyDateInput) string {
	return fmt.Sprintf("%04d-%02d-%02d", date.Year, date.Month, date.Day)
}

func (t *AnilistTarget) getClient() graphql.Client {
	if t.client == nil {
		t.client = t.GraphQLTarget.getClient(t.ApiUrl, t.GetToken())
	}
	return t.client
}

func (t AnilistTarget) GetToken() string {
	// note: the anilist token is read from target.anilist.token;
	// this used to point at the hardcover token by mistake
	return config.Get().String("target.anilist.token")
}

func (t AnilistTarget) ShouldProcess(book source.BookContext) bool {
	id := book.Current.AnilistID
	if id == nil {
		return false
	}
	if *id == "" {
		return false
	}
	return true
}

func (t *AnilistTarget) getLocalVolumes(book source.Book, maxVolumes int) int {
	// lets just assume it's volume 1 if the pointer is null (i.e. no series)
	volume := dereferenceDefault(book.BookSeriesIndex, 1)

	if maxVolumes > 0 && volume > maxVolumes {
		t.log.Warn().
			Str("book", book.BookName).
			Int("volume", volume).
			Int("max", maxVolumes).
			Msg("Volume number exceeds the volume count on anilist - capping value")
	}

	return volume
}

func (t *AnilistTarget) getLocalChapters(book source.BookContext) (current int, previous int) {
	currentVolumeChapters := dereferenceDefault(book.Current.ChapterCount, 0)
	previousVolumeChapters := 0
	if len(book.Previous) > 0 {
		for _, book := range book.Previous {
			previousVolumeChapters += dereferenceDefault(book.ChapterCount, 0)
		}
	}
	return currentVolumeChapters, previousVolumeChapters
}

func (t *AnilistTarget) getEstimatedNewChapterCount(book source.BookContext, maxChapters int) int {
	chapter, localPreviousChapters := t.getLocalChapters(book)

	progress := dereferenceDefault(book.Current.ProgressPercent, 0.0) / 100
	latestVolumeChapter := int(math.Round(float64(chapter) * progress))

	estimatedChapter := localPreviousChapters + latestVolumeChapter

	log := t.log.With().Str("book", book.Current.BookName).Logger()

	log.Debug().
		Float64("progress", progress).
		Int("chapter", estimatedChapter).
		Msg("Estimated current chapter")

	if maxChapters > 0 && estimatedChapter > maxChapters {
		log.Warn().
			Int("estimated", estimatedChapter).
			Int("max", maxChapters).
			Msg("Estimated chapter exceeds the chapter count on anilist - capping value")
		estimatedChapter = maxChapters
	}

	return estimatedChapter
}

// Prepare prefetches the media state of every eligible book, paging
// through the batched Media query (50 per request) so the per-book pass
// is lookup-free
func (t *AnilistTarget) Prepare(books []source.BookContext) error {
	t.media = map[int]anilist.GetMediaByIdsPageMedia{}

	ids := []int{}
	for _, book := range books {
		if book.Current.AnilistID == nil || *book.Current.AnilistID == "" {
			continue
		}
		if id, err := strconv.Atoi(*book.Current.AnilistID); err == nil {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}

	for page := 1; ; page++ {
		response, err := anilist.GetMediaByIds(t.ctx, t.getClient(), ids, page)
		if err != nil {
			return err
		}
		media := response.Page.Media
		for _, entry := range media {
			t.media[entry.GetId()] = entry
		}
		if len(media) < anilistPerPage {
			break
		}
	}
	t.log.Debug().
		Int("books", len(ids)).
		Int("found", len(t.media)).
		Msg("Prefetched anilist state")
	return nil
}

// UpdateReadStatus brings Anilist in line with the local progress. It
// returns whether the book needed updating (true also for the mutation
// dry-run would have sent), and any error encountered.
func (t *AnilistTarget) UpdateReadStatus(book source.BookContext) (Outcome, error) {
	anilistId, err := strconv.Atoi(*book.Current.AnilistID)
	if err != nil {
		t.log.Error().Str("id", *book.Current.AnilistID).Msg("Invalid anilist id")
		return OutcomeUpdated, err
	}
	// a miss means the id isn't a real media on Anilist
	current, ok := t.media[anilistId]
	if !ok {
		return OutcomeUpdated, fmt.Errorf("anilist: media %d not found", anilistId)
	}

	bookName := book.Current.BookName
	title := current.Title.UserPreferred
	maxVolumes := current.Volumes
	maxChapters := current.Chapters
	status := current.MediaListEntry.Status
	entryExisted := status != ""

	remoteVolumes := current.MediaListEntry.ProgressVolumes
	remoteChapters := current.MediaListEntry.Progress

	localVolumes := t.getLocalVolumes(book.Current, maxVolumes)
	estimatedChapter := t.getEstimatedNewChapterCount(book, maxChapters)

	log := t.log.With().Str("book", bookName).Logger()

	if localVolumes <= remoteVolumes && estimatedChapter <= remoteChapters {
		if !t.Quiet {
			log.Info().
				Str("title", title).
				Int("remoteVolume", remoteVolumes).
				Int("remoteChapter", remoteChapters).
				Msg("Up to date")
		}
		return OutcomeUpToDate, nil
	}
	// pushing progress means the book is being read again: paused, dropped
	// and planning entries (and entries not on the list at all) move back
	// to reading. Repeating entries keep their status (a re-read is already
	// active), and finishing a book still becomes completed below
	if status != anilist.MediaListStatusCurrent &&
		status != anilist.MediaListStatusRepeating &&
		status != anilist.MediaListStatusCompleted {
		status = anilist.MediaListStatusCurrent
	}
	if estimatedChapter == maxChapters {
		status = anilist.MediaListStatusCompleted
	}

	// dates come from the source when it knows them: an entry that
	// doesn't exist yet starts when the user started reading, and
	// finishing records the source's finished time; existing entries
	// keep their started date
	var startedAt, completedAt *anilist.FuzzyDateInput
	if !entryExisted {
		startedAt = fuzzyDate(sourceStarted(book.Current))
	}
	if status == anilist.MediaListStatusCompleted {
		completedAt = fuzzyDate(sourceFinished(book.Current))
	}

	// the single info line per book carries the outcome; the dates
	// show up when the source knows them
	logProgress := func(message string) {
		event := log.Info().
			Str("title", title).
			Str("status", string(status)).
			Int("volume", localVolumes).
			Int("chapter", estimatedChapter)
		if startedAt != nil {
			event.Str("startedAt", fuzzyDateString(startedAt))
		}
		if completedAt != nil {
			event.Str("completedAt", fuzzyDateString(completedAt))
		}
		event.Msg(message)
	}

	if t.DryRun {
		logProgress("Would update progress")
		return OutcomeUpdated, nil
	}

	_, err = anilist.UpdateProgress(t.ctx, t.getClient(), anilistId, estimatedChapter, localVolumes, status, startedAt, completedAt)
	if err != nil {
		log.Error().Err(err).Msg("error updating progress")
		return OutcomeUpdated, err
	}

	logProgress("Updated progress")

	return OutcomeUpdated, nil
}

func NewAnilistTarget(ctx context.Context, dryRun bool) SyncTarget {
	name := "anilist"
	logger := log.With().Str("target", name).Logger()
	target := &AnilistTarget{
		ctx:    ctx,
		log:    logger,
		Target: Target{Name: name, ApiUrl: "https://graphql.anilist.co", DryRun: dryRun},
	}
	return target
}
