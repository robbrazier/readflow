package sync

import (
	"sync"

	"github.com/RobBrazier/readflow/internal/source"
	"github.com/RobBrazier/readflow/internal/target"
	"github.com/rs/zerolog/log"
)

type SyncResult struct {
	Name string
}

type SyncAction interface {
	Sync() ([]SyncResult, error)
}

type syncAction struct {
	targets []target.SyncTarget
	source  source.Source
	dryRun  bool
}

func (a *syncAction) Sync() ([]SyncResult, error) {
	if a.dryRun {
		log.Info().Msg("Running sync (dry run - no changes will be made)")
	} else {
		log.Info().Msg("Running sync")
	}
	recentReads, err := a.source.GetRecentReads()
	var result []SyncResult
	if err != nil {
		return result, err
	}
	var wg sync.WaitGroup
	for _, t := range a.targets {
		wg.Add(1)
		go a.processTarget(t, recentReads, &wg)
	}

	wg.Wait()
	return result, nil
}

func (a *syncAction) processTarget(
	t target.SyncTarget,
	reads []source.BookContext,
	wg *sync.WaitGroup,
) {
	defer wg.Done()
	for _, book := range reads {
		name := book.Current.BookName
		log := log.With().Str("target", t.GetName()).Str("book", name).Logger()
		if !t.ShouldProcess(book) {
			log.Debug().Msg("Skipping processing of ineligible book")
			continue
		}
		if a.dryRun {
			// show what would happen, but don't touch the target's API
			event := log.Info()
			if book.Current.ProgressPercent != nil {
				event = event.Float64("progress", *book.Current.ProgressPercent)
			}
			event.Msg("Would update reading status")
			continue
		}
		log.Info().Msg("Processing")
		err := t.UpdateReadStatus(book)
		if err != nil {
			log.Error().Err(err).Msg("failed to update reading status")
		}
	}
}

func NewSyncAction(enabledSource source.Source, targets []target.SyncTarget, dryRun bool) SyncAction {
	return &syncAction{
		targets: targets,
		source:  enabledSource,
		dryRun:  dryRun,
	}
}
