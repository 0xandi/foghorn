package config

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/config"
)

// write puts data in a fresh foghorn.yaml and returns its path.
func write(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "foghorn.yaml")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestTemplateLoads(t *testing.T) {
	path := filepath.Join(t.TempDir(), "foghorn.yaml")
	if err := Init(path); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"railway", "cloudflare", "github", "nodejs", "postgresql"}; !slices.Equal(c.Watch, want) {
		t.Errorf("Watch = %v, want %v", c.Watch, want)
	}
	if c.Interval != config.DefaultInterval || c.DigestAt != config.DefaultDigestAt || c.Web.Listen != config.DefaultListen || c.Database != "foghorn.db" {
		t.Errorf("unexpected settings: %+v", c)
	}
	if n := strings.Count(Template, "\n"); n > 60 {
		t.Errorf("Template has %d lines, keep it under 60", n)
	}
	if err := Init(path); err == nil {
		t.Error("Init overwrote an existing file")
	}
}

func TestLoadDefaults(t *testing.T) {
	c, err := Load(write(t, ""))
	if err != nil {
		t.Fatal(err)
	}
	if c.Interval != 30*time.Minute || c.DigestAt != "08:00" || c.Web.Listen != "127.0.0.1:8484" || c.Database != "foghorn.db" {
		t.Errorf("defaults not applied: %+v", c)
	}
}

func TestLoad(t *testing.T) {
	c, err := Load(write(t, `
database: /var/lib/foghorn/state.db
interval: 2h
digest_at: "off"
watch: [railway, acme, npm:next]
technologies:
  - id: acme
    name: Acme Cloud
    sources:
      - type: exec
        command: [./check-acme]
notify:
  alert: ["matrix://:${FOGHORN_TEST_TOKEN}@matrix.example.org/?rooms=!r:example.org"]
  digest: ["https://hooks.example.org/x?k=$NOT_EXPANDED"]
web:
  listen: 0.0.0.0:8484
  token: ${FOGHORN_TEST_TOKEN}
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Interval != 2*time.Hour || c.DigestAt != "off" || len(c.Technologies) != 1 {
		t.Errorf("unexpected config: %+v", c)
	}
	// FOGHORN_TEST_TOKEN is unset: Load leaves references to ExpandEnv, so
	// commands that send nothing work without the secrets.
	if c.Web.Token != "${FOGHORN_TEST_TOKEN}" || !strings.Contains(c.Notify.Alert[0], "${FOGHORN_TEST_TOKEN}") {
		t.Errorf("Load expanded variables: %+v", c)
	}
}

func TestCheckExecPermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no mode bits on Windows")
	}
	const execConfig = "watch: [acme]\ntechnologies:\n  - id: acme\n    name: Acme\n    sources:\n      - type: exec\n        command: [./check-acme]\n"
	tests := []struct {
		name      string
		data      string
		file, dir os.FileMode
		wantPath  string // "file" or "dir" when refused
	}{
		{"private", execConfig, 0o600, 0o700, ""},
		{"readable by all", execConfig, 0o644, 0o755, ""},
		{"group-writable file", execConfig, 0o620, 0o700, "file"},
		{"world-writable file", execConfig, 0o602, 0o700, "file"},
		{"group-writable dir", execConfig, 0o600, 0o770, "dir"},
		{"world-writable dir", execConfig, 0o600, 0o777, "dir"},
		{"world-writable dir with sticky bit", execConfig, 0o600, 0o777 | os.ModeSticky, ""},
		{"no exec sources", "watch: [railway]\n", 0o666, 0o777, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			path := write(t, tt.data)
			dir := filepath.Dir(path)
			if err := os.Chmod(path, tt.file); err != nil {
				t.Fatal(err)
			}
			if err := os.Chmod(dir, tt.dir); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.Chmod(dir, 0o700) })
			c, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			err = c.CheckExecPermissions()
			switch tt.wantPath {
			case "":
				if err != nil {
					t.Errorf("err = %v, want nil", err)
				}
			default:
				want := map[string]string{"file": path, "dir": dir}[tt.wantPath]
				if err == nil || !strings.Contains(err.Error(), "other users can change it: run chmod go-w "+want) {
					t.Errorf("err = %v, want one telling to run chmod go-w %s", err, want)
				}
			}
		})
	}
}

// The directory of a symlink and of the file it points to both count.
func TestCheckExecPermissionsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no mode bits on Windows")
	}
	target := write(t, "technologies:\n  - id: acme\n    name: Acme\n    sources:\n      - {type: exec, command: [./check]}\n")
	link := filepath.Join(t.TempDir(), "foghorn.yaml")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	c, err := Load(link)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.CheckExecPermissions(); err != nil {
		t.Fatalf("private files: %v", err)
	}
	targetDir, err := filepath.EvalSymlinks(filepath.Dir(target)) // as the check names it
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{targetDir, filepath.Dir(link)} {
		if err := os.Chmod(dir, 0o770); err != nil {
			t.Fatal(err)
		}
		if err := c.CheckExecPermissions(); err == nil || !strings.Contains(err.Error(), "chmod go-w "+dir) {
			t.Errorf("%s group-writable: err = %v", dir, err)
		}
		os.Chmod(dir, 0o700)
	}
}

func TestLoadErrors(t *testing.T) {
	tests := []struct {
		name, data, want string
	}{
		{"unknown key", "watch: [a]\nwatchlist: [b]\n", "watchlist"},
		{"unknown nested key", "web:\n  port: 80\n", "port"},
		{"interval too short", "interval: 30s\n", "minimum 1m"},
		{"interval without unit", "interval: 30\n", "interval"},
		{"digest_at", "digest_at: 8am\n", "digest_at"},
		{"digest_at out of range", "digest_at: \"25:00\"\n", "digest_at"},
		{"bad technology", "technologies:\n  - id: Acme\n    name: Acme\n    kev: [Acme]\n", "Acme"},
		{"duplicate technology", "technologies:\n  - {id: a, name: A, kev: [A]}\n  - {id: a, name: B, kev: [B]}\n", "more than once"},
		{"open listen without token", "web:\n  listen: 0.0.0.0:8484\n", "web.token"},
		{"bad listen", "web:\n  listen: 8484\n", "web.listen"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Load(write(t, tt.data))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tt.want)
			}
		})
	}
}
