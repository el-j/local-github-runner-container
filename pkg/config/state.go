package config

import (
	"os"
	"path/filepath"
)

// SettingsOverridesFile holds the settings changed in the dashboard. It lives
// in the state dir (a named volume in docker-compose), so the changes survive
// `make restart`, and it takes precedence over the environment and .env.
const SettingsOverridesFile = "settings-overrides.env"

// StateDir is where RunZero keeps state that must survive restarts
// (RUNZERO_STATE_DIR, default ./.runzero-state).
func StateDir() string {
	if dir := os.Getenv("RUNZERO_STATE_DIR"); dir != "" {
		return dir
	}
	return ".runzero-state"
}

// SettingsOverridesPath is the path of SettingsOverridesFile in StateDir.
func SettingsOverridesPath() string {
	return filepath.Join(StateDir(), SettingsOverridesFile)
}
