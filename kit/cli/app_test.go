package cli

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/0xandi/foghorn/kit/config"
	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/sources"
	"github.com/0xandi/foghorn/kit/store"
)

// gigConfig is the config of a made-up app with sources of its own.
type gigConfig struct {
	config.Settings `yaml:",inline"`
	config.Sources  `yaml:",inline"`
}

// gigApp returns the app, run with a config file that lists srcs, and a func
// that runs a command and returns its output.
func gigApp(t *testing.T, yaml string) (a *App, run func(args ...string) (string, error)) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gigs.yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	app := core.App{Name: "Gigs", Command: "gigs", Version: "v1"}
	f := &core.Flavour{Item: "gig", Items: "gigs", Results: "Found", Kinds: []core.Choice{{Value: "gig", Name: "Gig", Plural: "Gigs"}, {Value: "job", Name: "Job", Plural: "Jobs"}}}
	load := func(path string) (*gigConfig, error) {
		c := &gigConfig{}
		if err := config.Load(path, app, c); err != nil {
			return nil, err
		}
		return c, config.CheckSources(c.Sources.Sources, false, f.Kinds)
	}
	a = &App{App: app, Out: &out, Client: sources.NewClient(app), Flavour: f,
		Load: func(path string) (*config.Settings, error) {
			c, err := load(path)
			if err != nil {
				return nil, err
			}
			return &c.Settings, nil
		},
		Watch: func(path string) (engine.Plan, []error, error) {
			c, err := load(path)
			if err != nil {
				return engine.Plan{}, nil, err
			}
			feeds := &engine.Feeds{Subjects: []core.Subject{{ID: "gigs", Name: "Gigs", Sources: c.Sources.Sources}}, MaxAge: 100 * 24 * time.Hour}
			return engine.Plan{Pollers: []engine.Poller{feeds}}, nil, nil
		},
		MCP: func(string, *store.Store) *mcp.Server { return nil },
		Packs: fstest.MapFS{"storms.yaml": {Data: []byte(`name: Storm pack
searches:
  - {name: Storms, words: [storm*], sources: [Second board, First board]}
  - {name: Calm, words: [calm], notify: never}
sources:
  - {type: rss, name: Second board, url: "https://second.example/feed", kind: job}
`)}},
	}
	return a, func(args ...string) (string, error) {
		out.Reset()
		cmd := a.Root()
		cmd.SetArgs(append(args, "--config", path))
		cmd.SetErr(io.Discard)
		err := cmd.ExecuteContext(t.Context())
		return out.String(), err
	}
}

// A dry run words its cards by the user's searches and changes nothing in
// the real database.
func TestDryRunUsesSearches(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		at := time.Now().Add(-time.Hour).UTC().Format(time.RFC1123Z)
		fmt.Fprintf(w, `<rss version="2.0"><channel><title>x</title><item><guid>1</guid><title>Storm chasers wanted</title><pubDate>%s</pubDate></item><item><guid>2</guid><title>Paused thing</title><pubDate>%s</pubDate></item></channel></rss>`, at, at)
	}))
	defer srv.Close()
	a, run := gigApp(t, "sources:\n  - {type: rss, name: Board, url: "+srv.URL+"/feed}\n")

	// Without a database none is made, and nothing can be told.
	out, err := run("poll", "--dry-run", "--since", "7d")
	if err != nil || strings.Contains(out, "Storm") {
		t.Fatalf("no database: %v\n%s", err, out)
	}
	path := filepath.Join(filepath.Dir(a.ConfigPath), "gigs.db")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the dry run made a database: %v", err)
	}

	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, sr := range []core.Search{{Name: "Storms", Words: []string{"storm*"}, NoAmount: true, Notify: core.NotifyNow}, {Name: "Paused", Words: []string{"paused"}, NoAmount: true, Notify: core.NotifyNow, Paused: true}} {
		if err := st.SaveSearch(&sr, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	managed := core.Search{Name: "Left over", Managed: "x", NoAmount: true, Notify: core.NotifyNow}
	if err := st.SaveManaged(&managed, time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	out, err = run("poll", "--dry-run", "--since", "7d")
	if err != nil || !strings.Contains(out, "[ALERT] Gigs\nStorm chasers wanted") || strings.Contains(out, "[ALERT] Gigs\nPaused thing") {
		t.Errorf("dry run: %v\n%s", err, out)
	}
	if after, err := os.ReadFile(path); err != nil || !bytes.Equal(before, after) {
		t.Errorf("the dry run changed the database (%v)", err)
	}
	if !strings.Contains(out, "see the web page, Found, Dropped") {
		t.Errorf("the digest does not name the results page:\n%s", out)
	}
}

func TestImport(t *testing.T) {
	a, run := gigApp(t, "# my gigs\nsources:\n  - {type: rss, name: First board, url: \"https://first.example/feed\"} # good\n")
	out, err := run("import")
	if err != nil || out != "storms: Storm pack (2 searches, 1 source)\n" {
		t.Fatalf("list: %q, %v", out, err)
	}
	out, err = run("import", "storms")
	want := "Added source Second board.\nAdded search Storms: it finds 0 stored gigs.\nAdded search Calm: it finds 0 stored gigs.\n"
	if err != nil || out != want {
		t.Fatalf("import: %v\n%s", err, out)
	}
	file, _ := os.ReadFile(a.ConfigPath)
	if s := string(file); !strings.Contains(s, "# my gigs") || !strings.Contains(s, "# good") || !strings.Contains(s, "kind: job") {
		t.Errorf("config:\n%s", s)
	}
	searches := func() []core.Search {
		_, st, err := a.OpenStore()
		if err != nil {
			t.Fatal(err)
		}
		defer st.Close()
		list, err := st.Searches()
		if err != nil {
			t.Fatal(err)
		}
		return list
	}
	list := searches()
	if len(list) != 2 || len(list[0].Sources) != 2 || list[0].Sources[0] != "rss:gigs:https://second.example/feed" || list[1].Notify != core.NotifyNever {
		t.Errorf("searches %+v", list)
	}

	// A second time everything is left as it is.
	out, err = run("import", "storms")
	if err != nil || out != "Left source Second board as it is: the name exists already.\nLeft search Storms as it is: the name exists already.\nLeft search Calm as it is: the name exists already.\n" {
		t.Errorf("again: %v\n%s", err, out)
	}
	if now, _ := os.ReadFile(a.ConfigPath); !bytes.Equal(now, file) || len(searches()) != 2 {
		t.Error("the second import changed something")
	}

	// A name nobody has stops the import before anything is written.
	bad := filepath.Join(t.TempDir(), "bad.yaml")
	if err := os.WriteFile(bad, []byte("searches:\n  - {name: New, sources: [Third board]}\nsources:\n  - {type: rss, name: Fourth board, url: \"https://fourth.example/feed\"}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := run("import", bad); err == nil || !strings.Contains(err.Error(), `no sources are named "Third board"`) {
		t.Errorf("unknown source: %v", err)
	}
	if now, _ := os.ReadFile(a.ConfigPath); !bytes.Equal(now, file) || len(searches()) != 2 {
		t.Error("the refused import changed something")
	}
}

func TestDefaultConfig(t *testing.T) {
	t.Chdir(t.TempDir())
	a := &App{App: core.App{Command: "test-app-cmd", Base: "test-app", OldBase: "older"}}
	is := func(want string) {
		t.Helper()
		if got := a.defaultConfig(); got != want {
			t.Errorf("config %s, want %s", got, want)
		}
	}
	is("test-app.yaml")
	os.WriteFile("older.yaml", nil, 0o600)
	is("older.yaml")
	os.WriteFile("test-app.yaml", nil, 0o600)
	is("test-app.yaml")
	t.Setenv("OLDER_CONFIG", "from-old.yaml")
	is("from-old.yaml")
	t.Setenv("TEST_APP_CONFIG", "from-new.yaml")
	is("from-new.yaml")
	if use := a.Root().PersistentFlags().Lookup("config").Usage; !strings.Contains(use, "$TEST_APP_CONFIG") {
		t.Errorf("help %q", use)
	}
}

func TestMCPHelp(t *testing.T) {
	a := &App{App: core.App{Command: "gigs"}}
	if s := a.mcpLong(); strings.Contains(s, "get_entity") || !strings.Contains(s, "save_search") {
		t.Error(s)
	}
	a.MCPReadOnly = true
	a.Flavour = &core.Flavour{Roles: []core.Role{{Value: "venue"}}}
	if s := a.mcpLong(); !strings.Contains(s, "get_entity") || strings.Contains(s, "save_search") {
		t.Error(s)
	}
}
