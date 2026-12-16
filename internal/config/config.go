package config

import platformconfig "dst-admin-go/internal/platform/config"

// Config is kept as an alias so existing imports keep working while the
// canonical implementation lives in internal/platform/config.
type Config = platformconfig.Config

const (
	DefaultConfigPath    = platformconfig.DefaultConfigPath
	DefaultPort          = platformconfig.DefaultPort
	DefaultDataDir       = platformconfig.DefaultDataDir
	DefaultDstVersionURL = platformconfig.DefaultDstVersionURL
)

// Load reads the panel configuration from the default path with defaults and
// DST_ADMIN_* environment overrides applied.
func Load() *Config {
	return platformconfig.Load()
}
