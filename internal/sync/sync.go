package sync

import (
	"sync"

	"github.com/RobBrazier/readflow/internal/source"
	"github.com/RobBrazier/readflow/internal/target"
	"github.com/rs/zerolog/log"
)

type SyncAction interface {
	Sync() error
}

type syncAction struct {
	targets []target.SyncTarget
	source  source.Source
	dryRun  bool
}

func (a *syncAction) Sync() error {
	if a.dryRun {
		log.Info().Msg("Running sync (dry run - no changes will be made)")
	} else {
		log.Info().Msg("Running sync")
	}
	recentReads, err := a.source.GetRecentReads()
	if err != nil {
		return err
	}
	var wg sync.WaitGroup
	for _, t := range a.targets {
		wg.Add(1)
		go a.processTarget(t, recentReads, &wg)
	}

	wg.Wait()
	return nil
}

func (a *syncAction) processTarget(
	t target.SyncTarget,
	reads []source.BookContext,
	wg *sync.WaitGroup,
) {
	defer wg.Done()

	// the eligible books are prefetched in one batch, so the loop
	// below only does the per-book comparison and mutations
	eligible := make([]source.BookContext, 0, len(reads))
	for _, book := range reads {
		name := book.Current.BookName
		log := log.With().Str("target", t.GetName()).Str("book", name).Logger()
		if !t.ShouldProcess(book) {
			log.Debug().Msg("Skipping processing of ineligible book")
			continue
		}
		eligible = append(eligible, book)
	}

	updated, upToDate, failed, skipped := 0, 0, 0, 0
	skipped = len(reads) - len(eligible)
	if err := t.Prepare(eligible); err != nil {
		failed = len(eligible)
		log.Error().Err(err).Msg("failed to prefetch remote state")
	} else {
		for _, book := range eligible {
			name := book.Current.BookName
			log := log.With().Str("target", t.GetName()).Str("book", name).Logger()
			// the target logs the single summary line for this book, and
			// reports the outcome
			outcome, err := t.UpdateReadStatus(book)
			if err != nil {
				failed++
				log.Error().Err(err).Msg("failed to update reading status")
				continue
			}
			switch outcome {
			case target.OutcomeUpdated:
				updated++
			case target.OutcomeUpToDate:
				upToDate++
			case target.OutcomeSkipped:
				skipped++
			}
		}
	}

	log.Info().
		Str("target", t.GetName()).
		Int("books", len(reads)).
		Int("updated", updated).
		Int("upToDate", upToDate).
		Int("failed", failed).
		Int("skipped", skipped).
		Bool("dryRun", a.dryRun).
		Msg("Sync summary")
}

func NewSyncAction(enabledSource source.Source, targets []target.SyncTarget, dryRun bool) SyncAction {
	return &syncAction{
		targets: targets,
		source:  enabledSource,
		dryRun:  dryRun,
	}
}
