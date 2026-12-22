package app

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/0xandi/foghorn/internal/security"
	"github.com/0xandi/foghorn/internal/security/mcpserver"
	"github.com/0xandi/foghorn/internal/security/web"
	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/notify"
	"github.com/0xandi/foghorn/kit/store"
)

// The golden tests record what users of v0.1.0 see: webhook payloads (which
// hold the cards and the digest), command output, MCP results and schemas,
// web pages and a saved foghorn.yaml. A change to testdata/golden is a change
// for users. After an intended one:
// go test ./internal/security/app -run Golden -update
var update = flag.Bool("update", false, "rewrite testdata/golden")

// Commands and pages show local time. Set before any test starts, because
// goroutines of earlier tests may still read the clock.
func init() { time.Local = time.UTC }

// TestMain runs the tests in the module's root: the golden config names a
// command by its path from there, and that path is part of source keys.
func TestMain(m *testing.M) {
	if err := os.Chdir("../../.."); err != nil {
		panic(err)
	}
	os.Exit(m.Run())
}

// golden compares got with testdata/golden/<name>, or rewrites the file.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", "golden", name)
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := string(data); got != want {
		g, w := strings.Split(got, "\n"), strings.Split(want, "\n")
		for i := range max(len(g), len(w)) {
			if i >= len(g) || i >= len(w) || g[i] != w[i] {
				t.Errorf("%s differs from line %d:\ngot:  %s\nwant: %s", name, i+1,
					strings.Join(g[min(i, len(g)):min(i+3, len(g))], "\n      "), strings.Join(w[min(i, len(w)):min(i+3, len(w))], "\n      "))
				return
			}
		}
	}
}

const goldenConfig = `# what the golden tests watch
watch:
  - acme
  - npm:next
  - vendor:Fortinet
  - widgets
  - nosuch # a typo
technologies:
  - id: acme
    name: Acme Cloud
    sources:
      - type: rss
        url: https://acme.example/feed.xml?token=s3cret
        match: [security, vulnerability]
      - type: exec
        command: [cat, testdata/golden/exec.json]
    packages: ["npm:@acme/sdk"]
    kev: [Acme/Widget]
  - id: widgets
    name: Widgets
    sources:
      - type: rss
        url: https://widgets.example/feed.xml
      - type: rss
        url: https://down.example/feed.xml
`

// The scenario is set in 2100 because pages and commands compare stored
// dates with the real clock: a feed would look frozen after 180 days.
var goldenStart = time.Date(2100, 3, 1, 9, 0, 0, 0, time.UTC)

func rssFeed(items ...string) string {
	return `<rss version="2.0"><channel><title>x</title>` + strings.Join(items, "") + `</channel></rss>`
}

func rssItem(id, date, title, text string) string {
	d, err := time.Parse(time.DateOnly, date)
	if err != nil {
		panic(err)
	}
	return fmt.Sprintf(`<item><guid>%s</guid><link>https://acme.example/%[1]s</link><title>%s</title><description>%s</description><pubDate>%s</pubDate></item>`,
		id, title, text, d.Format(time.RFC1123Z))
}

const (
	goldenKEV = "www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json"
	goldenOSV = "osv-vulnerabilities.storage.googleapis.com/npm/"
	kevOld    = `{"cveID":"CVE-2099-0001","vendorProject":"Other","product":"Thing","vulnerabilityName":"Old Bug","dateAdded":"2099-01-01"}`
	kevForti  = `{"cveID":"CVE-2100-3333","vendorProject":"Fortinet","product":"FortiOS","vulnerabilityName":"Fortinet FortiOS Path Traversal","dateAdded":"2100-02-27","shortDescription":"FortiOS allows reading files.","requiredAction":"Apply updates."}`
)

// goldenDays is what the internet answers on each day of the scenario, by
// host and path. Anything else is a 404.
var goldenDays = []map[string]string{
	{
		"acme.example/feed.xml": rssFeed(
			rssItem("incident", "2100-02-28", "Security incident: build logs exposed", "Someone read build logs. We rotated all keys. @everyone"),
			rssItem("patch", "2100-02-27", "Release 4.2", "Fixes CVE-2100-1111."),
			rssItem("dashboard", "2100-02-26", "New dashboard", "It is blue."),
			rssItem("hiring", "2100-02-26", "We are hiring", "Join us."),
			rssItem("old", "2100-01-01", "Security breach last year", "Old news."),
		),
		"widgets.example/feed.xml": rssFeed(rssItem("w1", "2020-01-01", "Hello", "First post.")),
		goldenKEV:                  `{"vulnerabilities":[` + kevForti + `,` + kevOld + `]}`,
		goldenOSV + "modified_id.csv": "2100-02-28T10:00:00Z,MAL-2100-1\n2100-02-27T10:00:00Z,GHSA-aaaa\n" +
			"2100-01-01T00:00:00Z,GHSA-old\n",
		goldenOSV + "GHSA-aaaa.json":  `{"id":"GHSA-aaaa","summary":"Cache poisoning in Next.js","details":"### Impact\nPages may show other users' data.","aliases":["CVE-2100-4444"],"published":"2100-02-27T10:00:00Z","affected":[{"package":{"ecosystem":"npm","name":"next"},"ranges":[{"type":"SEMVER","events":[{"introduced":"14.0.0"},{"fixed":"14.2.30"},{"introduced":"15.0.0"},{"fixed":"15.2.3"}]}]}],"database_specific":{"severity":"HIGH"}}`,
		goldenOSV + "MAL-2100-1.json": `{"id":"MAL-2100-1","summary":"Malicious code in @acme/sdk","details":"Steals tokens.","published":"2100-02-28T10:00:00Z","affected":[{"package":{"ecosystem":"npm","name":"@acme/sdk"},"versions":["0.0.12","0.0.16"]}]}`,
	},
	{
		"acme.example/feed.xml": rssFeed(
			rssItem("followup", "2100-03-02", "Unauthorized access: what we know", "A security update."),
			rssItem("incident", "2100-02-28", "Security incident: build logs exposed", "Someone read build logs. We rotated all keys. @everyone"),
			rssItem("patch", "2100-02-27", "Release 4.2", "Fixes CVE-2100-1111."),
			rssItem("dashboard", "2100-02-26", "New dashboard", "It is blue. Update: it had a security hole."),
			rssItem("old", "2100-01-01", "Security breach last year", "Old news."),
		),
		"widgets.example/feed.xml": rssFeed(rssItem("w1", "2020-01-01", "Hello", "First post.")),
		goldenKEV: `{"vulnerabilities":[{"cveID":"CVE-2100-4444","vendorProject":"Vercel","product":"Next.js","vulnerabilityName":"Next.js Cache Poisoning","dateAdded":"2100-03-02"},` +
			`{"cveID":"CVE-2100-2222","vendorProject":"Acme","product":"Widget","vulnerabilityName":"Acme Widget Login Bypass","dateAdded":"2100-03-02","shortDescription":"Login bypass."},` + kevForti + `,` + kevOld + `]}`,
		goldenOSV + "modified_id.csv": "2100-03-02T01:00:00Z,GHSA-bbbb\n2100-02-28T10:00:00Z,MAL-2100-1\n",
		goldenOSV + "GHSA-bbbb.json":  `{"id":"GHSA-bbbb","summary":"Remote code execution","details":"Run anything.","published":"2100-03-02T00:00:00Z","affected":[{"package":{"ecosystem":"npm","name":"next"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"}]}]},{"package":{"ecosystem":"npm","name":"@acme/sdk"},"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"last_affected":"2.88.2"}]}]}],"database_specific":{"severity":"CRITICAL"}}`,
	},
}

// goldenCLI returns a cli on goldenConfig whose client gets answers from the
// map *day points to.
func goldenCLI(t *testing.T, day *map[string]string) *testCLI {
	c := newCLI(t)
	c.write(goldenConfig)
	c.client.HTTP = &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if ua, want := r.UserAgent(), "foghorn/test (+https://github.com/0xandi/foghorn)"; ua != want {
			t.Errorf("User-Agent %q, want %q", ua, want)
		}
		rec := httptest.NewRecorder()
		if body, ok := (*day)[r.URL.Host+r.URL.Path]; ok {
			io.WriteString(rec, body)
		} else {
			rec.WriteHeader(http.StatusNotFound)
		}
		res := rec.Result()
		res.Request = r
		return res, nil
	})}
	return c
}

// TestGoldenRun polls once a day for two days, sends the digest, and records
// what was sent and what the interfaces then show.
func TestGoldenRun(t *testing.T) {
	var day map[string]string
	c := goldenCLI(t, &day)
	var sent []string
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var b bytes.Buffer
		body, _ := io.ReadAll(r.Body)
		if err := json.Indent(&b, body, "", "  "); err != nil {
			t.Error(err)
		}
		sent = append(sent, b.String())
	}))
	defer hook.Close()
	sender, err := notify.NewSender([]string{hook.URL}, []string{hook.URL}, c.client.UserAgent, security.Format)
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(c.config().DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	now := goldenStart
	eng := goldenEngine(c, st, sender, &now)
	for i := range goldenDays {
		day, now = goldenDays[i], goldenStart.AddDate(0, 0, i)
		if err := eng.Poll(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if err := eng.SendDigest(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	golden(t, "sent.json", strings.Join(sent, "\n")+"\n")
	c.must("mark", "1", "irrelevant")
	goldenInterfaces(t, c)
	goldenPages(t, c, everyVersion)
	goldenPages(t, c, map[string]string{
		"web-results.html": "/results?show=stored&open=7",
		"web-sources.html": "/sources",
	})
}

// goldenEngine is the engine of serve and poll for c, at the time now.
func goldenEngine(c *testCLI, st *store.Store, n engine.Notifier, now *time.Time) *engine.Engine {
	log := slog.New(slog.DiscardHandler)
	a := newApp(io.Discard, c.client)
	a.ConfigPath = c.path
	return &engine.Engine{Store: st, Client: c.client.Client, Merge: a.Merge, Flavour: a.Flavour, Notify: n, Load: a.Pollers(log), Log: log,
		Since: goldenStart.AddDate(0, 0, -4), Now: func() time.Time { return *now }}
}

// oldDatabases are dumps of the databases that older versions wrote in
// TestGoldenRun: schemas 3, 4 and 5. Never regenerate them.
var oldDatabases = []string{"v0.1.0.sql", "v0.2.0.sql", "schema5.sql"}

// restore writes the database dumped in testdata/<name> where c's config
// expects it, runs changes on it, and returns its path.
func restore(t *testing.T, c *testCLI, name, changes string) string {
	t.Helper()
	dump, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	path := c.config().DatabasePath()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(string(dump) + changes); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestGoldenDatabase opens the databases of older versions, and expects the
// commands and the MCP server to show the same as TestGoldenRun, and so do the
// pages after a poll of the unchanged sources.
func TestGoldenDatabase(t *testing.T) {
	for _, name := range oldDatabases {
		t.Run(name, func(t *testing.T) {
			last := len(goldenDays) - 1
			day := goldenDays[last]
			c := goldenCLI(t, &day)
			path := restore(t, c, name, "")
			goldenInterfaces(t, c)

			st, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			now := goldenStart.AddDate(0, 0, last)
			if err := errors.Join(goldenEngine(c, st, &sendLog{}, &now).Poll(t.Context()), st.Close()); err != nil {
				t.Fatal(err)
			}
			goldenPages(t, c, everyVersion)
		})
	}
}

// goldenInterfaces records what the commands and the MCP server show for c's
// database.
func goldenInterfaces(t *testing.T, c *testCLI) {
	golden(t, "alerts.txt", c.must("alerts", "--since", "2100-01-01", "--level", "drop", "--limit", "0"))
	golden(t, "sources.txt", c.must("sources"))
	golden(t, "watch-list.txt", c.must("watch", "list"))

	st, err := store.Open(c.config().DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	golden(t, "mcp.json", mcpOutput(t, st, c.path))
}

// everyVersion are the pages that look the same on a database of v0.1.0. The
// results and the sources count the sources of an item, and v0.1.0 kept no
// record of the others that reported it.
var everyVersion = map[string]string{
	"web-dashboard.html":    "/",
	"web-searches.html":     "/searches",
	"web-technologies.html": "/technologies",
	"web-acme.html":         "/technology?id=acme",
	"web-package.html":      "/technology?id=npm:next",
}

// goldenPages records the web pages for c's database, by file name.
func goldenPages(t *testing.T, c *testCLI, pages map[string]string) {
	st, err := store.Open(c.config().DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	s := goldenWeb(c, st)
	for name, target := range pages {
		rec := webRequest(s, "GET", target, nil)
		if rec.Code != http.StatusOK {
			t.Errorf("GET %s: status %d", target, rec.Code)
		}
		golden(t, name, notGolden.ReplaceAllString(rec.Body.String(), ""))
	}
}

// notGolden is left out of the recorded pages: the styles, and the registry
// entries on offer, which change with every new entry.
var notGolden = regexp.MustCompile(`(?s)<style>.*?</style>|<button class="pick"[^\n]*\n`)

// mcpOutput lists the MCP tools with their schemas and calls each of them.
func mcpOutput(t *testing.T, st *store.Store, configPath string) string {
	t.Helper()
	serverT, clientT := mcp.NewInMemoryTransports()
	ss, err := mcpserver.NewServer(st, configPath, "test").Connect(t.Context(), serverT, nil)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(t.Context(), clientT, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cs.Close(); ss.Wait() }()

	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	enc.SetIndent("", "  ")
	add := func(v any, err error) {
		if err == nil {
			err = enc.Encode(v)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	add(cs.InitializeResult().Instructions, nil)
	add(cs.ListTools(t.Context(), nil))
	call := func(tool string, args map[string]any) {
		res, err := cs.CallTool(t.Context(), &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil || res.IsError {
			t.Fatalf("%s: %v %+v", tool, err, res)
		}
		add(map[string]any{"tool": tool, "args": args, "result": res.StructuredContent}, nil)
	}
	call("list_alerts", map[string]any{"since": "2100-01-01"})
	items, err := st.Items(store.ItemFilter{MinLevel: "drop"})
	if err != nil {
		t.Fatal(err)
	}
	for _, it := range items {
		call("get_alert", map[string]any{"id": it.ID})
	}
	call("list_watch", nil)
	call("source_health", nil)
	return out.String()
}

func goldenWeb(c *testCLI, st *store.Store) *web.Server {
	s := web.New(c.path, st, c.client)
	s.Listen, s.Log = "127.0.0.1:8484", slog.New(slog.DiscardHandler)
	s.Now = func() time.Time { return goldenStart.AddDate(0, 0, 1).Add(time.Hour) }
	s.Interval = 30 * time.Minute
	a := newApp(io.Discard, c.client)
	a.ConfigPath = c.path
	load := a.Pollers(s.Log)
	s.Describe = func() ([]core.SourceInfo, error) {
		plan, _ := load() // the watch list has a typo on purpose
		return engine.Describe(plan.Pollers, s.SourceName), nil
	}
	return s
}

func webRequest(s *web.Server, method, target string, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, target, strings.NewReader(form.Encode()))
	req.Host = s.Listen
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

// TestGoldenConfig records the starter foghorn.yaml, and how a file looks
// after edits by the command line and the web page.
func TestGoldenConfig(t *testing.T) {
	c := goldenCLI(t, &goldenDays[0])
	c.must("watch", "add", "pypi:Django", "vendor:Acme/Widget")
	c.must("watch", "add", "blog", "--name", "A Blog", "--feed", "https://blog.example/feed.xml", "--match", "security,breach")
	c.must("watch", "remove", "nosuch")
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rec := webRequest(goldenWeb(c, st), "POST", "/technology", url.Values{
		"id": {"acme"}, "name": {"Acme"}, "packages": {"npm:@acme/sdk\npypi:Acme_Tools"}, "kev": {"Acme/Widget\nAcme/Gadget"},
		"feed_url": {"https://acme.example/feed.xml?token=s3cret"}, "feed_match": {"security, breach"}, "keep": {"0"},
		"new_url": {"https://widgets.example/feed.xml"}, "new_match": {"incident"},
	})
	if loc := rec.Header().Get("Location"); rec.Code != http.StatusSeeOther || !strings.Contains(loc, "msg=Saved") {
		t.Fatalf("save: status %d, location %q, body %q", rec.Code, loc, rec.Body)
	}
	data, err := os.ReadFile(c.path)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "saved.yaml", string(data))

	c.write(strings.Replace(goldenConfig, "packages:", "packagez:", 1))
	if _, err := c.run("watch", "list"); err == nil || !strings.Contains(err.Error(), "packagez") {
		t.Errorf("a misspelled key: err = %v, want one that names it", err)
	}

	c = &testCLI{t: t, path: filepath.Join(t.TempDir(), "foghorn.yaml"), client: security.NewClient("test")}
	c.must("init")
	if data, err = os.ReadFile(c.path); err != nil {
		t.Fatal(err)
	}
	golden(t, "init.yaml", string(data))
}
