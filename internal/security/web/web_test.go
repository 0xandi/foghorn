package web

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/internal/security"
	"github.com/0xandi/foghorn/internal/security/config"
	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/store"
)

const testConfig = `# my setup
watch:
  - npm:next
  - acme
technologies:
  - id: acme
    name: Acme Cloud
    sources:
      - type: rss
        url: https://acme.example/feed.xml
        match: [security]
      - type: exec
        command: [/usr/local/bin/acme-check, --token, abc]
`

// newServer returns a Server on a fresh config file and in-memory store.
func newServer(t *testing.T) *Server {
	t.Helper()
	path := filepath.Join(t.TempDir(), "foghorn.yaml")
	if err := os.WriteFile(path, []byte(testConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	s := New(path, st, nil)
	s.Listen, s.Log = "127.0.0.1:8484", slog.New(slog.DiscardHandler)
	return s
}

// request builds a same-origin request; form is sent as a POST body.
func request(s *Server, method, target string, form url.Values) *http.Request {
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	req.Host = s.Listen
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return req
}

func serve(s *Server, req *http.Request) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec
}

// submit posts form to path and returns where it redirects and the msg and
// err it carries.
func submit(t *testing.T, s *Server, path string, form url.Values) (to, msg, errMsg string) {
	t.Helper()
	rec := serve(s, request(s, "POST", path, form))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST %s: status %d, want 303; body %q", path, rec.Code, rec.Body)
	}
	loc, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatal(err)
	}
	q := loc.Query()
	msg, errMsg = q.Get("msg"), q.Get("err")
	q.Del("msg")
	q.Del("err")
	loc.RawQuery = q.Encode()
	return loc.String(), msg, errMsg
}

// getPage fetches target and fails unless it renders with want.
func getPage(t *testing.T, s *Server, target string, want int) string {
	t.Helper()
	rec := serve(s, request(s, "GET", target, nil))
	if rec.Code != want {
		t.Fatalf("GET %s: status %d, want %d; body %q", target, rec.Code, want, rec.Body)
	}
	return rec.Body.String()
}

func loadConfig(t *testing.T, s *Server) *config.Config {
	t.Helper()
	c, err := config.Load(s.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func addItem(t *testing.T, s *Server, it core.Item) int64 {
	t.Helper()
	if it.SourceKey == "" {
		it.SourceKey = "rss:acme:https://acme.example/feed.xml?token=hidden"
	}
	it.SubjectID, it.SubjectName = "acme", "Acme Cloud"
	if err := s.Store.InsertItem(&it); err != nil {
		t.Fatal(err)
	}
	return it.ID
}

func contains(t *testing.T, body string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("page lacks %q", w)
		}
	}
}

func lacks(t *testing.T, body string, unwanted ...string) {
	t.Helper()
	for _, w := range unwanted {
		if strings.Contains(body, w) {
			t.Errorf("page shows %q", w)
		}
	}
}

// openItem is the page of everything stored, with item id opened.
func openItem(t *testing.T, s *Server, id int64) string {
	t.Helper()
	return getPage(t, s, fmt.Sprintf("/results?show=stored&open=%d", id), http.StatusOK)
}

func TestIncomingShowsWhyAndMerges(t *testing.T) {
	s := newServer(t)
	a := addItem(t, s, core.Item{Entry: core.Entry{GUID: "a", Title: "Unauthorized access to logs", URL: "https://acme.example/a",
		Keys: []string{"CVE-2026-1"}, Extra: json.RawMessage(`{"severity":"HIGH","kev":true}`)}, Level: core.LevelAlert, SentAt: time.Date(2026, 11, 4, 8, 0, 0, 0, time.UTC),
		Reason: "now actively exploited (CISA KEV)",
		Also:   []core.Report{{Source: "kev", Title: "Acme Cloud flaw", URL: "https://www.cisa.gov/kev"}}})
	b := addItem(t, s, core.Item{Entry: core.Entry{GUID: "b", Title: "Security advisory"}, Level: core.LevelDigest, Reason: `mentions "security"`})
	osv := addItem(t, s, core.Item{SourceKey: "osv:npm:next", Entry: core.Entry{GUID: "GHSA-1", Title: "Next.js cache poisoning",
		Keys: []string{"GHSA-1"}, Extra: json.RawMessage(`{"versions":"next: fixed in 15.2.3 and 14.2.30; <b>x</b>: no fixed version yet"}`)},
		Level: core.LevelDigest, Reason: "severity HIGH"})
	c := addItem(t, s, core.Item{Entry: core.Entry{GUID: "c", Title: "New pricing", Published: time.Date(2026, 10, 21, 9, 0, 0, 0, time.Local)},
		Level: core.LevelDrop, Reason: "none of the feed's match words"})

	body := openItem(t, s, a)
	contains(t, body, "Unauthorized access to logs", "Alert: now actively exploited (CISA KEV), sent as an alert", "Security advisory",
		"Keys: CVE-2026-1", "Severity: HIGH", "Actively exploited: yes", "Also reported", "CISA KEV", "Acme Cloud flaw", "acme.example",
		`<a href="/technology?id=acme">Acme Cloud</a>`)
	lacks(t, body, "token=hidden", "Versions:")
	contains(t, openItem(t, s, b), "mentions &#34;security&#34;", "in the daily digest")
	body = openItem(t, s, osv)
	contains(t, body, "Versions: next: fixed in 15.2.3 and 14.2.30; &lt;b&gt;x&lt;/b&gt;: no fixed version yet")
	lacks(t, body, "<b>x</b>")

	body = getPage(t, s, fmt.Sprintf("/results?show=dropped&open=%d", c), http.StatusOK)
	contains(t, body, "New pricing", "none of the feed&#39;s match words")
	lacks(t, body, "Security advisory")
	body = getPage(t, s, "/results?show=stored&tech=acme", http.StatusOK)
	contains(t, body, "New pricing", "Security advisory", `<option value="acme" selected>`)
	lacks(t, getPage(t, s, "/results?show=stored&tech=other", http.StatusOK), "Security advisory")
}

// Links to the first page of v0.1.0 and v0.2.0 still lead to the same items.
func TestOldIncomingLinks(t *testing.T) {
	s := newServer(t)
	for target, want := range map[string]string{
		"/?level=all&tech=acme": "/results?show=stored&tech=acme",
		"/?level=drop":          "/results?show=dropped",
		"/?tech=npm:next":       "/results?tech=npm%3Anext",
		"/?level=alert":         "/results?show=alert",
		"/?level=digest":        "/results?show=digest",
	} {
		rec := serve(s, request(s, "GET", target, nil))
		if to := rec.Header().Get("Location"); rec.Code != http.StatusFound || to != want {
			t.Errorf("GET %s: status %d to %q, want %q", target, rec.Code, to, want)
		}
	}
}

func TestIncomingShowsGroupedPosts(t *testing.T) {
	s := newServer(t)
	src := "rss:acme:https://acme.example/feed.xml?token=hidden"
	id := addItem(t, s, core.Item{SourceKey: src, Entry: core.Entry{GUID: "a", Title: "Security disclosure"}, Level: core.LevelAlert,
		Also: []core.Report{
			{Source: src, Title: "Recommendation: rotate tokens", URL: "https://acme.example/rec-1"},
			{Source: src, Title: "Preliminary report"},
			{Source: "kev", Title: "Acme Cloud flaw", URL: "https://www.cisa.gov/kev"},
		}})
	body := openItem(t, s, id)
	contains(t, body, "More posts from this source", `<a href="https://acme.example/rec-1" rel="noreferrer">Recommendation: rotate tokens</a>`,
		"Preliminary report", "Also reported", "Acme Cloud flaw")
	lacks(t, body, "token=hidden")
}

// The Incoming page says once that Foghorn only sees feeds, OSV and KEV, and
// before the first poll where to choose what to watch.
func TestIncomingSaysWhatFoghornSees(t *testing.T) {
	const limits = "No alert does not mean nothing happened: Foghorn only sees what vendors publish"
	s := newServer(t)
	contains(t, getPage(t, s, "/results", http.StatusOK), "Nothing here yet", `<a href="/technologies">Technologies</a>: what Foghorn finds`, limits)

	addItem(t, s, core.Item{Entry: core.Entry{GUID: "a", Title: "Security incident"}, Level: core.LevelAlert})
	body := getPage(t, s, "/results?show=stored", http.StatusOK)
	contains(t, body, "Security incident")
	lacks(t, body, "Nothing here yet")
	if n := strings.Count(body, limits); n != 1 {
		t.Errorf("the sentence is shown %d times, want once", n)
	}
}

func TestStatusMessageOnlyAfterOwnPost(t *testing.T) {
	s := newServer(t)
	for _, site := range []string{"same-origin", "none", "cross-site", ""} {
		req := request(s, "GET", "/technologies?err="+url.QueryEscape("bad <b>thing</b>"), nil)
		if site != "" {
			req.Header.Set("Sec-Fetch-Site", site)
		}
		body := serve(s, req).Body.String()
		shown := strings.Contains(body, `<p class="alarm" role="alert">bad &lt;b&gt;thing&lt;/b&gt;</p>`)
		if want := site == "same-origin"; shown != want {
			t.Errorf("Sec-Fetch-Site %q: status line shown = %v, want %v (a link must not set it)", site, shown, want)
		}
	}
}

func TestTechnologiesPage(t *testing.T) {
	s := newServer(t)
	os.WriteFile(s.ConfigPath, []byte(testConfig+"  - id: spare\n    name: Spare Part\n    kev: [Spare]\n"), 0o600)
	config.AddWatch(s.ConfigPath, "railwya")
	now := time.Now()
	s.Store.SaveSourceState(core.SourceState{Key: "rss:acme:https://acme.example/feed.xml", LastSuccess: now})
	s.Store.SaveSourceState(core.SourceState{Key: "exec:acme:/usr/local/bin/acme-check --token abc",
		LastError: "exit status 1", Failures: 2, FailingSince: now.Add(-time.Hour)})

	body := getPage(t, s, "/technologies", http.StatusOK)
	contains(t, body,
		"Acme Cloud", "2 feeds", "1 of 2 sources failing", `<span class="lg-yours">yours</span>`,
		"next (npm)", "1 package", "waiting for the first poll",
		"Unknown", "railwya", "check the spelling",
		`name="id" value="railway">Railway</button>`, // registry picks
		`value="spare">Spare Part</button>`,          // your own, not watched
		"All sources: 1 of 4 sources failing")
	lacks(t, body, `value="acme">Acme Cloud</button>`)
}

// A feed whose newest post is old gets a note, not a failure.
func TestFrozenFeedNote(t *testing.T) {
	s := newServer(t)
	key := "rss:acme:https://acme.example/feed.xml"
	old := time.Now().AddDate(0, 0, -200)
	s.Store.SaveSourceState(core.SourceState{Key: key, LastSuccess: time.Now(), Newest: old})

	contains(t, getPage(t, s, "/technologies", http.StatusOK), `<span class="lg-hint">a feed may have moved</span>`)
	body := getPage(t, s, "/technology?id=acme", http.StatusOK)
	contains(t, body, `<p class="muted">OK, checked `,
		`<p class="lg-hint">Newest post is from `+old.Local().Format("2 Jan 2006")+`. The feed may have moved.</p>`)
	lacks(t, body, `class="alarm"`)

	s.Store.SaveSourceState(core.SourceState{Key: key, LastSuccess: time.Now(), Newest: time.Now().AddDate(0, 0, -10)})
	lacks(t, getPage(t, s, "/technologies", http.StatusOK), "may have moved")
	lacks(t, getPage(t, s, "/technology?id=acme", http.StatusOK), "may have moved")
}

func TestAddAndRemoveWatch(t *testing.T) {
	s := newServer(t)
	to, msg, errMsg := submit(t, s, "/watch/add", url.Values{"id": {"railway"}})
	if errMsg != "" || to != "/technology?id=railway" || !strings.Contains(msg, "Now watching Railway") {
		t.Errorf("add railway: to %q msg %q err %q", to, msg, errMsg)
	}
	if _, msg, _ := submit(t, s, "/watch/add", url.Values{"id": {"railway"}}); msg != "Already watching Railway." {
		t.Errorf("add twice: %q", msg)
	}
	submit(t, s, "/watch/add", url.Values{"id": {"PyPI:Django"}})
	if _, _, errMsg := submit(t, s, "/watch/add", url.Values{"id": {"nope"}}); !strings.Contains(errMsg, "unknown technology") {
		t.Errorf("unknown id: err %q", errMsg)
	}
	if got := loadConfig(t, s).Watch; !slices.Equal(got, []string{"npm:next", "acme", "railway", "pypi:django"}) {
		t.Errorf("watch = %v", got)
	}

	to, msg, _ = submit(t, s, "/watch/remove", url.Values{"id": {"acme"}})
	if to != "/technologies" || msg != "Stopped watching acme." {
		t.Errorf("remove: to %q msg %q", to, msg)
	}
	c := loadConfig(t, s)
	if slices.Contains(c.Watch, "acme") || len(c.Technologies) != 1 {
		t.Errorf("after remove: watch %v, %d own technologies (want the definition kept)", c.Watch, len(c.Technologies))
	}
	if _, _, errMsg := submit(t, s, "/watch/remove", url.Values{"id": {"acme"}}); errMsg == "" {
		t.Error("removing twice: no error")
	}
}

func TestTechnologyPage(t *testing.T) {
	s := newServer(t)
	body := getPage(t, s, "/technology?id=acme", http.StatusOK)
	contains(t, body, `value="Acme Cloud"`, `value="https://acme.example/feed.xml"`, `value="security"`,
		"Also runs <code>/usr/local/bin/acme-check</code>", "Stop watching", `href="/results?show=stored&amp;tech=acme"`)
	lacks(t, body, "--token", "abc", "Use the registry version again")

	body = getPage(t, s, "/technology?id=railway", http.StatusOK)
	contains(t, body, `value="https://blog.railway.com/rss.xml"`, "npm:@railway/cli", "From the registry", `<button class="btn go">Watch</button>`)

	contains(t, getPage(t, s, "/technology?id=npm:next", http.StatusOK), "OSV.dev advisories for <code>npm:next</code>", "nothing to set up")
	contains(t, getPage(t, s, "/technology?id=nope", http.StatusNotFound), "knows no technology")
	contains(t, getPage(t, s, "/technology/new", http.StatusOK), `name="new_url"`, "Add and watch")
}

// railwayForm is the form for the registry's Railway entry as the page
// sends it back unchanged.
func railwayForm() url.Values {
	return url.Values{
		"id": {"railway"}, "name": {"Railway"},
		"feed_url":   {"https://blog.railway.com/rss.xml"},
		"feed_match": {"security incident, security disclosure, security advisory, breach, breached, unauthorized, unauthorised, unauthenticated, compromise, compromised, vulnerability, vulnerabilities"},
		"keep":       {"0"},
		"packages":   {"npm:@railway/cli"},
		"kev":        {""},
	}
}

func TestSaveRegistryEntry(t *testing.T) {
	s := newServer(t)
	to, msg, errMsg := submit(t, s, "/technology", railwayForm())
	if to != "/technology?id=railway" || msg != "No changes." || errMsg != "" {
		t.Errorf("unchanged: to %q msg %q err %q", to, msg, errMsg)
	}
	if c := loadConfig(t, s); len(c.Technologies) != 1 || slices.Contains(c.Watch, "railway") {
		t.Fatalf("an unchanged save wrote the config: %+v", c)
	}

	form := railwayForm()
	form.Del("keep") // untick the blog
	form.Set("packages", "npm:@railway/cli\nNPM:Next\n")
	if _, msg, errMsg := submit(t, s, "/technology", form); msg != "Saved Railway." || errMsg != "" {
		t.Fatalf("save: msg %q err %q", msg, errMsg)
	}
	c := loadConfig(t, s)
	own := c.Technologies[len(c.Technologies)-1]
	if own.ID != "railway" || len(own.Sources) != 0 || !slices.Equal(own.Packages, []string{"npm:@railway/cli", "npm:next"}) ||
		!slices.Contains(c.Watch, "railway") {
		t.Errorf("own copy %+v, watch %v", own, c.Watch)
	}
	contains(t, getPage(t, s, "/technology?id=railway", http.StatusOK), "Use the registry version again")

	if _, msg, errMsg := submit(t, s, "/technology/reset", url.Values{"id": {"railway"}}); errMsg != "" || !strings.Contains(msg, "registry") {
		t.Fatalf("reset: msg %q err %q", msg, errMsg)
	}
	if c := loadConfig(t, s); len(c.Technologies) != 1 || !slices.Contains(c.Watch, "railway") {
		t.Errorf("after reset: %d own technologies, watch %v", len(c.Technologies), c.Watch)
	}
	if _, _, errMsg := submit(t, s, "/technology/reset", url.Values{"id": {"acme"}}); errMsg == "" {
		t.Error("reset of a technology that is not in the registry: no error")
	}
}

func TestSaveKeepsExecAndEditsFeeds(t *testing.T) {
	s := newServer(t)
	form := url.Values{
		"id": {"acme"}, "name": {"Acme"},
		"feed_url": {"https://acme.example/feed.xml"}, "feed_match": {"security, breach"}, "keep": {"0"},
		"kev": {"Acme\n\nAcme/Platform"},
	}
	if _, _, errMsg := submit(t, s, "/technology", form); errMsg != "" {
		t.Fatal(errMsg)
	}
	acme := loadConfig(t, s).Technologies[0]
	if acme.Name != "Acme" || len(acme.Sources) != 2 || acme.Sources[1].Type != "exec" ||
		!slices.Equal(acme.Sources[0].Match, []string{"security", "breach"}) || !slices.Equal(acme.KEV, []string{"Acme", "Acme/Platform"}) {
		t.Errorf("acme = %+v", acme)
	}
	for _, id := range []string{"npm:next", "nope"} {
		rec := serve(s, request(s, "POST", "/technology", url.Values{"id": {id}, "name": {"x"}, "kev": {"X"}}))
		if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "cannot be edited") {
			t.Errorf("%s: status %d", id, rec.Code)
		}
	}
}

// A failed save shows the page GET shows, with the watch button.
func TestFailedSaveShowsTheTechnologyPage(t *testing.T) {
	s := newServer(t)
	s.Client = security.NewClient("test")
	rec := serve(s, request(s, "POST", "/technology", url.Values{"id": {"acme"}, "name": {"Acme"}, "new_url": {"not a url"}}))
	body := rec.Body.String()
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(body, "is not a web address") ||
		!strings.Contains(body, "Stop watching") {
		t.Errorf("status %d, body %s", rec.Code, body)
	}
}

// feedSite serves a blog page that links to its feed, the feed, and a page
// without a feed.
func feedSite(t *testing.T) *httptest.Server {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/blog", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `<html><head><link rel="alternate" type="application/atom+xml" href="/blog/atom.xml"></head><body></body></html>`)
	})
	mux.HandleFunc("/blog/atom.xml", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `<?xml version="1.0"?><feed xmlns="http://www.w3.org/2005/Atom"><title>Blog</title>
<entry><id>1</id><title>Hello</title></entry><entry><id>2</id><title>Security incident</title></entry></feed>`)
	})
	mux.HandleFunc("/about", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `<html><head><title>About</title></head><body>No feed here.</body></html>`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

func TestNewTechnology(t *testing.T) {
	s := newServer(t)
	site := feedSite(t)
	s.Client = security.NewClient("test")

	form := url.Values{"id": {""}, "name": {"Initech Cloud"}, "new_url": {site.URL + "/blog"}, "new_match": {"security, breach"}}
	to, msg, errMsg := submit(t, s, "/technology", form)
	if errMsg != "" || to != "/technology?id=initech-cloud" || !strings.Contains(msg, "Found the feed") || !strings.Contains(msg, "(2 posts)") {
		t.Fatalf("to %q msg %q err %q", to, msg, errMsg)
	}
	if strings.Contains(msg, "/blog") {
		t.Errorf("message names the URL path: %q", msg)
	}
	c := loadConfig(t, s)
	got := c.Technologies[len(c.Technologies)-1]
	if got.ID != "initech-cloud" || len(got.Sources) != 1 || got.Sources[0].URL != site.URL+"/blog/atom.xml" ||
		!slices.Equal(got.Sources[0].Match, []string{"security", "breach"}) || !slices.Contains(c.Watch, "initech-cloud") {
		t.Errorf("saved %+v, watch %v", got, c.Watch)
	}

	// Errors show the form again with what was typed.
	for _, tt := range []struct{ name, url, want string }{
		{"Initech Cloud", site.URL + "/blog", "already have a technology"},
		{"Railway", site.URL + "/blog", "in the registry already"},
		{"!!!", site.URL + "/blog", "give the technology a name"},
		{"Umbrella", site.URL + "/about", "links to none"},
		{"Umbrella", "ftp://files.example/feed", "not a web address"},
		{"Umbrella", "", "at least one"},
	} {
		rec := serve(s, request(s, "POST", "/technology", url.Values{"id": {""}, "name": {tt.name}, "new_url": {tt.url}}))
		if rec.Code != http.StatusUnprocessableEntity {
			t.Errorf("%s %s: status %d, want 422", tt.name, tt.url, rec.Code)
			continue
		}
		body := rec.Body.String()
		contains(t, body, tt.want, `value="`+tt.name+`"`, "Add and watch")
	}
	if n := len(loadConfig(t, s).Technologies); n != 2 {
		t.Errorf("failed saves changed the config: %d technologies", n)
	}
}

func TestCrossSitePostRejected(t *testing.T) {
	tests := []struct {
		header, value string
		wantCode      int
	}{
		{"Sec-Fetch-Site", "cross-site", http.StatusForbidden},
		{"Sec-Fetch-Site", "same-site", http.StatusForbidden},
		{"Origin", "https://evil.example", http.StatusForbidden},
		{"Sec-Fetch-Site", "same-origin", http.StatusSeeOther},
		{"Origin", "http://127.0.0.1:8484", http.StatusSeeOther},
	}
	for _, tt := range tests {
		t.Run(tt.header+" "+tt.value, func(t *testing.T) {
			s := newServer(t)
			req := request(s, "POST", "/watch/add", url.Values{"id": {"railway"}})
			req.Header.Set(tt.header, tt.value)
			if rec := serve(s, req); rec.Code != tt.wantCode {
				t.Fatalf("status %d, want %d", rec.Code, tt.wantCode)
			}
			added := slices.Contains(loadConfig(t, s).Watch, "railway")
			if added != (tt.wantCode == http.StatusSeeOther) {
				t.Errorf("railway added = %v", added)
			}
		})
	}
}

func TestPostBodyLimit(t *testing.T) {
	s := newServer(t)
	form := url.Values{"name": {strings.Repeat("a", 70<<10)}, "new_url": {"https://example.org/feed"}}
	if rec := serve(s, request(s, "POST", "/technology", form)); rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("status %d, want 413", rec.Code)
	}
	if c := loadConfig(t, s); len(c.Technologies) != 1 {
		t.Errorf("config changed: %d technologies", len(c.Technologies))
	}
}

func TestIDFromName(t *testing.T) {
	tests := map[string]string{
		"Acme Cloud":        "acme-cloud",
		"  Acme  Cloud!  ":  "acme-cloud",
		"--Foo_Bar.2--":     "foo-bar-2",
		"Ölwerk Status":     "lwerk-status",
		"!!!":               "",
		"":                  "",
		"already-an-id-123": "already-an-id-123",
	}
	for name, want := range tests {
		if got := idFromName(name); got != want {
			t.Errorf("idFromName(%q) = %q, want %q", name, got, want)
		}
	}
}

// Foghorn's pages follow the shell's rules: no <style> element (kit.css has
// the rules), and nothing the content security policy or the htmx rules
// forbid: inline scripts, event handler attributes, javascript: or js:
// values, htmx attributes other than the allowed ones.
func TestPageTemplateRules(t *testing.T) {
	if strings.Contains(strings.ToLower(pageHTML), "<style") {
		t.Error("page.html has a <style> element")
	}
	var bad []string
	for _, m := range regexp.MustCompile(`(?i)<script\b[^>]*>`).FindAllString(pageHTML, -1) {
		if !strings.Contains(m, "src=") {
			bad = append(bad, m)
		}
	}
	bad = append(bad, regexp.MustCompile(`(?i)hx-on|hx-vars|hx-vals|javascript:|\bjs:|\son[a-z]+\s*=`).FindAllString(pageHTML, -1)...)
	for _, m := range regexp.MustCompile(`\bhx-[a-z-]+`).FindAllString(pageHTML, -1) {
		if !slices.Contains([]string{"hx-boost", "hx-get", "hx-post", "hx-target", "hx-select", "hx-swap", "hx-trigger", "hx-include", "hx-sync", "hx-push-url"}, m) {
			bad = append(bad, m)
		}
	}
	if len(bad) > 0 {
		t.Errorf("page.html: %q", bad)
	}
}
