package config

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/0xandi/foghorn/kit/core"
)

var testApp = core.App{Name: "Testapp", Command: "testapp"}

// Config is the file of a made-up app.
type Config struct {
	Settings `yaml:",inline"`
	Watch    []string `yaml:"watch"`
}

func load(path string) (*Config, error) {
	c := &Config{}
	return c, Load(path, testApp, c)
}

func addWatch(path, id string) error {
	return Edit(path, func(root *yaml.Node) error {
		watch, err := List(root, "watch")
		if err == nil {
			Append(watch, String(id))
		}
		return err
	})
}

// An app's own keys and the shared ones are both read, and a key that
// neither has is an error.
func TestLoadChecksKeys(t *testing.T) {
	c, err := load(write(t, "interval: 2h\nwatch: [a]\n"))
	if err != nil || c.Interval != 2*time.Hour || !slices.Equal(c.Watch, []string{"a"}) {
		t.Errorf("config = %+v, %v", c, err)
	}
	if _, err := load(write(t, "watchlist: [a]\n")); err == nil || !strings.Contains(err.Error(), "watchlist") {
		t.Errorf("err = %v, want it to name the unknown key", err)
	}
}

// write puts data in a fresh testapp.yaml and returns its path.
func write(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "testapp.yaml")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadDefaults(t *testing.T) {
	c, err := load(write(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	if c.Interval != 30*time.Minute || c.DigestAt != "08:00" || c.Web.Listen != "127.0.0.1:8484" || c.Database != "testapp.db" {
		t.Errorf("defaults not applied: %+v", c)
	}
}

func TestExpandEnv(t *testing.T) {
	t.Setenv("TESTAPP_TEST_TOKEN", "s3cret-0123456789")
	c := &Config{Settings: Settings{Path: "testapp.yaml",
		Notify: Notify{Alert: []string{"matrix://:${TESTAPP_TEST_TOKEN}@matrix.example.org/?rooms=!r:example.org"},
			Digest: []string{"https://hooks.example.org/x?k=$NOT_EXPANDED"}},
		Web: Web{Token: "${TESTAPP_TEST_TOKEN}"}}}
	if err := c.ExpandEnv(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.Notify.Alert[0], ":s3cret-0123456789@") || c.Web.Token != "s3cret-0123456789" {
		t.Error("${TESTAPP_TEST_TOKEN} was not expanded")
	}
	if !strings.HasSuffix(c.Notify.Digest[0], "k=$NOT_EXPANDED") {
		t.Error("$VAR without braces should be left alone")
	}
}

func TestExpandEnvErrors(t *testing.T) {
	t.Setenv("TESTAPP_SET", "value-must-not-leak")
	for name, c := range map[string]*Settings{
		"unset variable":       {Notify: Notify{Digest: []string{"ntfy://${TESTAPP_SET}@ntfy.sh/${TESTAPP_UNSET_VAR}"}}},
		"unset token variable": {Web: Web{Token: "${TESTAPP_UNSET_VAR}"}},
	} {
		c.Path = "/etc/testapp.yaml"
		err := c.ExpandEnv()
		if err == nil || !strings.Contains(err.Error(), "TESTAPP_UNSET_VAR") || !strings.Contains(err.Error(), c.Path) {
			t.Errorf("%s: err = %v, want it to name the file and TESTAPP_UNSET_VAR", name, err)
		} else if strings.Contains(err.Error(), "value-must-not-leak") {
			t.Errorf("%s: error shows an environment value: %v", name, err)
		}
	}
}

// A short web.token is refused; the error never shows the value.
func TestCheckToken(t *testing.T) {
	for _, token := range []string{"short-value", "123456789012345", "äöüäöüäöüäöüäöü"} {
		err := CheckToken(token)
		if err == nil || !strings.Contains(err.Error(), "shorter than 16 characters") || !strings.Contains(err.Error(), "openssl rand -hex 16") {
			t.Errorf("token %q: err = %v, want a short-token error", token, err)
		} else if strings.Contains(err.Error(), "short-value") {
			t.Errorf("token %q: error shows the token: %v", token, err)
		}
	}
	for _, token := range []string{"", "1234567890123456", "äöüäöüäöüäöüäöüä"} {
		if err := CheckToken(token); err != nil {
			t.Errorf("token %q: %v", token, err)
		}
	}
}

func TestExpandEnvPingURL(t *testing.T) {
	t.Setenv("TESTAPP_TEST_CHECK", "check-id-1234")
	c, err := load(write(t, "ping_url: https://hc.example.org/ping/${TESTAPP_TEST_CHECK}\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ExpandEnv(); err != nil {
		t.Fatal(err)
	}
	if c.PingURL != "https://hc.example.org/ping/check-id-1234" {
		t.Errorf("PingURL = %q", c.PingURL)
	}

	for _, bad := range []string{"${TESTAPP_UNSET_VAR}", "ftp://hc.example.org/secret-check", "hc.example.org/secret-check", "https:///secret-check"} {
		c := &Settings{Path: "/etc/testapp.yaml", PingURL: bad}
		err := c.ExpandEnv()
		if err == nil || !strings.Contains(err.Error(), "ping_url") || !strings.Contains(err.Error(), c.Path) {
			t.Errorf("ping_url %q: err = %v, want it to name the file and ping_url", bad, err)
		} else if strings.Contains(err.Error(), "secret-check") {
			t.Errorf("ping_url %q: error shows the URL: %v", bad, err)
		}
	}
}

func TestLoadLoopbackWithoutToken(t *testing.T) {
	for _, listen := range []string{"127.0.0.1:9000", "localhost:9000", "LOCALHOST:9000", "[::1]:9000", "off"} {
		if _, err := load(write(t, "web:\n  listen: \""+listen+"\"\n")); err != nil {
			t.Errorf("listen %s: %v", listen, err)
		}
	}
}

func TestDatabasePath(t *testing.T) {
	tests := []struct {
		path, database, want string
	}{
		{"/etc/testapp/testapp.yaml", "data/state.db", "/etc/testapp/data/state.db"},
		{"/etc/testapp/testapp.yaml", "/var/lib/testapp.db", "/var/lib/testapp.db"},
		{"testapp.yaml", "testapp.db", "testapp.db"},
	}
	for _, tt := range tests {
		c := &Settings{Path: filepath.FromSlash(tt.path), Database: filepath.FromSlash(tt.database)}
		if got := c.DatabasePath(); got != filepath.FromSlash(tt.want) {
			t.Errorf("DatabasePath(%q, %q) = %q, want %q", tt.path, tt.database, got, tt.want)
		}
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func watchOf(t *testing.T, path string) []string {
	t.Helper()
	c, err := load(path)
	if err != nil {
		t.Fatal(err)
	}
	return c.Watch
}

func TestEditErrors(t *testing.T) {
	for _, data := range []string{"watch: railway\n", "- a\n- b\n", "watch: [a\n"} {
		path := write(t, data)
		if err := addWatch(path, "x"); err == nil {
			t.Errorf("%q: no error", data)
		}
		if got := read(t, path); got != data {
			t.Errorf("%q: file changed after a failed edit: %q", data, got)
		}
	}
	if err := addWatch(filepath.Join(t.TempDir(), "missing.yaml"), "x"); err == nil {
		t.Error("editing a missing file: no error")
	}
}

func TestEditKeepsModeAndLeavesNoTempFiles(t *testing.T) {
	path := write(t, "watch:\n  - a\n")
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := addWatch(path, "github"); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o640 {
		t.Errorf("mode = %v, want 0640", info.Mode().Perm())
	}
	entries, _ := os.ReadDir(filepath.Dir(path))
	if len(entries) != 1 {
		t.Errorf("directory holds %d files, want only testapp.yaml", len(entries))
	}
}

// changeDuringEdits makes the next n edits find the file changed by another
// program just before they replace it, as "testapp watch add" from the CLI
// while the web page saves would.
func changeDuringEdits(t *testing.T, path string, n int) *int {
	t.Helper()
	calls := 0
	beforeRename = func() {
		calls++
		if calls <= n {
			if err := os.WriteFile(path, []byte(fmt.Sprintf("watch:\n  - a\n  - other%d\n", calls)), 0o600); err != nil {
				t.Error(err)
			}
		}
	}
	t.Cleanup(func() { beforeRename = nil })
	return &calls
}

func TestEditRedoneWhenFileChanged(t *testing.T) {
	path := write(t, "watch:\n  - a\n")
	calls := changeDuringEdits(t, path, 2)
	if err := addWatch(path, "mine"); err != nil {
		t.Fatal(err)
	}
	if *calls != 3 {
		t.Errorf("edit ran %d times, want 3", *calls)
	}
	if w := watchOf(t, path); !slices.Equal(w, []string{"a", "other2", "mine"}) {
		t.Errorf("watch = %v, want the other program's change and this one", w)
	}
}

func TestEditGivesUpWhenFileKeepsChanging(t *testing.T) {
	path := write(t, "watch:\n  - a\n")
	calls := changeDuringEdits(t, path, 100)
	err := addWatch(path, "mine")
	if err == nil || !strings.Contains(err.Error(), "changed during the edit, try again") {
		t.Fatalf("err = %v, want a hint to try again", err)
	}
	if *calls != 3 {
		t.Errorf("edit ran %d times, want 3", *calls)
	}
	if w := watchOf(t, path); !slices.Equal(w, []string{"a", "other3"}) {
		t.Errorf("watch = %v, want the other program's last change kept", w)
	}
	if tmp, _ := filepath.Glob(filepath.Join(filepath.Dir(path), ".edit-*")); len(tmp) > 0 {
		t.Errorf("temporary files left: %v", tmp)
	}
}

// Two of the app's edits at once, from the CLI and the web page, take
// turns: the second waits until the first has replaced the file.
func TestEditsTakeTurns(t *testing.T) {
	path := write(t, "watch:\n  - a\n")
	done := make(chan error, 1)
	waited := true
	first := true
	beforeRename = func() {
		if !first {
			return
		}
		first = false
		go func() { done <- addWatch(path, "other") }()
		select {
		case err := <-done:
			waited = false
			done <- err
		case <-time.After(200 * time.Millisecond):
		}
	}
	t.Cleanup(func() { beforeRename = nil })
	if err := addWatch(path, "mine"); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !waited {
		t.Error("the second edit did not wait for the first")
	}
	if w := watchOf(t, path); !slices.Equal(w, []string{"a", "mine", "other"}) {
		t.Errorf("watch = %v, want both changes", w)
	}
	if _, err := os.Stat(path + ".lock"); !os.IsNotExist(err) {
		t.Errorf("lock file left behind: %v", err)
	}
}

// A lock file left by an edit that was killed does not block edits.
func TestEditRemovesStaleLock(t *testing.T) {
	path := write(t, "watch:\n  - a\n")
	if err := os.WriteFile(path+".lock", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(path+".lock", old, old); err != nil {
		t.Fatal(err)
	}
	if err := addWatch(path, "mine"); err != nil {
		t.Fatal(err)
	}
	if w := watchOf(t, path); !slices.Equal(w, []string{"a", "mine"}) {
		t.Errorf("watch = %v", w)
	}
}
