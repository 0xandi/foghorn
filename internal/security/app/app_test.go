package app

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0xandi/foghorn/internal/security"
	"github.com/0xandi/foghorn/internal/security/config"
	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/store"
)

// testCLI runs foghorn commands against one config file in a temp directory.
type testCLI struct {
	t      *testing.T
	path   string
	client *security.Client
}

func newCLI(t *testing.T) *testCLI {
	return &testCLI{t: t, path: filepath.Join(t.TempDir(), "foghorn.yaml"), client: security.NewClient("test")}
}

// run executes one command and returns its stdout.
func (c *testCLI) run(args ...string) (string, error) {
	var out bytes.Buffer
	cmd := newApp(&out, c.client).root()
	cmd.SetArgs(append(args, "--config", c.path))
	cmd.SetErr(io.Discard)
	err := cmd.ExecuteContext(context.Background())
	return out.String(), err
}

// must runs a command that has to succeed.
func (c *testCLI) must(args ...string) string {
	c.t.Helper()
	out, err := c.run(args...)
	if err != nil {
		c.t.Fatalf("foghorn %s: %v", strings.Join(args, " "), err)
	}
	return out
}

func (c *testCLI) config() *config.Config {
	c.t.Helper()
	cfg, err := config.Load(c.path)
	if err != nil {
		c.t.Fatal(err)
	}
	return cfg
}

// write replaces the config file.
func (c *testCLI) write(yaml string) {
	c.t.Helper()
	if err := os.WriteFile(c.path, []byte(yaml), 0o600); err != nil {
		c.t.Fatal(err)
	}
}

func TestInit(t *testing.T) {
	c := newCLI(t)
	out := c.must("init")
	if !strings.Contains(out, "Wrote "+c.path) || !strings.Contains(out, "foghorn poll --config "+c.path+" --since 7d --dry-run") {
		t.Errorf("init printed %q", out)
	}
	if _, err := c.run("init"); err == nil {
		t.Error("second init overwrote the file")
	}
	if _, err := newCLI(t).run("watch", "list"); err == nil ||
		!strings.Contains(err.Error(), "foghorn init") {
		t.Errorf("missing config error = %v, want a hint to run init", err)
	}
}

func TestWatchAddRemoveList(t *testing.T) {
	c := newCLI(t)
	c.must("init")
	fixtures(t, c.client, map[string]string{"/kev.json": kevCatalogue(t, kevRow{"Fortinet", "FortiOS", 1})})

	out := c.must("watch", "add", "NPM:Next", "vendor:Fortinet", "railway")
	for _, want := range []string{
		"Already watching Railway (railway).",
		"Now watching next (npm) (npm:next): 1 package.",
		"Now watching Fortinet (vendor:Fortinet): KEV Fortinet.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("watch add printed %q, missing %q", out, want)
		}
	}
	if w := c.config().Watch; !slices.Contains(w, "npm:next") || !slices.Contains(w, "vendor:Fortinet") {
		t.Fatalf("watch list = %v", w)
	}

	before := c.config().Watch
	if _, err := c.run("watch", "add", "npm:react", "nosuch"); err == nil || !strings.Contains(err.Error(), `"nosuch"`) {
		t.Errorf("unknown id error = %v", err)
	}
	if after := c.config().Watch; !slices.Equal(before, after) {
		t.Errorf("a failed add changed the watch list: %v -> %v", before, after)
	}

	if err := config.AddWatch(c.path, "nosuch"); err != nil {
		t.Fatal(err)
	}
	out = c.must("watch", "list")
	if !strings.Contains(out, "npm:next") || !strings.Contains(out, "next (npm)") || !strings.Contains(out, "nosuch") ||
		!strings.Contains(out, "UNKNOWN") {
		t.Errorf("watch list printed:\n%s", out)
	}

	out = c.must("watch", "remove", "npm:next")
	if !strings.Contains(out, "Stopped watching npm:next.") || slices.Contains(c.config().Watch, "npm:next") {
		t.Errorf("remove printed %q, watch list %v", out, c.config().Watch)
	}
	if _, err := c.run("watch", "remove", "npm:next"); err == nil || !strings.Contains(err.Error(), "foghorn watch list") {
		t.Errorf("removing an unwatched id: err = %v, want a pointer to foghorn watch list", err)
	}
}

func TestWatchAddFeed(t *testing.T) {
	c := newCLI(t)
	c.must("init")
	c.must("watch", "add", "acme", "--name", "Acme Cloud", "--feed", "https://acme.example/feed.xml", "--match", "security, breach,")
	cfg := c.config()
	want := security.Technology{ID: "acme", Name: "Acme Cloud", Sources: []core.Source{
		{Type: "rss", URL: "https://acme.example/feed.xml", Match: []string{"security", "breach"}},
	}}
	if len(cfg.Technologies) != 1 || fmt.Sprint(cfg.Technologies[0]) != fmt.Sprint(want) || !slices.Contains(cfg.Watch, "acme") {
		t.Fatalf("technologies = %+v, watch = %v", cfg.Technologies, cfg.Watch)
	}

	for _, args := range [][]string{
		{"watch", "add", "railway", "--feed", "https://x.example/feed"},      // registry id
		{"watch", "add", "a", "b", "--feed", "https://x.example/feed"},       // two ids
		{"watch", "add", "npm:next", "--name", "Next"},                       // --name without --feed
		{"watch", "add", "other", "--feed", "ftp://x.example/feed"},          // not http(s)
		{"watch", "add", "acme", "--feed", "https://acme.example/other.xml"}, // already defined
	} {
		if _, err := c.run(args...); err == nil {
			t.Errorf("foghorn %s succeeded", strings.Join(args, " "))
		}
	}
}

// seed stores items in the database of c's config and returns their ids.
func (c *testCLI) seed(items ...core.Item) []int64 {
	c.t.Helper()
	st, err := store.Open(c.config().DatabasePath())
	if err != nil {
		c.t.Fatal(err)
	}
	defer st.Close()
	var ids []int64
	for _, it := range items {
		if err := st.InsertItem(&it); err != nil {
			c.t.Fatal(err)
		}
		ids = append(ids, it.ID)
	}
	return ids
}

func TestAlertsAndMark(t *testing.T) {
	c := newCLI(t)
	c.must("init")
	now := time.Now()
	item := func(guid, tech, title string, level core.Level, age time.Duration) core.Item {
		return core.Item{SourceKey: "test", SubjectID: tech, SubjectName: tech, Level: level, SeenAt: now.Add(-age),
			Entry: core.Entry{GUID: guid, Title: title, URL: "https://example.org/" + guid}}
	}
	ids := c.seed(
		item("a", "railway", "Security incident \x1b[31mred", core.LevelAlert, time.Hour),
		item("d", "nextjs", "Security release", core.LevelDigest, 2*time.Hour),
		item("x", "nextjs", "Conference recap", core.LevelDrop, 3*time.Hour),
		item("old", "railway", "Old breach", core.LevelAlert, 30*24*time.Hour),
	)

	tests := []struct {
		args       []string
		want, skip []string
	}{
		{[]string{"alerts"}, []string{"Security incident [31mred", "Security release", "https://example.org/a"}, []string{"Conference recap", "Old breach", "\x1b"}},
		{[]string{"alerts", "--level", "alert"}, []string{"Security incident"}, []string{"Security release"}},
		{[]string{"alerts", "--level", "drop"}, []string{"Conference recap"}, nil},
		{[]string{"alerts", "--tech", "nextjs"}, []string{"Security release"}, []string{"Security incident"}},
		{[]string{"alerts", "--since", "60d", "--limit", "1"}, []string{"Security incident"}, []string{"Old breach", "Security release"}},
		{[]string{"alerts", "--since", "60d"}, []string{"Old breach"}, nil},
		{[]string{"alerts", "--since", "60d", "--limit", "0"}, []string{"Old breach", "Security incident", "Security release"}, nil},
	}
	for _, tt := range tests {
		out := c.must(tt.args...)
		for _, w := range tt.want {
			if !strings.Contains(out, w) {
				t.Errorf("%v: output lacks %q:\n%s", tt.args, w, out)
			}
		}
		for _, s := range tt.skip {
			if strings.Contains(out, s) {
				t.Errorf("%v: output has %q:\n%s", tt.args, s, out)
			}
		}
	}

	out := c.must("mark", fmt.Sprint(ids[1]), "irrelevant")
	if !strings.Contains(out, "irrelevant: Security release") {
		t.Errorf("mark printed %q", out)
	}
	if out := c.must("alerts", "--tech", "nextjs"); !strings.Contains(out, "irrelevant") {
		t.Errorf("alerts does not show the mark:\n%s", out)
	}
	for _, args := range [][]string{{"mark", "999", "relevant"}, {"mark", "abc", "relevant"}, {"mark", "1", "maybe"}} {
		if _, err := c.run(args...); err == nil {
			t.Errorf("foghorn %s succeeded", strings.Join(args, " "))
		}
	}
}

func TestSources(t *testing.T) {
	c := newCLI(t)
	c.write("watch: [acme, npm:next]\ntechnologies:\n  - id: acme\n    name: Acme\n    sources:\n      - type: rss\n        url: https://acme.example/feed.xml\n")
	st, err := store.Open(c.config().DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	err = st.SaveSourceState(core.SourceState{Key: "osv:npm", LastSuccess: time.Now(), Failures: 3, LastError: "HTTP 503",
		SkipUntil: time.Now().Add(time.Hour)})
	st.Close()
	if err != nil {
		t.Fatal(err)
	}
	out := c.must("sources")
	lines := strings.Split(strings.TrimSpace(out), "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[1], "kev") ||
		!strings.HasPrefix(lines[2], "osv:npm ") || !strings.Contains(lines[2], "HTTP 503 (paused until") ||
		!strings.HasPrefix(lines[3], "rss:acme:https://acme.example/feed.xml") || !strings.Contains(lines[3], "never") {
		t.Errorf("sources printed (want kev, osv:npm and the feed, no package baselines):\n%s", out)
	}
}

// Secrets are only needed by the commands that send: the others work in a
// shell without them (the service may be the only place they are set).
func TestSecretsOnlyNeededToSend(t *testing.T) {
	c := newCLI(t)
	c.write("watch: [vendor:Acme]\nnotify:\n  alert: [\"ntfy://ntfy.sh/${FOGHORN_TEST_UNSET_TOPIC}\"]\n")
	for _, args := range [][]string{{"alerts"}, {"watch", "list"}, {"sources"}} {
		c.must(args...)
	}
	for _, args := range [][]string{{"poll"}, {"test-notify"}} {
		if _, err := c.run(args...); err == nil || !strings.Contains(err.Error(), "FOGHORN_TEST_UNSET_TOPIC") {
			t.Errorf("foghorn %s: err = %v, want it to name the unset variable", strings.Join(args, " "), err)
		}
	}
}

func TestRegistryCheckReportsBrokenConfig(t *testing.T) {
	c := newCLI(t)
	if _, err := c.run("registry", "check", "nosuch"); err == nil || !strings.Contains(err.Error(), "unknown technology") {
		t.Errorf("without a config: err = %v, want unknown technology", err)
	}
	c.write("watch: [acme]\ntechnologies:\n  - id: acme\n    name: Acme\n    sources:\n      - type: rss\n" +
		"        url: https://acme.example/feed.xml\n        mach: [security]\n")
	if _, err := c.run("registry", "check", "acme"); err == nil || !strings.Contains(err.Error(), "mach") {
		t.Errorf("with a typo in the config: err = %v, want the YAML error", err)
	}
}

// A feed server's status text could hold terminal escape sequences.
func TestRegistryCheckSanitisesErrors(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, buf, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		buf.WriteString("HTTP/1.1 404 Not Found \x1b]0;pwned\x07\x1b[2K\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
		buf.Flush()
	}))
	defer srv.Close()
	c := newCLI(t)
	c.write("watch: [acme]\ntechnologies:\n  - id: acme\n    name: Acme\n    sources:\n      - type: rss\n        url: " + srv.URL + "/feed.xml\n")
	out, err := c.run("registry", "check", "acme")
	if err == nil || !strings.Contains(out, "FAILED: ") || !strings.Contains(out, "404") || strings.ContainsAny(out, "\x1b\x07") {
		t.Errorf("err = %v, output %q: want a FAILED line without control characters", err, out)
	}
}

// roundTripFunc answers HTTP requests without a network.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// A feed whose newest post is over 180 days old gets a warning line; the
// exit status stays zero.
func TestRegistryCheckWarnsOnFrozenFeed(t *testing.T) {
	c := newCLI(t)
	c.write("watch: [acme]\ntechnologies:\n  - id: acme\n    name: Acme\n    sources:\n      - type: rss\n        url: https://acme.example/feed.xml\n")
	// answer makes every feed, the registry's too, end with a post from newest.
	// The KEV catalogue and OSV, which the check without an id reads too, get
	// files under which those checks pass.
	shared, _, _ := sharedFixtures(t)
	c.client.KEVURL, c.client.OSVBase = "https://shared.test/kev.json", "https://shared.test"
	answer := func(newest time.Time) {
		body := `<?xml version="1.0"?><rss version="2.0"><channel><title>Blog</title><item><guid>1</guid>` +
			`<title>Last post</title><pubDate>` + newest.Format(time.RFC1123Z) + `</pubDate></item></channel></rss>`
		c.client.HTTP.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
			status, body := http.StatusOK, body
			if r.URL.Host == "shared.test" {
				var ok bool
				if body, ok = shared[r.URL.Path]; !ok {
					status = http.StatusNotFound
				}
			}
			return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		})
	}
	old := time.Now().AddDate(0, 0, -200)
	frozen := "looks frozen, newest post " + old.Local().Format("2006-01-02")
	answer(old)

	if out, err := c.run("registry", "check", "acme"); err != nil || !strings.Contains(out, "\n  warning: "+frozen+"\n") {
		t.Errorf("check acme: err = %v, output %q: want a warning line and no error", err, out)
	}

	out, err := c.run("registry", "check")
	var oks, warnings int
	for l := range strings.Lines(out) {
		switch {
		case strings.HasPrefix(l, "ok ") && strings.Contains(l, " rss "): // a feed, not a KEV or OSV check
			oks++
		case strings.HasPrefix(l, "warning: ") && strings.HasSuffix(l, ": "+frozen+"\n"):
			warnings++
		}
	}
	if err != nil || oks == 0 || warnings != oks {
		t.Errorf("check all: err = %v, %d ok and %d warning lines, output:\n%s", err, oks, warnings, out)
	}

	answer(time.Now().AddDate(0, 0, -10))
	if out := c.must("registry", "check", "acme"); strings.Contains(out, "warning") {
		t.Errorf("fresh feed warned:\n%s", out)
	}
}

func TestPollWhileAnotherPollRuns(t *testing.T) {
	c := newCLI(t)
	c.write("watch: [vendor:Acme]\n")
	st, err := store.Open(c.config().DatabasePath())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ok, err := st.Lock("poll", now, now.Add(time.Hour))
	st.Close()
	if !ok || err != nil {
		t.Fatalf("Lock = %v, %v", ok, err)
	}
	var log bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))

	_, err = c.run("poll")
	if !errors.Is(err, engine.ErrPollRunning) || !strings.Contains(err.Error(), "try again") {
		t.Errorf("err = %v, want ErrPollRunning with a hint", err)
	}
	if !strings.Contains(log.String(), "no notify URLs") {
		t.Errorf("poll without notify URLs did not warn; log:\n%s", log.String())
	}
}

func TestPollPings(t *testing.T) {
	var pings atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/kev.json":
			io.WriteString(w, `{"vulnerabilities":[{"cveID":"CVE-2020-0001","vendorProject":"Acme","product":"Widget","dateAdded":"2020-01-01"}]}`)
		case "/ping/check-1234":
			pings.Add(1)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	t.Setenv("FOGHORN_TEST_PING", "check-1234")
	c := newCLI(t)
	c.client.KEVURL = srv.URL + "/kev.json"
	c.write("watch: [vendor:Acme]\nping_url: " + srv.URL + "/ping/${FOGHORN_TEST_PING}\n")

	c.must("poll", "--since", "7d", "--dry-run")
	if n := pings.Load(); n != 0 {
		t.Errorf("a dry run pinged %d times", n)
	}
	c.must("poll")
	if n := pings.Load(); n != 1 {
		t.Errorf("poll pinged %d times, want 1", n)
	}

	c.write("watch: [vendor:Acme]\nping_url: hc.example.org/ping/check-1234\n")
	if _, err := c.run("poll"); err == nil || !strings.Contains(err.Error(), "ping_url") || strings.Contains(err.Error(), "check-1234") {
		t.Errorf("bad ping_url: err = %v, want one naming ping_url without the URL", err)
	}
}

func TestPollDryRun(t *testing.T) {
	now := time.Now()
	feed := fmt.Sprintf(`<?xml version="1.0"?><rss version="2.0"><channel><title>Acme</title>
<item><guid>1</guid><title>Security incident at Acme</title><pubDate>%s</pubDate></item>
<item><guid>2</guid><title>Security update for the CLI</title><pubDate>%s</pubDate></item>
<item><guid>3</guid><title>New region</title><pubDate>%s</pubDate></item>
<item><guid>4</guid><title>Old breach</title><pubDate>%s</pubDate></item>
</channel></rss>`, now.Add(-time.Hour).Format(time.RFC1123Z), now.Add(-2*time.Hour).Format(time.RFC1123Z),
		now.Add(-3*time.Hour).Format(time.RFC1123Z), now.AddDate(0, 0, -30).Format(time.RFC1123Z))
	kev := fmt.Sprintf(`{"vulnerabilities":[
{"cveID":"CVE-2026-0001","vendorProject":"Acme","product":"Widget","vulnerabilityName":"Widget auth bypass","dateAdded":%q},
{"cveID":"CVE-2020-0001","vendorProject":"Acme","product":"Widget","vulnerabilityName":"Old bug","dateAdded":"2020-01-01"}]}`,
		now.Format("2006-01-02"))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/feed.xml":
			io.WriteString(w, feed)
		case "/kev.json":
			io.WriteString(w, kev)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c := newCLI(t)
	c.client.KEVURL = srv.URL + "/kev.json"
	c.client.OSVBase = srv.URL
	c.write(fmt.Sprintf("watch: [acme, vendor:Acme]\ntechnologies:\n  - id: acme\n    name: Acme Cloud\n    sources:\n"+
		"      - type: rss\n        url: %s/feed.xml\n        match: [security, breach]\n", srv.URL))

	out := c.must("poll", "--since", "7d", "--dry-run")
	for _, want := range []string{
		"[ALERT] Acme Cloud\nSecurity incident at Acme",
		"[ALERT] Acme\nAcme Widget: Widget auth bypass",
		"Foghorn digest",
		"- [digest] Security update for the CLI",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run output lacks %q:\n%s", want, out)
		}
	}
	for _, skip := range []string{"New region", "Old breach", "Old bug"} {
		if strings.Contains(out, skip) {
			t.Errorf("dry run output has %q:\n%s", skip, out)
		}
	}
	if _, err := os.Stat(c.config().DatabasePath()); !os.IsNotExist(err) {
		t.Errorf("dry run created the database: %v", err)
	}

	// Without --since only the digest's health summary is printed.
	if out := c.must("poll", "--dry-run"); !strings.HasPrefix(out, "Foghorn digest ") ||
		!strings.Contains(out, "\nNothing new since ") || strings.Contains(out, "[ALERT]") {
		t.Errorf("dry run without --since printed:\n%s", out)
	}
}

// A web.token from the environment is checked after expansion, before serve
// starts anything.
func TestServeRefusesShortToken(t *testing.T) {
	c := newCLI(t)
	t.Setenv("FOGHORN_TEST_WEB_TOKEN", "too-short")
	c.write("watch: [vendor:Acme]\nweb:\n  listen: 127.0.0.1:0\n  token: ${FOGHORN_TEST_WEB_TOKEN}\n")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := newApp(io.Discard, c.client).root()
	cmd.SetArgs([]string{"serve", "--config", c.path})
	cmd.SetErr(io.Discard)
	err := cmd.ExecuteContext(ctx)
	if err == nil || !strings.Contains(err.Error(), "web.token is shorter than 16 characters") {
		t.Errorf("err = %v, want a short-token error", err)
	}
}

// Whoever can change foghorn.yaml can run commands through exec sources,
// so the commands that run sources refuse a file other users can write.
func TestExecSourcesNeedPrivateConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no mode bits on Windows")
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	c := newCLI(t)
	c.client.KEVURL, c.client.OSVBase = srv.URL+"/kev.json", srv.URL
	marker := filepath.Join(t.TempDir(), "ran")
	c.write("watch: [acme]\ntechnologies:\n  - id: acme\n    name: Acme\n    sources:\n" +
		"      - type: exec\n        command: [touch, " + marker + "]\n")
	if err := os.Chmod(c.path, 0o620); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"poll"}, {"poll", "--dry-run", "--since", "7d"}, {"registry", "check", "acme"}} {
		_, err := c.run(args...)
		if err == nil || !strings.Contains(err.Error(), "other users can change it: run chmod go-w "+c.path) {
			t.Errorf("foghorn %s: err = %v, want a chmod hint", strings.Join(args, " "), err)
		}
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the command ran")
	}
	c.must("watch", "list") // commands that run nothing still work

	if err := os.Chmod(c.path, 0o600); err != nil {
		t.Fatal(err)
	}
	c.must("poll", "--dry-run", "--since", "7d")
	if _, err := os.Stat(marker); err != nil {
		t.Errorf("the command did not run once the file was private: %v", err)
	}
}

// The program under its own name says that name in every hint, and keeps the
// names of the files.
func TestCommandName(t *testing.T) {
	was := security.App.Command
	security.App.Command = "foghorn-security"
	t.Cleanup(func() { security.App.Command = was })

	c := newCLI(t)
	out := c.must("init") + c.must("watch", "add", "--help") + c.must("mcp", "--help") + c.must("poll", "--help") + c.must("version")
	for _, want := range []string{
		`"foghorn-security registry list"`, "foghorn-security poll --config", "foghorn-security watch add railway",
		"-- foghorn-security mcp --config /path/to/foghorn.yaml", "$FOGHORN_CONFIG", "foghorn-security test",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q", want)
		}
	}
	data, err := os.ReadFile(c.path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"foghorn-security serve"`) || !strings.Contains(string(data), "/foghorn\n") {
		t.Errorf("the starter file:\n%s", data)
	}
	_, err = c.run("watch", "remove", "nosuch")
	for text, where := range map[string]string{out: "output", string(data): "starter file", fmt.Sprint(err): "error"} {
		if strings.Contains(text, "foghorn ") {
			t.Errorf("the %s names the command foghorn:\n%s", where, text)
		}
	}
	if ua := c.client.UserAgent; !strings.HasPrefix(ua, "foghorn/test ") {
		t.Errorf("User-Agent %q", ua)
	}
	if got := filepath.Base(c.config().DatabasePath()); got != "foghorn.db" {
		t.Errorf("database %q", got)
	}
}
