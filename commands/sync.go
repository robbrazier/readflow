package commands

import (
	"context"
	"fmt"
	"slices"

	"github.com/RobBrazier/readflow/internal/config"
	"github.com/RobBrazier/readflow/internal/source"
	"github.com/RobBrazier/readflow/internal/sync"
	"github.com/RobBrazier/readflow/internal/target"
	"github.com/rs/zerolog/log"
	"github.com/urfave/cli/v3"
)

var (
	ALLOWED_SOURCES = []string{"database", "cwa"}
	ALLOWED_TARGETS = []string{"anilist", "hardcover"}
)

func validateAllowedValues(flag string, in, allowed []string) error {
	logger := log.Fatal().Strs("allowed", allowed)
	if len(in) == 0 {
		logger.Msgf("At least one %s must be provided", flag)
		return fmt.Errorf("at least one value must be provided. Allowed values: %s", allowed)
	}
	for _, val := range in {
		if slices.Contains(allowed, val) {
			continue
		}
		logger.Str("invalid", val).Msgf("Invalid %s", flag)
	}
	return nil
}

func SyncCommand() *cli.Command {
	return &cli.Command{
		Name: "sync",
		Flags: []cli.Flag{
			&cli.StringFlag{
				Name:    "source",
				Aliases: []string{"s"},
				Value:   "database",
				Usage:   fmt.Sprintf("Allowed values: %s", ALLOWED_SOURCES),
				Action: func(ctx context.Context, c *cli.Command, s string) error {
					return config.Set("source.enabled", s)
				},
			},
			&cli.StringSliceFlag{
				Name:    "target",
				Aliases: []string{"t"},
				Value:   []string{"hardcover"},
				Usage:   fmt.Sprintf("Allowed values: %s", ALLOWED_TARGETS),
				Action: func(ctx context.Context, c *cli.Command, s []string) error {
					return config.Set("target.enabled", s)
				},
			},
			&cli.IntFlag{
				Name:    "days",
				Aliases: []string{"sync-days", "d"},
				Value:   7,
				Action: func(ctx context.Context, c *cli.Command, i int) error {
					return config.Set("sync.days", i)
				},
			},
			&cli.BoolFlag{
				Name:    "dry-run",
				Aliases: []string{"n"},
				Usage:   "Log what would be synced without making any changes",
				Action: func(ctx context.Context, c *cli.Command, b bool) error {
					return config.Set("sync.dryrun", b)
				},
			},
			&cli.BoolFlag{
				Name:    "quiet",
				Aliases: []string{"q"},
				Usage:   "Hide the per-book up-to-date lines; the summary and any changes still log",
				Action: func(ctx context.Context, c *cli.Command, b bool) error {
					return config.Set("sync.quiet", b)
				},
			},
		},
		Action: func(ctx context.Context, c *cli.Command) error {
			days := config.Get().Int("sync.days")
			dryRun := config.Get().Bool("sync.dryrun")
			quiet := config.Get().Bool("sync.quiet")
			sourceName := config.Source()
			if err := validateAllowedValues("source", []string{sourceName}, ALLOWED_SOURCES); err != nil {
				return err
			}
			targets := config.Get().Strings("target.enabled")
			if err := validateAllowedValues("target", targets, ALLOWED_TARGETS); err != nil {
				return err
			}
			log.Info().
				Str("source", sourceName).
				Strs("targets", targets).
				Int("days", days).
				Bool("dryRun", dryRun).
				Bool("quiet", quiet).
				Msg("running with config")

			availableSources := source.GetSources(days)
			availableTargets := target.GetTargets(ctx, dryRun, quiet)

			enabledSource := availableSources[sourceName]
			var enabledTargets []target.SyncTarget

			// iterate the config order, not the map, so the
			// targets are deterministic
			for _, key := range targets {
				if val, ok := availableTargets[key]; ok {
					enabledTargets = append(enabledTargets, val)
				}
			}

			action := sync.NewSyncAction(enabledSource, enabledTargets, dryRun)
			err := action.Sync()
			if err != nil {
				return err
			}

			return nil
		},
	}
}
