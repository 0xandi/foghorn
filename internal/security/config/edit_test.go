package config

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/0xandi/foghorn/internal/security"
	"github.com/0xandi/foghorn/kit/core"
)

const commented = `# My Foghorn setup

# What we run on
watch:
  # hosting
  - railway   # main app
  - cloudflare
  # - npm:next   # maybe later

notify:
  digest: ["https://hooks.example.org/foghorn"]   # team hook

web:
  listen: 127.0.0.1:8484
`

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
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return c.Watch
}

func TestAddWatch(t *testing.T) {
	path := write(t, commented)
	if err := AddWatch(path, "github", "railway", "vendor:Fortinet", "github"); err != nil {
		t.Fatal(err)
	}
	want := `# My Foghorn setup

# What we run on
watch:
  # hosting
  - railway # main app
  - cloudflare
  - github
  - vendor:Fortinet
  # - npm:next   # maybe later

notify:
  digest: ["https://hooks.example.org/foghorn"] # team hook

web:
  listen: 127.0.0.1:8484
`
	if got := read(t, path); got != want {
		t.Errorf("file after AddWatch:\n%s\nwant:\n%s", got, want)
	}
}

func TestRemoveWatch(t *testing.T) {
	path := write(t, commented)
	if err := RemoveWatch(path, "railway"); err != nil {
		t.Fatal(err)
	}
	got := read(t, path)
	if strings.Contains(got, "main app") {
		t.Error("the removed item's line comment should go with it")
	}
	for _, c := range []string{"# My Foghorn setup", "# What we run on", "# hosting", "# - npm:next   # maybe later", "# team hook"} {
		if !strings.Contains(got, c) {
			t.Errorf("comment %q lost:\n%s", c, got)
		}
	}
	if w := watchOf(t, path); !slices.Equal(w, []string{"cloudflare"}) {
		t.Errorf("watch = %v", w)
	}

	// Removing the last item keeps the comments below it.
	if err := RemoveWatch(path, "cloudflare"); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); !strings.Contains(got, "# - npm:next") || !strings.Contains(got, "# hosting") {
		t.Errorf("comments lost after emptying the list:\n%s", got)
	}
	if err := RemoveWatch(path, "cloudflare"); err == nil || !strings.Contains(err.Error(), "not watched") {
		t.Errorf("removing an unwatched id: err = %v", err)
	}
}

func TestRemoveWatchKeepsTechnology(t *testing.T) {
	path := write(t, "watch: [acme]\ntechnologies:\n  - {id: acme, name: Acme, kev: [Acme]}\n")
	if err := RemoveWatch(path, "acme"); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Watch) != 0 || len(c.Technologies) != 1 {
		t.Errorf("watch %v, technologies %v", c.Watch, c.Technologies)
	}
}

func TestAddTechnology(t *testing.T) {
	path := write(t, commented)
	acme := security.Technology{ID: "acme", Name: "Acme Cloud", Sources: []core.Source{
		{Type: "rss", URL: "https://acme.example/feed.xml", Match: []string{"security", "breach"}},
		{Type: "exec", Command: []string{"./check-acme", "--json"}},
	}}
	if err := AddTechnology(path, acme); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Technologies) != 1 || c.Technologies[0].Name != "Acme Cloud" || len(c.Technologies[0].Sources) != 2 {
		t.Errorf("technologies = %+v", c.Technologies)
	}
	if !slices.Equal(c.Watch, []string{"railway", "cloudflare", "acme"}) {
		t.Errorf("watch = %v", c.Watch)
	}
	got := read(t, path)
	for _, line := range strings.Split(commented, "\n") {
		if i := strings.Index(line, "#"); i >= 0 && !strings.Contains(got, strings.TrimSpace(line[i:])) {
			t.Errorf("comment %q lost:\n%s", line[i:], got)
		}
	}

	if err := AddTechnology(path, acme); err == nil || !strings.Contains(err.Error(), "already defined") {
		t.Errorf("adding acme twice: err = %v", err)
	}
	if err := AddTechnology(path, security.Technology{ID: "Bad ID", Name: "x", KEV: []string{"x"}}); err == nil {
		t.Error("an invalid technology was accepted")
	}
}

func TestSaveAndRemoveTechnology(t *testing.T) {
	path := write(t, commented+`
technologies:
  # our own CDN
  - id: railway
    name: Railway (ours)
    kev: [Railway]
`)
	ours := security.Technology{ID: "railway", Name: "Railway", Sources: []core.Source{
		{Type: "rss", URL: "https://blog.railway.com/rss.xml", Match: []string{"security"}},
	}}
	if err := SaveTechnology(path, ours); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Technologies) != 1 || c.Technologies[0].Name != "Railway" || len(c.Technologies[0].KEV) != 0 ||
		len(c.Technologies[0].Sources) != 1 {
		t.Errorf("after save: %+v", c.Technologies)
	}
	if got := read(t, path); !strings.Contains(got, "# our own CDN") || strings.Count(got, "- railway") != 1 {
		t.Errorf("comment lost or id watched twice:\n%s", got)
	}

	if err := RemoveTechnology(path, "railway"); err != nil {
		t.Fatal(err)
	}
	if c, _ := Load(path); len(c.Technologies) != 0 || !slices.Contains(c.Watch, "railway") {
		t.Errorf("after remove: technologies %+v, watch %v", c.Technologies, c.Watch)
	}
	if err := RemoveTechnology(path, "railway"); err == nil {
		t.Error("removing a missing definition: expected an error")
	}
}

func TestEditsAddMissingKeys(t *testing.T) {
	for _, data := range []string{"", "# only a comment\n", "web:\n  listen: off\n", "watch:\n", "watch: []\n"} {
		path := write(t, data)
		if err := AddWatch(path, "railway"); err != nil {
			t.Fatalf("%q: %v", data, err)
		}
		if err := AddTechnology(path, security.Technology{ID: "acme", Name: "Acme", KEV: []string{"Acme"}}); err != nil {
			t.Fatalf("%q: %v", data, err)
		}
		if w := watchOf(t, path); !slices.Equal(w, []string{"railway", "acme"}) {
			t.Errorf("%q: watch = %v", data, w)
		}
		if strings.HasPrefix(data, "#") && !strings.HasPrefix(read(t, path), data) {
			t.Errorf("%q: comment lost:\n%s", data, read(t, path))
		}
	}
}

func TestEditKeepsMultiLineStrings(t *testing.T) {
	// A blank line inside a block string is part of its value, not layout.
	path := write(t, "watch: [acme]\ntechnologies:\n  - id: acme\n    name: |\n      Acme\n\n      Cloud\n    kev: [Acme]\n")
	if err := AddWatch(path, "railway"); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Technologies[0].Name; got != "Acme\n\nCloud\n" {
		t.Errorf("name = %q", got)
	}
}

func TestEditErrors(t *testing.T) {
	for _, data := range []string{"watch: railway\n", "- a\n- b\n", "watch: [a\n"} {
		path := write(t, data)
		if err := AddWatch(path, "x"); err == nil {
			t.Errorf("%q: no error", data)
		}
		if got := read(t, path); got != data {
			t.Errorf("%q: file changed after a failed edit: %q", data, got)
		}
	}
	if err := AddWatch(filepath.Join(t.TempDir(), "missing.yaml"), "x"); err == nil {
		t.Error("editing a missing file: no error")
	}
}

func TestEditKeepsModeAndLeavesNoTempFiles(t *testing.T) {
	path := write(t, commented)
	if err := os.Chmod(path, 0o640); err != nil {
		t.Fatal(err)
	}
	if err := AddWatch(path, "github"); err != nil {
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
		t.Errorf("directory holds %d files, want only foghorn.yaml", len(entries))
	}
}

func TestEditKeepsTemplateComments(t *testing.T) {
	path := filepath.Join(t.TempDir(), "foghorn.yaml")
	if err := Init(path); err != nil {
		t.Fatal(err)
	}
	if err := AddWatch(path, "npm:next"); err != nil {
		t.Fatal(err)
	}
	if err := RemoveWatch(path, "postgresql"); err != nil {
		t.Fatal(err)
	}
	got := read(t, path)
	for _, line := range strings.Split(Template, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "#") && !strings.Contains(got, strings.TrimSpace(line)) {
			t.Errorf("comment %q lost", line)
		}
	}
	if w := watchOf(t, path); !slices.Equal(w, []string{"railway", "cloudflare", "github", "nodejs", "npm:next"}) {
		t.Errorf("watch = %v", w)
	}
}

func TestAddWatchAfterRemovingAll(t *testing.T) {
	path := write(t, "watch:\n  - a\n")
	if err := RemoveWatch(path, "a"); err != nil {
		t.Fatal(err)
	}
	if err := AddWatch(path, "b"); err != nil {
		t.Fatal(err)
	}
	if got, want := read(t, path), "watch:\n  - b\n"; got != want {
		t.Errorf("file = %q, want %q", got, want)
	}
}
