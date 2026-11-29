package settings

import (
	"os"
	"path/filepath"
	"testing"
)

// Dashboard settings may include the GitHub token: the file must not be
// world-readable.
func TestUpdateDotEnv_OwnerOnlyPermissions(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state", "settings-overrides.env")
	if err := UpdateDotEnv(p, map[string]string{"ACCESS_TOKEN": "secret"}); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("permissions %o, want 600", perm)
	}
}
