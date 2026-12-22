package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xandi/foghorn/kit/core"
)

// Only a missing config file gets the hint to run init, not a missing file
// that the config names.
func TestConfigError(t *testing.T) {
	dir := t.TempDir()
	a := &App{App: core.App{Command: "testapp"}, ConfigPath: filepath.Join(dir, "testapp.yaml"), hasInit: true}
	for name, want := range map[string]bool{"testapp.yaml": true, "other.yaml": false} {
		_, err := os.ReadFile(filepath.Join(dir, name))
		if got := a.ConfigError(err); strings.Contains(got.Error(), "testapp init") != want {
			t.Errorf("%s: %v, want the hint: %v", name, got, want)
		}
	}
	a.hasInit = false
	_, err := os.ReadFile(a.ConfigPath)
	if got := a.ConfigError(err); !strings.HasSuffix(got.Error(), "testapp.yaml: write one, or pass --config") {
		t.Errorf("without a command init: %v", got)
	}
	if err := a.ConfigError(nil); err != nil {
		t.Errorf("no error became %v", err)
	}
}
