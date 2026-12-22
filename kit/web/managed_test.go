package web_test

import (
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/store"
	"github.com/0xandi/foghorn/kit/web"
)

// watchServer is the server of an app without a deadline, whose searches are
// managed: two watched projects, one of them with no search any more.
func watchServer(t *testing.T) (*web.Server, map[string]int64) {
	t.Helper()
	s, _ := rServer(t, false)
	s.Describe = nil
	s.App.Subject = "project"
	s.App.SubjectShort = "proj"
	s.Flavour = &core.Flavour{Results: "Incoming", Facts: []core.Fact{
		{Key: "severity", Type: core.FactText, Label: "Severity", Policy: core.PolicyKeep},
		{Key: "listed", Type: core.FactBool, Label: "Listed", Policy: core.PolicyKeep}}}
	s.ManagedURL = func(sr core.Search) string { return "/project?id=" + sr.Subjects[0] }
	s.SubjectURL = func(id string) string { return "/project?id=" + id }
	sr := core.Search{Name: "Acme", Managed: "watch:acme", Subjects: []string{"acme"}, AsRated: true, NoAmount: true, Notify: core.NotifyNow}
	if err := s.Store.SaveManaged(&sr, rNow); err != nil {
		t.Fatal(err)
	}
	ids, hits := map[string]int64{}, map[int64]core.Hit{}
	for _, it := range []struct {
		title, subject string
		level          core.Level
		age            time.Duration
	}{{"Breach", "acme", core.LevelAlert, time.Hour}, {"Patch", "acme", core.LevelDigest, 48 * time.Hour}, {"Chatter", "acme", core.LevelDrop, time.Hour}, {"Gone", "old", core.LevelAlert, 48 * time.Hour}} {
		item := core.Item{SourceKey: "rss:" + it.subject + ":https://" + it.subject + ".example/feed", SubjectID: it.subject, SubjectName: strings.ToUpper(it.subject),
			Entry: core.Entry{GUID: it.title, Title: it.title, URL: "https://" + it.subject + ".example/" + it.title, Keys: []string{"K-" + it.title}, Extra: []byte(`{"severity":"high","listed":true}`)},
			Level: it.level, Reason: "says " + it.title, SeenAt: rNow.Add(-it.age),
			Also: []core.Report{{Source: "rss:" + it.subject + ":https://" + it.subject + ".example/feed", Title: "Later post"}, {Source: "rss:x:https://news.example/feed", Title: "Other report", URL: "https://news.example/1"}}}
		if err := s.Store.InsertItem(&item); err != nil {
			t.Fatal(err)
		}
		ids[it.title] = item.ID
		if it.subject == "acme" {
			hits[item.ID] = core.Hit{Where: core.HitAll}
		}
	}
	if err := s.Store.SetMatches(sr.ID, hits, rNow); err != nil {
		t.Fatal(err)
	}
	return s, ids
}

func TestStoredViews(t *testing.T) {
	s, ids := watchServer(t)
	body := rGet(t, s, "/results", http.StatusOK)
	rHas(t, body, `<h1 class="h1">Incoming</h1>`, "<title>Incoming", "Breach", "Patch", `value="dropped" aria-pressed="false" form="rf">Dropped<b>1</b>`, `>Everything stored<b>4</b>`)
	rLacks(t, body, "Chatter", "Gone")
	body = rGet(t, s, "/results?show=dropped", http.StatusOK)
	rHas(t, body, "Chatter", `aria-pressed="true" form="rf">Dropped<b>1</b>`)
	rLacks(t, body, "Breach", "Gone")
	body = rGet(t, s, "/results?show=stored&proj=old", http.StatusOK)
	rHas(t, body, "Gone", `<option value="old" selected>OLD</option>`, `>Everything stored<b>1</b>`)
	rLacks(t, body, "Breach", "Chatter")

	// The opened item, here one without records.
	body = rGet(t, s, "/results?show=stored&open="+id(ids["Gone"]), http.StatusOK)
	rHas(t, body, `<a href="/project?id=old">OLD</a>`, "Alert: says Gone, alert not sent", "Severity: high", "Listed: ", "Keys: K-Gone",
		`<a href="https://old.example/Gone" rel="noreferrer">Open in old.example</a>`,
		"More posts from this source", "Later post", "Also reported", `<a href="https://news.example/1" rel="noreferrer">Other report</a> <span class="muted">news.example</span>`)
}

func TestOldInboxLinks(t *testing.T) {
	s, _ := watchServer(t)
	for from, want := range map[string]string{
		"/?level=drop":            "/results?show=dropped",
		"/?level=all&proj=acme":   "/results?proj=acme&show=stored",
		"/?level=alert":           "/results?show=alert",
		"/?level=digest&proj=a":   "/results?proj=a&show=digest",
		"/?proj=acme":             "/results?proj=acme",
		"/?level=&proj=":          "/results",
		"/?level=nonsense&proj=a": "/results?proj=a",
	} {
		res := do(t, s, http.MethodGet, from, nil)
		if got := res.Header.Get("Location"); res.StatusCode != http.StatusFound || got != want {
			t.Errorf("%s: %d to %q, want %q", from, res.StatusCode, got, want)
		}
	}
}

// An app without kinds has the levels as views, over everything stored; one
// with kinds shows no levels, so an old link leads to all.
func TestLevelViews(t *testing.T) {
	s, _ := watchServer(t)
	body := rGet(t, s, "/results?show=alert", http.StatusOK)
	rHas(t, body, "Breach", "Gone", `value="alert" aria-pressed="true" form="rf">Alerts<b>2</b>`, `>Digest<b>1</b>`)
	rLacks(t, body, "Patch", "Chatter")
	body = rGet(t, s, "/results?show=digest", http.StatusOK)
	rHas(t, body, "Patch")
	rLacks(t, body, "Breach", "Gone", "Chatter")

	s, _ = rServer(t, true)
	rLacks(t, rGet(t, s, "/results", http.StatusOK), ">Alerts<")
	if to := do(t, s, http.MethodGet, "/?level=alert", nil).Header.Get("Location"); to != "/results" {
		t.Errorf("with kinds: %q", to)
	}
}

// Without deadlines the list says when a post was published, or else seen;
// the opened item says both.
func TestDates(t *testing.T) {
	s, ids := watchServer(t)
	it, err := s.Store.Item(ids["Breach"])
	if err != nil {
		t.Fatal(err)
	}
	seen := `<time datetime="` + it.SeenAt.UTC().Format(time.RFC3339) + `">` + core.Relative(it.SeenAt, s.Now(), s.Flavour.Loc()) + `</time>`
	rHas(t, rGet(t, s, "/results", http.StatusOK), "seen "+seen)
	it.Published = it.SeenAt.Add(-50 * time.Hour)
	if err := s.Store.UpdateItem(it); err != nil {
		t.Fatal(err)
	}
	published := `<time datetime="` + it.Published.UTC().Format(time.RFC3339) + `">` + core.Relative(it.Published, s.Now(), s.Flavour.Loc()) + `</time>`
	rHas(t, rGet(t, s, "/results?open="+id(it.ID), http.StatusOK), `">, `+published, "Published: "+published+". Seen: "+seen)

	s, _ = rServer(t, true)
	rLacks(t, rGet(t, s, "/results", http.StatusOK), "<time")
}

func TestDashboardWithoutDeadline(t *testing.T) {
	s, _ := watchServer(t)
	body := rGet(t, s, "/", http.StatusOK)
	rHas(t, body, `<h1 class="h1">1 new since yesterday</h1>`, "Breach", `<p style="margin-top: 4px">ACME</p>`)
	rLacks(t, body, "close", "Closing", `class="cal"`, "Chatter")
	s.Now = func() time.Time { return rNow.AddDate(0, 0, 3) }
	rHas(t, rGet(t, s, "/", http.StatusOK), `<h1 class="h1">Nothing new since yesterday</h1>`)

	// No Flavour at all is a Flavour without words and facts.
	s, _ = rServer(t, false)
	s.Flavour = nil
	for _, path := range []string{"/", "/results", "/favourites", "/searches", "/searches/new", "/sources"} {
		rGet(t, s, path, http.StatusOK)
	}
}

func TestManagedSearch(t *testing.T) {
	s, _ := watchServer(t)
	body := page(t, s, http.MethodGet, "/searches?menu=1", nil, http.StatusOK)
	has(t, body, "Acme</h2>", "Alerts at once, the rest daily", `<a class="btn quiet" href="/project?id=acme" aria-label="Settings for Acme">Settings</a>`)
	hasNot(t, body, "Menu for Acme", `action="/searches/delete"`)
	s.ManagedURL = nil
	hasNot(t, page(t, s, http.MethodGet, "/searches", nil, http.StatusOK), "Settings for Acme")

	form := url.Values{"id": {"1"}, "paused": {"1"}, "name": {"Mine"}, "notify": {"never"}}
	for _, path := range []string{"/searches/pause", "/searches/delete", "/searches/save"} {
		to, err := url.Parse(redirect(t, s, path, form))
		if err != nil || to.Path != "/searches" || to.Query().Get("err") != store.ErrManaged.Error() {
			t.Errorf("%s: %v, %v", path, to, err)
		}
	}
	if res := do(t, s, http.MethodGet, "/searches/edit?id=1", nil); res.StatusCode != http.StatusSeeOther {
		t.Errorf("edit: %d", res.StatusCode)
	}
	if sr, err := s.Store.Search(1); err != nil || sr.Name != "Acme" || sr.Paused || !sr.DeletedAt.IsZero() {
		t.Errorf("search %+v, %v", sr, err)
	}
	if err := s.Store.DeleteSearch(1, rNow); !errors.Is(err, store.ErrManaged) {
		t.Error(err)
	}
}

// The kind is offered only when the flavour has kinds, and written to the
// config file.
func TestSourceKind(t *testing.T) {
	s, _ := sServer(t)
	path := filepath.Join(t.TempDir(), "testapp.yaml")
	if err := os.WriteFile(path, []byte("sources: []\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	s.ConfigPath = path
	_, body, _ := sDo(t, s, "GET", "/sources", nil)
	sHas(t, body, `<label class="lab" for="ki">Look for</label>`, `<option value="residency">Residency</option>`)
	form := url.Values{"name": {"Board"}, "url": {"https://board.example/feed"}, "arrival": {"feed"}, "kind": {"nonsense"}}
	if code, body, _ := sDo(t, s, "POST", "/sources/add", form); code != http.StatusUnprocessableEntity || !strings.Contains(body, "unknown kind") {
		t.Errorf("unknown kind: %d", code)
	}
	form.Set("kind", "residency")
	if code, _, _ := sDo(t, s, "POST", "/sources/add", form); code != http.StatusSeeOther {
		t.Errorf("add: %d", code)
	}
	if b, _ := os.ReadFile(path); !strings.Contains(string(b), "kind: residency") {
		t.Errorf("config:\n%s", b)
	}
	s.Flavour = &core.Flavour{}
	if _, body, _ := sDo(t, s, "GET", "/sources", nil); strings.Contains(body, `name="kind"`) {
		t.Error("a kind is offered without kinds")
	}
}
