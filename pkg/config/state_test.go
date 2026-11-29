package config

import (
	"path/filepath"
	"testing"
)

func TestStateDir(t *testing.T) {
	t.Setenv("RUNZERO_STATE_DIR", "")
	if got := StateDir(); got != ".runzero-state" {
		t.Errorf("default state dir %q", got)
	}
	t.Setenv("RUNZERO_STATE_DIR", "/app/state")
	if got := StateDir(); got != "/app/state" {
		t.Errorf("state dir %q", got)
	}
	if got := SettingsOverridesPath(); got != filepath.Join("/app/state", "settings-overrides.env") {
		t.Errorf("overrides path %q", got)
	}
}
