package config

import (
	"os"
	"path/filepath"

	"github.com/adrg/xdg"
)

// dockerConfigPath is the conventional mount point for a config file in
// container deployments; a package variable so tests can fake it
var dockerConfigPath = "/config/config.toml"

// DefaultConfigPath returns where readflow looks for its config file by
// default: READFLOW_CONFIG wins when set, then READFLOW_CONFIG_DIR (a
// directory to look inside for config.toml), then /config/config.toml
// (the usual docker mount point), then the XDG location
func DefaultConfigPath() string {
	if path := os.Getenv("READFLOW_CONFIG"); path != "" {
		return path
	}
	if dir := os.Getenv("READFLOW_CONFIG_DIR"); dir != "" {
		return filepath.Join(dir, "config.toml")
	}
	xdgPath, _ := xdg.ConfigFile("readflow/config.toml")
	if info, err := os.Stat(dockerConfigPath); err == nil && !info.IsDir() {
		return dockerConfigPath
	}
	return xdgPath
}
