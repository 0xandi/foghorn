package web_test

import (
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/internal/kittest"
	"github.com/0xandi/foghorn/kit/store"
	"github.com/0xandi/foghorn/kit/web"
)

var searchNow = time.Date(2026, 12, 21, 16, 37, 0, 0, time.UTC)

// searchServer serves the gigs flavour with the seeded items and searches.
func searchServer(t *testing.T) (*web.Server, kittest.Fixture) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	fx := kittest.Seed(t, st, searchNow)
	s := &web.Server{App: core.App{Name: "Testapp", Command: "testapp", Subject: "project"}, Store: st, Listen: "127.0.0.1:8484",
		Log: slog.New(slog.DiscardHandler), Flavour: kittest.Flavour(), Now: func() time.Time { return searchNow }}
	s.Describe = func() ([]core.SourceInfo, error) {
		return []core.SourceInfo{
			{Key: kittest.Board, Name: "Gig board", Scope: core.ScopePlatform},
			{Key: kittest.Hall, Name: "Example Hall", Scope: core.ScopeOrganisation, Org: "Example Hall"},
		}, nil
	}
	// The shell's "end" closes a modal page. It belongs to page.html; the
	// definition here keeps this test independent of it.
	s.Templates = `{{define "end"}}</div></body></html>{{end}}`
	return s, fx
}

func do(t *testing.T, s *web.Server, method, path string, form url.Values) *http.Response {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	r := httptest.NewRequest(method, "http://127.0.0.1:8484"+path, body)
	if form != nil {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, r)
	return rec.Result()
}

func page(t *testing.T, s *web.Server, method, path string, form url.Values, code int) string {
	t.Helper()
	res := do(t, s, method, path, form)
	b, _ := io.ReadAll(res.Body)
	if res.StatusCode != code {
		t.Fatalf("%s %s: status %d, want %d\n%s", method, path, res.StatusCode, code, b)
	}
	return string(b)
}

func redirect(t *testing.T, s *web.Server, path string, form url.Values) string {
	t.Helper()
	res := do(t, s, http.MethodPost, path, form)
	if res.StatusCode != http.StatusSeeOther {
		b, _ := io.ReadAll(res.Body)
		t.Fatalf("POST %s: status %d\n%s", path, res.StatusCode, b)
	}
	return res.Header.Get("Location")
}

func has(t *testing.T, body string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("missing %q", w)
		}
	}
}

func hasNot(t *testing.T, body string, want ...string) {
	t.Helper()
	for _, w := range want {
		if strings.Contains(body, w) {
			t.Errorf("unexpected %q", w)
		}
	}
}

func TestSearchCards(t *testing.T) {
	s, fx := searchServer(t)
	jazz, summer := fx.Searches["Jazz nights"], fx.Searches["Summer festivals"]
	body := page(t, s, http.MethodGet, "/searches", nil, http.StatusOK)
	has(t, body, "<title>Searches · Testapp</title>",
		`<h1 class="h1">Searches</h1><button class="btn go" id="new-search" form="sn">New search</button>`,
		`<form id="sn" method="get" action="/searches/new" style="display:contents"></form>`,
		`<article class="card" data-off="false">`,
		`<h2 class="dim" style="font: 700 21px/1.3 var(--text); padding-top: 6px">Jazz nights</h2>`,
		fmt.Sprintf(`<button class="icon" type="submit" id="menu-%d" name="menu" value="%d" form="sg" aria-label="Menu for Jazz nights" aria-expanded="false" aria-controls="m-%d" style="margin-right: -10px">`, jazz, jazz, jazz),
		`<dt class="muted">Open now</dt><dd class="num" style="font-size: 38px">3</dd>`,
		`<p class="muted">Tells you at once</p>`,
		fmt.Sprintf(`<button class="btn quiet" type="submit" id="settings-%d" name="id" value="%d" form="se" aria-label="Settings for Jazz nights">Settings</button>`, jazz, jazz),
		`<p class="muted">Daily summary</p>`,
		`<article class="card" data-off="true">`, `<p class="muted">Paused</p>`)
	hasNot(t, body, `class="menu"`, "autofocus", "deleted.")

	body = page(t, s, http.MethodGet, fmt.Sprintf("/searches?menu=%d&focus=menu-%d", summer, summer), nil, http.StatusOK)
	has(t, body, fmt.Sprintf(`id="menu-%d" name="menu" value="" form="sg" aria-label="Menu for Summer festivals" aria-expanded="true" aria-controls="m-%d" style="margin-right: -10px" autofocus>`, summer, summer),
		fmt.Sprintf(`<div class="menu" id="m-%d">`, summer), `<input type="hidden" name="paused" value="0"><button>Resume</button>`,
		`<button style="color: var(--alarm)">Delete</button>`)

	st := s.Store
	if err := st.DeleteSearch(jazz, searchNow); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSearch(fx.Searches["Folk"], searchNow); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSearch(fx.Searches["Everything from Example Hall"], searchNow); err != nil {
		t.Fatal(err)
	}
	if err := st.DeleteSearch(summer, searchNow); err != nil {
		t.Fatal(err)
	}
	body = page(t, s, http.MethodGet, "/searches", nil, http.StatusOK)
	has(t, body, `<p>No searches yet. A search picks what your sources deliver.</p>`, `id="new-search"`)
}

func TestSearchPauseDeleteUndo(t *testing.T) {
	s, fx := searchServer(t)
	jazz := fx.Searches["Jazz nights"]
	id := fmt.Sprint(jazz)
	if to := redirect(t, s, "/searches/pause", url.Values{"id": {id}, "paused": {"1"}}); to != "/searches?focus=menu-"+id {
		t.Errorf("pause went to %s", to)
	}
	if sr, _ := s.Store.Search(jazz); !sr.Paused {
		t.Error("not paused")
	}
	if m, _ := s.Store.SearchCounts("deadline", searchNow, searchNow); m[jazz].Open != 3 {
		t.Errorf("a paused search keeps its matches: %+v", m[jazz])
	}
	redirect(t, s, "/searches/pause", url.Values{"id": {id}, "paused": {"0"}})
	if sr, _ := s.Store.Search(jazz); sr.Paused {
		t.Error("not resumed")
	}

	if to := redirect(t, s, "/searches/delete", url.Values{"id": {id}}); to != "/searches?undo="+id {
		t.Errorf("delete went to %s", to)
	}
	body := page(t, s, http.MethodGet, "/searches?undo="+id, nil, http.StatusOK)
	has(t, body, `<div role="status" style="display: flex; flex-wrap: wrap; align-items: center; gap: 12px"><p>“Jazz nights” deleted.</p><form method="post" action="/searches/restore" style="display:contents"><input type="hidden" name="id" value="`+id+`"><button class="btn" autofocus>Undo</button></form></div>`)
	hasNot(t, body, ">Jazz nights</h2>")
	if m, _ := s.Store.Matches(fx.Items["quartet"]); len(m) != 0 && m[0].SearchID == jazz {
		t.Error("a deleted search keeps its matches")
	}
	if to := redirect(t, s, "/searches/restore", url.Values{"id": {id}}); to != "/searches?focus=menu-"+id {
		t.Errorf("restore went to %s", to)
	}
	body = page(t, s, http.MethodGet, "/searches?focus=menu-"+id, nil, http.StatusOK)
	has(t, body, ">Jazz nights</h2>", `aria-controls="m-`+id+`" style="margin-right: -10px" autofocus>`)
	hasNot(t, body, "deleted.")
	if m, _ := s.Store.SearchCounts("deadline", searchNow, searchNow); m[jazz].Open != 3 {
		t.Errorf("restore rebuilds the matches: %+v", m[jazz])
	}
	// Undo shows only for a deleted search.
	hasNot(t, page(t, s, http.MethodGet, "/searches?undo="+id, nil, http.StatusOK), "deleted.")
	if to := redirect(t, s, "/searches/delete", url.Values{"id": {"x"}}); !strings.Contains(to, "err=") {
		t.Errorf("a bad id went to %s", to)
	}
}

// draftForm is the form of a new draft as the modal posts it.
func draftForm() url.Values {
	return url.Values{
		"id": {""}, "opener": {"new-search"}, "name": {"Folk and jazz"},
		"kinds": {"gig", "residency"}, "stages": {"announced", "open", "booked"},
		"words_new": {""}, "not_new": {""}, "orgs": {""},
		"min_amount": {"0"}, "min_days": {"0"}, "no_amount_set": {"1"}, "no_amount": {"1"},
		"sources": {web.SourceID(kittest.Board), web.SourceID(kittest.Hall)}, "notify": {"summary"},
	}
}

func TestSearchModalNew(t *testing.T) {
	s, _ := searchServer(t)
	body := page(t, s, http.MethodGet, "/searches/new", nil, http.StatusOK)
	has(t, body, "<title>New search · Testapp</title>",
		`<div class="fh veil" style="background: rgba(5,8,8,.74)"><div class="modal" role="dialog" aria-modal="true" aria-labelledby="mt">`,
		`<form method="post" action="/searches/save" id="sf" hx-post="/searches/preview" hx-trigger="change, keyup changed delay:400ms" hx-target="#preview" hx-select="#preview" hx-swap="outerHTML">`,
		`<button class="vh" tabindex="-1" aria-hidden="true" name="op" value="add" formaction="/searches/draft" hx-post="/searches/draft" hx-target="body" hx-select="unset" hx-swap="unset">Add</button>`,
		`<input type="hidden" name="id" value=""><input type="hidden" name="opener" value="new-search">`,
		`<h2 class="h2" id="mt">New search</h2><button class="icon" data-close form="mclose" aria-label="Close">`,
		`<input class="in" id="nm" name="name" value="" autofocus>`,
		`<p class="lab">Look for</p><div class="pills" role="group" aria-label="Look for"><button class="pill" id="p-kinds-0" name="op" value="flip:kinds:gig" formaction="/searches/draft" hx-post="/searches/draft" hx-target="body" hx-select="unset" hx-swap="unset" aria-pressed="true">Gigs<b></b></button>`,
		`<p class="lab">Stage</p>`, `<p class="lab">Or a genre</p>`, `aria-pressed="false">Jazz<b></b></button>`,
		`<label class="lab" for="by">Venue or promoter</label><input class="in" id="by" name="orgs" placeholder="Anyone" value="">`,
		`<p class="lab">Place, none means everywhere</p>`, `>Germany<b></b>`, `>Spain<b></b>`,
		`<option value="0" selected>Any fee</option><option value="500">500 EUR</option><option value="2000">2k EUR</option><option value="10000">10k EUR</option>`,
		`<label class="lab" for="dy">Time left to apply</label>`, `<option value="7">At least 7 days</option>`,
		`<input type="hidden" name="no_amount_set" value="1"><label class="check" style="margin-top: -10px"><input type="checkbox" name="no_amount" value="1" checked>Include gigs that state no fee</label>`,
		`<p class="lab">Platforms to read</p>`, `id="p-sources-0" name="op" value="flip:sources:`+web.SourceID(kittest.Board)+`" formaction="/searches/draft" hx-post="/searches/draft" hx-target="body" hx-select="unset" hx-swap="unset" aria-pressed="true">Gig board<b></b>`,
		`<p class="lab">Individual venues to read</p>`, `id="p-sources-1"`, `aria-pressed="true">Example Hall<b></b>`,
		`id="p-notify-1" name="op" value="set:notify:summary" formaction="/searches/draft" hx-post="/searches/draft" hx-target="body" hx-select="unset" hx-swap="unset" aria-pressed="true">In the daily summary<b></b>`,
		`<section aria-label="Preview" id="preview" style="flex: 2 1 280px; min-width: 0; padding: 24px 28px; background: var(--night)">`,
		`<span class="num" style="font-size: 60px">9</span><span class="h3">of 9 open gigs match</span>`,
		`<p class="muted">No words set, so everything fits</p>`,
		`<button class="btn quiet" form="mclose">Cancel</button><button class="btn go">Save search</button></div>`,
		`<form id="mclose" method="get" action="/searches"><input type="hidden" name="focus" value="new-search"></form>`,
		`<input type="hidden" name="kinds" value="gig"><input type="hidden" name="kinds" value="residency">`)
	hasNot(t, body, "Strong or urgent", "Wrong match?", `role="alert"`, "sources\" value=\"rss:")
	// The cards stay under the modal.
	has(t, body, ">Jazz nights</h2>")

	// Add a word: Enter or Add posts op add.
	f := draftForm()
	f.Set("words_new", " jazz* ")
	f.Set("op", "add")
	body = page(t, s, http.MethodPost, "/searches/draft", f, http.StatusOK)
	has(t, body, `<input type="hidden" name="words" value="jazz*"><span class="word">jazz*<button name="op" value="drop:words:jazz*" formaction="/searches/draft" hx-post="/searches/draft" hx-target="body" hx-select="unset" hx-swap="unset" aria-label="Remove jazz*">`,
		`<input class="in" id="words" name="words_new" placeholder="Add a word" value="" style="flex: 1 1 180px; width: auto; min-width: 0" autofocus>`,
		`<span class="num" style="font-size: 60px">3</span><span class="h3">of 9 open gigs match</span>`,
		`<span class="clamp"><mark>Jazz</mark> quartet wanted for winter nights</span>`, `<p class="muted">Title says “jazz*”</p>`,
		`<button class="btn quiet" style="padding: 0" name="op" value="drop:words:jazz*" formaction="/searches/draft" hx-post="/searches/draft" hx-target="body" hx-select="unset" hx-swap="unset">Wrong match? Remove “jazz*”</button>`,
		`<h3 lang="en" style="font: 600 17px/1.4 var(--text); overflow-wrap: break-word; hyphens: auto">`)
	hasNot(t, body, `id="nm" name="name" value="Folk and jazz" autofocus`)

	// A word that is not valid stays in the field with the error.
	f = draftForm()
	f.Set("words_new", "ja*zz")
	f.Set("op", "add")
	body = page(t, s, http.MethodPost, "/searches/draft", f, http.StatusOK)
	has(t, body, `value="ja*zz" style="flex: 1 1 180px; width: auto; min-width: 0" autofocus>`, `<p class="alarm" role="alert" style="margin-top: 6px">“ja*zz”: a * may only end a word.</p>`)

	// Pills flip, and focus stays on the pressed one.
	f = draftForm()
	f.Set("op", "flip:kinds:residency")
	body = page(t, s, http.MethodPost, "/searches/draft", f, http.StatusOK)
	has(t, body, `id="p-kinds-1" name="op" value="flip:kinds:residency" formaction="/searches/draft" hx-post="/searches/draft" hx-target="body" hx-select="unset" hx-swap="unset" aria-pressed="false" autofocus>Residencies`)
	hasNot(t, body, `name="kinds" value="residency"`)
	f = draftForm()
	f.Set("op", "flip:sources:"+web.SourceID(kittest.Hall))
	body = page(t, s, http.MethodPost, "/searches/draft", f, http.StatusOK)
	has(t, body, `id="p-sources-1" name="op" value="flip:sources:`+web.SourceID(kittest.Hall)+`" formaction="/searches/draft" hx-post="/searches/draft" hx-target="body" hx-select="unset" hx-swap="unset" aria-pressed="false" autofocus>Example Hall`)
	f = draftForm()
	f.Set("op", "set:notify:now")
	body = page(t, s, http.MethodPost, "/searches/draft", f, http.StatusOK)
	has(t, body, `id="p-notify-0" name="op" value="set:notify:now" formaction="/searches/draft" hx-post="/searches/draft" hx-target="body" hx-select="unset" hx-swap="unset" aria-pressed="true" autofocus>At once`,
		`<input type="hidden" name="notify" value="now">`,
		`<p class="muted" style="margin-top: 6px">Good matches at once, the rest in the daily summary.</p>`)
	f = draftForm()
	f.Set("op", "flip:places:ESP")
	body = page(t, s, http.MethodPost, "/searches/draft", f, http.StatusOK)
	has(t, body, `<input type="hidden" name="places" value="ESP">`, `aria-pressed="true" autofocus>Spain<b></b>`,
		`<span class="num" style="font-size: 60px">2</span>`)

	// An unchecked box stays unchecked.
	f = draftForm()
	f.Del("no_amount")
	f.Set("op", "flip:codes:folk")
	body = page(t, s, http.MethodPost, "/searches/draft", f, http.StatusOK)
	has(t, body, `<input type="checkbox" name="no_amount" value="1">Include`, `<p class="muted">Genre matches</p>`)
	hasNot(t, body, "Wrong match?")
}

func TestSearchPreviewAndSave(t *testing.T) {
	s, _ := searchServer(t)
	f := draftForm()
	f.Set("words_new", "jazz*")
	body := page(t, s, http.MethodPost, "/searches/preview", f, http.StatusOK)
	if !strings.HasPrefix(body, `<section aria-label="Preview" id="preview"`) || !strings.HasSuffix(strings.TrimSpace(body), "</section>") {
		t.Errorf("preview is not only the section:\n%s", body)
	}
	has(t, body, `<span class="num" style="font-size: 60px">3</span>`)

	// No source: refused, nothing saved.
	f = draftForm()
	f.Del("sources")
	body = page(t, s, http.MethodPost, "/searches/save", f, http.StatusUnprocessableEntity)
	has(t, body, `<p class="alarm" role="alert">Pick at least one source.</p>`, `<span class="num" style="font-size: 60px">0</span>`)
	f = draftForm()
	f.Del("kinds")
	body = page(t, s, http.MethodPost, "/searches/save", f, http.StatusUnprocessableEntity)
	has(t, body, `<p class="alarm" role="alert" style="margin-top: 6px">Pick at least one.</p>`)
	f = draftForm()
	f.Add("words", "ja*zz")
	page(t, s, http.MethodPost, "/searches/save", f, http.StatusUnprocessableEntity)
	if list, _ := s.Store.Searches(); len(list) != 4 {
		t.Fatalf("%d searches after refused saves", len(list))
	}

	// Saved: all pressed is stored as empty, the typed word is added, the
	// matches are built.
	f = draftForm()
	f.Set("words_new", "jazz*")
	f.Set("name", "  ")
	to := redirect(t, s, "/searches/save", f)
	list, _ := s.Store.Searches()
	sr := list[len(list)-1]
	if to != fmt.Sprintf("/searches?focus=settings-%d", sr.ID) {
		t.Errorf("save went to %s", to)
	}
	if sr.Name != core.UnnamedSearch || len(sr.Sources) != 0 || len(sr.Kinds) != 0 || len(sr.Stages) != 0 || !sr.NoAmount || sr.Notify != core.NotifySummary || len(sr.Words) != 1 {
		t.Errorf("saved %+v", sr)
	}
	if m, _ := s.Store.SearchCounts("deadline", searchNow, searchNow); m[sr.ID].Open != 3 {
		t.Errorf("matches of the new search: %+v", m[sr.ID])
	}
	body = page(t, s, http.MethodGet, to, nil, http.StatusOK)
	has(t, body, fmt.Sprintf(`id="settings-%d" name="id" value="%d" form="se" aria-label="Settings for Unnamed search" autofocus>`, sr.ID, sr.ID))
}

func TestSearchEdit(t *testing.T) {
	s, fx := searchServer(t)
	summer := fx.Searches["Summer festivals"]
	id := fmt.Sprint(summer)
	body := page(t, s, http.MethodGet, "/searches/edit?id="+id, nil, http.StatusOK)
	has(t, body, "<title>Search settings · Testapp</title>", `<h2 class="h2" id="mt">Search settings</h2>`,
		`<input type="hidden" name="id" value="`+id+`"><input type="hidden" name="opener" value="settings-`+id+`">`,
		`<input class="in" id="nm" name="name" value="Summer festivals" autofocus>`,
		`<span class="word">festival<button`, `aria-pressed="true">Never<b></b>`,
		`<input type="hidden" name="focus" value="settings-`+id+`">`,
		`<span class="clamp"><mark>Festival</mark> de verano en la plaza</span>`)
	page(t, s, http.MethodGet, "/searches/edit?id=999", nil, http.StatusNotFound)

	// Saving keeps it paused and limits it to the board.
	f := draftForm()
	f.Set("id", id)
	f.Set("name", "Summer festivals")
	f.Set("words", "festival")
	f.Set("sources", web.SourceID(kittest.Board))
	f.Set("notify", "never")
	f.Set("min_amount", "2000")
	f.Del("no_amount")
	if to := redirect(t, s, "/searches/save", f); to != "/searches?focus=settings-"+id {
		t.Errorf("save went to %s", to)
	}
	sr, _ := s.Store.Search(summer)
	if !sr.Paused || len(sr.Sources) != 1 || sr.Sources[0] != kittest.Board || sr.MinAmount != 2000 || sr.NoAmount || sr.Notify != core.NotifyNever {
		t.Errorf("saved %+v", sr)
	}
	body = page(t, s, http.MethodGet, "/searches/edit?id="+id, nil, http.StatusOK)
	has(t, body, `<option value="2000" selected>2k EUR</option>`, `<input type="checkbox" name="no_amount" value="1">`,
		`aria-pressed="true">Gig board<b></b>`, `aria-pressed="false">Example Hall<b></b>`)
}
