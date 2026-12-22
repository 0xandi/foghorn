package web_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/internal/kittest"
	"github.com/0xandi/foghorn/kit/sources"
	"github.com/0xandi/foghorn/kit/store"
	"github.com/0xandi/foghorn/kit/web"
)

// The Sources page's time: 16:37 on 22 December.
var sNow = time.Date(2026, 12, 22, 16, 37, 0, 0, time.UTC)

const (
	sMailKey   = "mail:gigs:${U}@mail.example/INBOX?from=alerts@agency.example"
	sRobotsKey = "page:gigs:https://shy.example/gigs/"
	sQuietKey  = "page:gigs:https://quiet.example/gigs/"
)

// sServer is a gigs app with five sources: the board (running), the
// hall (paused), a mailbox that cannot sign in, a page whose robots.txt
// refuses, and a page that fails otherwise.
func sServer(t *testing.T) (*web.Server, *[]string) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "kit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	kittest.Seed(t, st, sNow)
	infos := []core.SourceInfo{
		{Key: kittest.Board, Name: "Gig Board", Note: "Gigs from many venues", Arrival: core.ArrivalFeed, Access: core.AccessOpen, Scope: core.ScopePlatform, Asks: true},
		{Key: sMailKey, Name: "Agency mail", Note: "Its alert mails", Arrival: core.ArrivalMail, Access: core.AccessLogin, Scope: core.ScopePlatform, Config: true},
		{Key: kittest.Hall, Name: "Example Hall", Note: "Its own list", Arrival: core.ArrivalFeed, Access: core.AccessOpen, Scope: core.ScopeOrganisation, Org: "Example Hall", Config: true},
		{Key: sRobotsKey, Name: "Shy Club", Arrival: core.ArrivalPage, Access: core.AccessOpen, Scope: core.ScopeOrganisation, Config: true},
		{Key: sQuietKey, Name: "Quiet Bar", Arrival: core.ArrivalPage, Access: core.AccessOpen, Scope: core.ScopeOrganisation, Config: true},
	}
	save := func(s core.SourceState) {
		if err := st.SaveSourceState(s); err != nil {
			t.Fatal(err)
		}
	}
	save(core.SourceState{Key: kittest.Board, BaselineAt: sNow.Add(-72 * time.Hour), LastSuccess: sNow.Add(-time.Hour)})
	save(core.SourceState{Key: kittest.Hall, LastSuccess: time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)})
	if err := st.SetSourcePaused(kittest.Hall, true); err != nil {
		t.Fatal(err)
	}
	failing := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	save(core.SourceState{Key: sMailKey, LastSuccess: failing.Add(-time.Hour), Failures: 3, FailingSince: failing, LastError: "the login was refused", ErrorKind: "auth"})
	save(core.SourceState{Key: sRobotsKey, Failures: 1, FailingSince: failing, LastError: "robots", ErrorKind: "robots"})
	save(core.SourceState{Key: sQuietKey, Failures: 2, FailingSince: failing, LastError: "quiet.example answered 500 Internal Server Error"})
	var read []string
	cfg := filepath.Join(t.TempDir(), "gigs.yaml")
	if err := os.WriteFile(cfg, []byte("sources:\n  - type: rss\n    name: Gig Board\n    url: https://board.example/feed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := &web.Server{App: core.App{Name: "Gigs", Command: "gigs"}, Store: st, Listen: "127.0.0.1:8484", Log: slog.New(slog.DiscardHandler),
		Flavour:    kittest.Flavour(),
		Describe:   func() ([]core.SourceInfo, error) { return infos, nil },
		ReadNow:    func(key string) error { read = append(read, key); return nil },
		Client:     sources.NewClient(core.App{Command: "gigs"}),
		ConfigPath: cfg, AddSources: true, Interval: 6 * time.Hour,
		Now: func() time.Time { return sNow },
	}
	return s, &read
}

func sDo(t *testing.T, s *web.Server, method, target string, form url.Values) (int, string, http.Header) {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, target, body)
	req.Host = "127.0.0.1:8484"
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	return rec.Code, rec.Body.String(), rec.Header()
}

func sHas(t *testing.T, page string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(page, w) {
			t.Errorf("page lacks %s", w)
		}
	}
}

func TestSourcesPage(t *testing.T) {
	s, _ := sServer(t)
	code, page, _ := sDo(t, s, "GET", "/sources", nil)
	if code != http.StatusOK {
		t.Fatalf("GET /sources: %d\n%s", code, page)
	}
	board, mail, hall := web.SourceID(kittest.Board), web.SourceID(sMailKey), web.SourceID(kittest.Hall)
	sHas(t, page,
		`<title>Sources · Gigs</title>`,
		`<h1 class="h1">Sources</h1><p class="muted">Delivered and matched count the last 30 days.`,
		// Notices: the mailbox, the shy page, the quiet bar.
		`<section class="note" aria-label="Problem"><div><p><strong>Agency mail cannot sign in.</strong> The login was refused on 18 December.</p><p class="muted">Change the secret it reads from the config file, then press Sign in again.</p></div><form method="post" action="/sources/read" style="display:contents"><input type="hidden" name="sid" value="`+mail+`"><input type="hidden" name="back" value="/sources"><button class="btn go" id="retry-`+mail+`">Sign in again</button></form></section>`,
		`<p><strong>Shy Club does not allow reading.</strong> Its robots.txt refused on 18 December.</p></div>`,
		`<p><strong>Quiet Bar cannot be read.</strong> The last try failed on 18 December: quiet.example answered 500 Internal Server Error.</p></div>`,
		`">Try again</button>`, `<button class="btn go" id="retry-`,
		// Groups with their notes.
		`<h2 class="h2">Platforms</h2><p class="muted" style="margin-bottom: 18px">They collect items from many organisations.</p>`,
		`<h2 class="h2">Individual venues</h2><p class="muted" style="margin-bottom: 18px">They publish only their own items.</p>`,
		// The board: running, read an hour ago, next in 6 hours, its counts.
		`<tr><th scope="row"><a href="/sources?settings=`+board+`#settings">Gig Board</a><br><span class="muted" style="font-weight: 400">Gigs from many venues</span></th><td><span style="font-weight: 600">Running</span></td><td>Today, 15:37</td><td>Today, 21:37</td><td class="n">8</td><td class="n">`,
		`<input type="hidden" name="paused" value="1"><button class="btn" id="pause-`+board+`" aria-label="Pause Gig Board">Pause</button>`,
		// The hall: paused, read on 18 December.
		`<td><span style="color: var(--mist)">Paused</span></td><td>18 December</td><td>Not planned</td>`,
		`<input type="hidden" name="paused" value="0"><button class="btn" id="pause-`+hall+`" aria-label="Start Example Hall">Start</button>`,
		`<span style="color: var(--alarm); font-weight: 700">Cannot sign in</span></td><td>18 December</td><td>Not planned</td>`,
		`<span style="color: var(--alarm); font-weight: 700">Not allowed</span></td><td>Never</td>`,
		`<span style="color: var(--alarm); font-weight: 700">Cannot read</span>`,
		// Add a source, as a platform.
		`<h2 class="h2">Add a source</h2>`,
		`<button class="pill" id="scope-platform" name="scope" value="platform" aria-pressed="true">Platform<b></b></button><button class="pill" id="scope-organisation" name="scope" value="organisation" aria-pressed="false">Individual venue or promoter<b></b></button>`,
		`<label class="lab" for="nm">Name of the platform</label><input class="in" id="nm" name="name" value=""><p class="muted" style="margin-top: 6px">The venue or promoter is read from each item.</p>`,
		`<option value="page" selected>A web page with a list</option><option value="feed">A feed (RSS or Atom)</option><option disabled>A mailbox (set up in the config file)</option>`,
		// Settings of the first source, which asks.
		`<section class="sheet" id="settings" style="display: flex; flex-direction: column; gap: 20px"><h2 class="h2">Gig Board settings</h2>`,
		`<option value="6h0m0s" selected>Every 6 hours</option><option value="1h0m0s">Every hour</option><option value="24h0m0s">Once a day</option>`,
		`<option value="searches" selected>Only what my searches need</option><option value="all">Every new gig</option>`,
		`<button class="btn" id="read-`+board+`" style="align-self: flex-start">Read Gig Board now</button>`,
	)
	if strings.Contains(page, "To remove it") {
		t.Error("the board is not from the config file: no remove line")
	}
	if strings.Count(page, `<section class="note"`) != 3 {
		t.Error("want three notices")
	}

	// The settings of another source; the organisation pill.
	_, page, _ = sDo(t, s, "GET", "/sources?settings="+hall+"&scope=organisation", nil)
	sHas(t, page, `<h2 class="h2">Example Hall settings</h2>`,
		`<p class="muted">To remove it, delete it from the config file.</p>`,
		`aria-pressed="true">Individual venue or promoter<b></b></button>`,
		`<label class="lab" for="nm">Name of the venue or promoter</label>`,
		`Everything found here gets this name as its venue or promoter.`)
	if strings.Contains(page, `for="sc"`) {
		t.Error("the hall does not ask: no Ask it for")
	}
}

func TestSourcesActions(t *testing.T) {
	s, read := sServer(t)
	board, hall := web.SourceID(kittest.Board), web.SourceID(kittest.Hall)
	state := func(key string) core.SourceState {
		st, err := s.Store.SourceState(key)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}

	code, _, h := sDo(t, s, "POST", "/sources/pause", url.Values{"sid": {board}, "paused": {"1"}, "back": {"/sources?settings=" + board}})
	if code != http.StatusSeeOther || h.Get("Location") != "/sources?focus=pause-"+board+"&settings="+board || !state(kittest.Board).Paused {
		t.Errorf("pause: %d %s", code, h.Get("Location"))
	}
	_, reloaded, _ := sDo(t, s, "GET", h.Get("Location"), nil)
	sHas(t, reloaded, `id="pause-`+board+`" aria-label="Start Gig Board" autofocus>`, `name="back" value="/sources?settings=`+board+`"`)
	sDo(t, s, "POST", "/sources/pause", url.Values{"sid": {hall}, "paused": {"0"}})
	if state(kittest.Hall).Paused {
		t.Error("start: the hall is still paused")
	}
	before, _ := s.Store.SourceStates()
	for _, path := range []string{"/sources/pause", "/sources/settings", "/sources/read"} {
		code, body, _ := sDo(t, s, "POST", path, url.Values{"sid": {"000000000000"}, "paused": {"1"}, "every": {"1h"}})
		if code != http.StatusNotFound || !strings.Contains(body, "No such source.") {
			t.Errorf("%s with an unknown sid: %d %s", path, code, body)
		}
	}
	if after, _ := s.Store.SourceStates(); len(after) != len(before) {
		t.Errorf("an unknown sid made a row: %d states, were %d", len(after), len(before))
	}

	code, _, h = sDo(t, s, "POST", "/sources/settings", url.Values{"sid": {board}, "every": {"1h0m0s"}, "ask": {"all"}})
	if st := state(kittest.Board); code != http.StatusSeeOther || st.Every != time.Hour || st.Ask != "all" {
		t.Errorf("settings: %d, every %s, ask %q", code, st.Every, st.Ask)
	}
	if loc, _ := url.Parse(h.Get("Location")); loc.Query().Get("msg") != "Gig Board settings saved." || loc.Fragment != "settings" {
		t.Errorf("settings redirect: %s", h.Get("Location"))
	}
	sDo(t, s, "POST", "/sources/settings", url.Values{"sid": {hall}, "every": {"6h0m0s"}, "ask": {"all"}})
	if st := state(kittest.Hall); st.Every != 0 || st.Ask != "" {
		t.Errorf("the app's interval is stored as 0 and the hall asks nothing: %s %q", st.Every, st.Ask)
	}
	_, page, _ := sDo(t, s, "GET", "/sources", nil)
	sHas(t, page, `<option value="1h0m0s" selected>Every hour</option>`, `<option value="all" selected>Every new gig</option>`)

	code, _, h = sDo(t, s, "POST", "/sources/read", url.Values{"sid": {hall}, "back": {"/sources"}})
	if loc, _ := url.Parse(h.Get("Location")); code != http.StatusSeeOther || len(*read) != 1 || (*read)[0] != kittest.Hall ||
		loc.Query().Get("msg") != "Example Hall will be read within a minute." {
		t.Errorf("read now: %d %v %s", code, *read, h.Get("Location"))
	}
	s.ReadNow = nil
	if _, page, _ := sDo(t, s, "GET", "/sources", nil); strings.Contains(page, "now</button>") {
		t.Error("Read now without ReadNow")
	}
}

func TestSourcesAdd(t *testing.T) {
	s, _ := sServer(t)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			w.Write([]byte("User-agent: gigs\nDisallow: /private/\n"))
		case "/gigs/":
			w.Write([]byte(`<a href="/gigs/one" lang="de">Konzert im Hafen</a><a href="/gigs/two">Folk &amp; friends</a><a href="/about">About</a>`))
		case "/private/":
			w.Write([]byte(`<a href="/private/x">X</a>`))
		case "/empty/":
			w.Write([]byte(`<p>Nothing here</p>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer site.Close()
	form := url.Values{"scope": {"organisation"}, "name": {"Harbour Club"}, "url": {site.URL + "/gigs/"}, "arrival": {"page"}}
	code, page, _ := sDo(t, s, "POST", "/sources/test", form)
	if code != http.StatusOK {
		t.Fatalf("test: %d", code)
	}
	sHas(t, page,
		`<input class="in" id="nm" name="name" value="Harbour Club">`,
		`<h3 class="h3">Found 2</h3><ul class="rows"><li style="padding: 14px 0"><h3 style="font: 600 17px/1.4 var(--text); overflow-wrap: break-word; hyphens: auto"><span class="clamp">Konzert im Hafen</span></h3><p class="muted">127.0.0.1</p></li>`,
		`<span class="clamp">Folk &amp; friends</span>`,
		`<form method="post" action="/sources/add" style="display:contents"><input type="hidden" name="scope" value="organisation"><input type="hidden" name="name" value="Harbour Club">`,
		`<button class="btn go" style="align-self: flex-start">Add it</button>`)

	for path, want := range map[string]string{
		"/private/": "The site&#39;s robots.txt does not allow reading this address.",
		"/empty/":   "Nothing found: the page has no links to pages below it.",
		"/gone/":    "It could not be read: 127.0.0.1",
	} {
		f := url.Values{"name": {"X"}, "url": {site.URL + path}, "arrival": {"page"}}
		code, page, _ := sDo(t, s, "POST", "/sources/test", f)
		if code != http.StatusOK || !strings.Contains(page, `<p class="alarm" role="alert">`+want) || strings.Contains(page, "Add it") {
			t.Errorf("test %s: %d, want %q", path, code, want)
		}
	}
	f := url.Values{"name": {"X"}, "url": {site.URL + "/gigs/"}, "arrival": {"feed"}}
	if _, page, _ := sDo(t, s, "POST", "/sources/test", f); !strings.Contains(page, "This address is not an RSS or Atom feed.") {
		t.Error("a page tested as a feed")
	}
	if code, page, _ := sDo(t, s, "POST", "/sources/test", url.Values{"url": {site.URL}, "arrival": {"page"}}); code != http.StatusUnprocessableEntity || !strings.Contains(page, `<p class="alarm" role="alert">Give it a name.</p>`) {
		t.Errorf("no name: %d", code)
	}

	code, _, h := sDo(t, s, "POST", "/sources/add", form)
	if loc, _ := url.Parse(h.Get("Location")); code != http.StatusSeeOther || loc.Path != "/sources" || loc.Query().Get("msg") != "Added Harbour Club." {
		t.Fatalf("add: %d %s", code, h.Get("Location"))
	}
	data, _ := os.ReadFile(s.ConfigPath)
	if want := "  - type: page\n    name: Harbour Club\n    scope: organisation\n    url: " + site.URL + "/gigs/\n"; !strings.HasSuffix(string(data), want) {
		t.Errorf("config:\n%s", data)
	}
	code, page, _ = sDo(t, s, "POST", "/sources/add", form)
	if code != http.StatusUnprocessableEntity || !strings.Contains(page, "Harbour Club reads this address already") {
		t.Errorf("added twice: %d", code)
	}

	s.AddSources = false
	if _, page, _ := sDo(t, s, "GET", "/sources", nil); strings.Contains(page, "Add a source") {
		t.Error("Add a source without AddSources")
	}
	if code, _, _ := sDo(t, s, "POST", "/sources/test", form); code != http.StatusNotFound {
		t.Errorf("test without AddSources: %d", code)
	}
}

func TestSourcesNone(t *testing.T) {
	s, _ := sServer(t)
	s.Describe = func() ([]core.SourceInfo, error) { return nil, nil }
	_, page, _ := sDo(t, s, "GET", "/sources", nil)
	sHas(t, page, `<section class="sheet"><p>No sources yet.</p></section>`, `<h2 class="h2">Add a source</h2>`)
	if strings.Contains(page, "Platforms") || strings.Contains(page, "settings</h2>") {
		t.Error("no groups and no settings without sources")
	}
}
