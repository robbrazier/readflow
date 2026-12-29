package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/knadh/koanf/parsers/toml/v2"
	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/providers/env/v2"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"
	gotoml "github.com/pelletier/go-toml/v2"
	"github.com/rs/zerolog/log"
)

const DELIMITER = "."

var k = koanf.New(DELIMITER)

func Load(filePath string) {
	_ = k.Load(confmap.Provider(map[string]any{
		"sync.days":      7,
		"sync.dryrun":    false,
		"source.enabled": "database",
		"target.enabled": []string{"hardcover"},
	}, DELIMITER), nil)

	_, statErr := os.Stat(filePath)
	fileExists := statErr == nil
	if fileExists {
		log.Info().Str("file", filePath).Msg("reading config from file")
		if err := k.Load(file.Provider(filePath), toml.Parser()); err != nil {
			log.Fatal().Err(err).Msgf("error loading config file: %s", filePath)
		}
	} else if filePath != "" {
		log.Debug().Str("file", filePath).Msg("no config file found")
	}

	// deprecated, unprefixed environment variables - still mapped so existing
	// deployments keep working, but each use logs a warning pointing at the
	// READFLOW_ prefixed replacement
	_ = k.Load(env.Provider(DELIMITER, env.Opt{
		TransformFunc: func(k, v string) (string, any) {
			legacy := map[string]struct {
				key         string
				replacement string
				list        bool
			}{
				"SOURCE":              {"source.enabled", "READFLOW_SOURCE", false},
				"TARGETS":             {"target.enabled", "READFLOW_TARGETS", true},
				"SYNC_DAYS":           {"sync.days", "READFLOW_SYNC_DAYS", false},
				"DRY_RUN":             {"sync.dryrun", "READFLOW_SYNC_DRYRUN", false},
				"COLUMN_CHAPTER":      {"source.database.chapter_column", "READFLOW_SOURCE_DATABASE_CHAPTER_COLUMN", false},
				"DATABASE_CALIBRE":    {"source.database.calibre", "READFLOW_SOURCE_DATABASE_CALIBRE", false},
				"DATABASE_CALIBREWEB": {"source.database.calibre_web", "READFLOW_SOURCE_DATABASE_CALIBREWEB", false},
				"TOKEN_ANILIST":       {"target.anilist.token", "READFLOW_TARGET_ANILIST_TOKEN", false},
				"TOKEN_HARDCOVER":     {"target.hardcover.token", "READFLOW_TARGET_HARDCOVER_TOKEN", false},
			}
			if legacyVar, ok := legacy[k]; ok {
				log.Warn().
					Str("variable", k).
					Str("use instead", legacyVar.replacement).
					Msg("Deprecated environment variable - support will be removed in a future release")
				if legacyVar.list {
					if strings.Contains(v, ",") {
						return legacyVar.key, strings.Split(v, ",")
					}
					if strings.Contains(v, " ") {
						return legacyVar.key, strings.Split(v, " ")
					}
					return legacyVar.key, []string{v}
				}
				return legacyVar.key, v
			}
			return "", ""
		},
	}), nil)

	_ = k.Load(env.Provider(DELIMITER, env.Opt{
		Prefix: "READFLOW_",
		TransformFunc: func(k, v string) (string, any) {
			k = strings.ReplaceAll(strings.ToLower(strings.TrimPrefix(k, "READFLOW_")), "_", ".")
			// the deprecated SOURCE and TARGETS variables keep their names
			// under the prefix, where the underscore rule can't reach them
			switch k {
			case "source":
				k = "source.enabled"
			case "targets":
				k = "target.enabled"
			// keys that contain underscores inside a segment can't be
			// derived by the blanket underscore rule above
			case "source.database.calibreweb":
				k = "source.database.calibre_web"
			case "source.database.chapter.column":
				k = "source.database.chapter_column"
			case "source.cwa.chapter.column":
				k = "source.cwa.chapter_column"
			}
			if strings.Contains(v, ",") {
				return k, strings.Split(v, ",")
			}
			// always convert slice environment variables to slices
			if slices.Contains([]string{"target.enabled"}, k) {
				return k, []string{v}
			}
			return k, v
		},
	}), nil)

	// no config file yet: persist the effective configuration (the
	// defaults plus whatever the environment provided) as one, so the
	// next run - or a human - has something to work from
	if !fileExists && filePath != "" {
		bootstrapConfigFile(filePath)
	}
}

func Get() *koanf.Koanf {
	return k
}

// Source returns the single enabled source. source.enabled is a string now,
// but configs and environment variables from earlier versions may still hold
// a list; the first entry is used and a warning points at the new form
func Source() string {
	switch value := k.Get("source.enabled").(type) {
	case string:
		return value
	case []string:
		if len(value) > 0 {
			log.Warn().
				Str("config key", "source.enabled").
				Strs("value", value).
				Msg("source.enabled should be a single value; using the first entry")
			return value[0]
		}
	case []any:
		if len(value) > 0 {
			if name, ok := value[0].(string); ok {
				log.Warn().
					Str("config key", "source.enabled").
					Str("value", name).
					Msg("source.enabled should be a single value; using the first entry")
				return name
			}
		}
	}
	return ""
}

func Set(key string, val any) error {
	return k.Set(key, val)
}

// bootstrapConfigFile writes the effective configuration (defaults
// plus environment variables) to filePath when no config file exists
// yet. Deployments configured via environment variables - docker
// images, systemd EnvironmentFile units - end up with a real config
// file holding their values, and can drop the environment variables
// later. The variables keep winning over the file until then, so the
// file is never authoritative while they exist
func bootstrapConfigFile(filePath string) {
	content, err := gotoml.Marshal(k.All())
	if err != nil {
		log.Warn().Err(err).Str("file", filePath).Msg("unable to serialise the configuration")
		return
	}
	if err := os.MkdirAll(filepath.Dir(filePath), 0o755); err != nil {
		log.Warn().Err(err).Str("file", filePath).Msg("unable to create the config directory")
		return
	}
	// the file can carry tokens, so keep it owner-readable only
	if err := os.WriteFile(filePath, content, 0o600); err != nil {
		log.Warn().Err(err).Str("file", filePath).Msg("unable to create a config file - configure via environment variables instead")
		return
	}
	log.Info().Str("file", filePath).Msg("Created a config file from the current configuration - edit it to customise readflow, and drop the environment variables it replaces")
}
