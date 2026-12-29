package config

import (
	"testing"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
)

// the deprecation warnings go to the global logger; mute it for the test
func muteLogger() {
	log.Logger = zerolog.Nop()
}

func TestLegacyEnvironmentVariablesStillMap(t *testing.T) {
	muteLogger()

	t.Setenv("SOURCE", "cwa")
	t.Setenv("SYNC_DAYS", "3")
	t.Setenv("DRY_RUN", "1")
	t.Setenv("TOKEN_HARDCOVER", "token-value")
	t.Setenv("READFLOW_TARGETS", "anilist")

	Load("")

	if source := Source(); source != "cwa" {
		t.Errorf("expected source.enabled to be cwa, got %q", source)
	}
	if days := Get().Int("sync.days"); days != 3 {
		t.Errorf("expected sync.days to be 3, got %d", days)
	}
	if !Get().Bool("sync.dryrun") {
		t.Error("expected sync.dryrun to be true")
	}
	if token := Get().String("target.hardcover.token"); token != "token-value" {
		t.Errorf("expected hardcover token to be set, got %q", token)
	}
	// the prefixed form takes precedence over the deprecated unprefixed one
	if targets := Get().Strings("target.enabled"); len(targets) != 1 || targets[0] != "anilist" {
		t.Errorf("expected target.enabled to be [anilist], got %v", targets)
	}
}

func TestPrefixedEnvironmentVariables(t *testing.T) {
	muteLogger()

	t.Setenv("READFLOW_SOURCE", "cwa")
	t.Setenv("READFLOW_SYNC_DAYS", "14")

	Load("")

	if source := Source(); source != "cwa" {
		t.Errorf("expected source.enabled to be cwa, got %q", source)
	}
	if days := Get().Int("sync.days"); days != 14 {
		t.Errorf("expected sync.days to be 14, got %d", days)
	}
}

func TestLegacyListFormOfSource(t *testing.T) {
	muteLogger()

	// earlier versions configured source.enabled as a list; the first
	// entry is used and a warning points at the single-value form
	t.Setenv("READFLOW_SOURCE", "cwa,database")

	Load("")

	if source := Source(); source != "cwa" {
		t.Errorf("expected the first entry of a list to be used, got %q", source)
	}
}
