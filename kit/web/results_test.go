package web_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/internal/kittest"
	"github.com/0xandi/foghorn/kit/store"
	"github.com/0xandi/foghorn/kit/web"
)

// rNow is a Monday, so the calendar starts on it.
var rNow = time.Date(2026, 12, 21, 16, 37, 0, 0, time.UTC)

// rServer returns a server over the kittest fixture (or an
// empty store when seed is false).
func rServer(t *testing.T, seed bool) (*web.Server, kittest.Fixture) {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	var fx kittest.Fixture
	if seed {
		fx = kittest.Seed(t, st, rNow)
	}
	s := &web.Server{App: core.App{Name: "Testapp", Command: "testapp", Subject: "gig"}, Store: st, Listen: "127.0.0.1:8484",
		Log: slog.New(slog.DiscardHandler), Flavour: kittest.Flavour(), Now: func() time.Time { return rNow }}
	s.Describe = func() ([]core.SourceInfo, error) {
		return []core.SourceInfo{{Key: kittest.Board, Name: "Gig Board"}, {Key: kittest.Hall, Name: "Example Hall", Scope: core.ScopeOrganisation}}, nil
	}
	return s, fx
}

// rGet fetches path and checks the status code.
func rGet(t *testing.T, s *web.Server, path string, code int) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8484"+path, nil)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	body, _ := io.ReadAll(rec.Body)
	if rec.Code != code {
		t.Fatalf("GET %s: status %d, want %d\n%s", path, rec.Code, code, body)
	}
	return string(body)
}

// rPost posts form to path and returns where it redirects.
func rPost(t *testing.T, s *web.Server, path string, form url.Values) string {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8484"+path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("POST %s: status %d, want 303\n%s", path, rec.Code, rec.Body)
	}
	return rec.Header().Get("Location")
}

func rHas(t *testing.T, body string, want ...string) {
	t.Helper()
	for _, w := range want {
		if !strings.Contains(body, w) {
			t.Errorf("page lacks %q", w)
		}
	}
}

func rLacks(t *testing.T, body string, bad ...string) {
	t.Helper()
	for _, b := range bad {
		if strings.Contains(body, b) {
			t.Errorf("page has %q", b)
		}
	}
}

func id(n int64) string { return strconv.FormatInt(n, 10) }

func TestResultsPage(t *testing.T) {
	s, fx := rServer(t, true)
	body := rGet(t, s, "/results", http.StatusOK)
	rHas(t, body,
		`<form id="rf" method="get" action="/results"`, `<button class="vh" tabindex="-1" aria-hidden="true">Show</button><input type="hidden" name="show" value="all">`,
		`placeholder="Find a title or venue"`, `<option value="" selected>All searches</option>`,
		`<option value="`+id(fx.Searches["Jazz nights"])+`">Jazz nights</option>`,
		`<option value="closing" selected>Closing first</option>`, `<option value="amount">Highest fee</option>`,
		`value="all" aria-pressed="true" form="rf">All<b>7</b>`, `>New<b>3</b>`, `>To judge<b>5</b>`, `>Favourites<b>2</b>`,
		`>Gigs<b>6</b>`, `>Residencies<b>1</b>`, `role="status" style="margin-left: auto">2 of 7 judged</p>`,
		`<th scope="col" style="width: 36%">Title and venue</th>`, `<th scope="col" style="width: 14%" class="r">Fee</th>`,
		`<th scope="col" class="r" style="width: 12%">Relevant?</th>`,
		`<td class="c2" data-l="Start">`, `<td data-l="Length">`, `<td class="r c2" data-l="Fee">`, `<td class="r" data-l="Apply by">`,
		`aria-label="Relevant or not, collected for the later filter"`,
		`<mark>Jazz</mark> quartet wanted`, `<span class="tag">Residency</span>Example Hall, <span class="muted">Austria</span>`,
		`Example Hall, <span class="muted">Germany</span><span style="white-space: nowrap; color: var(--fog)">, 2 sources disagree</span>`,
		`The tick and cross are collected for the later filter.`)
	rLacks(t, body, "brunch", "Orchesterreise", "model", "train")
	q := id(fx.Items["quartet"])
	rHas(t, body, `id="star-`+q+`" aria-pressed="true"`, `id="rel-`+q+`" name="verdict" value="" aria-label="Relevant" title="Relevant" aria-pressed="true"`,
		`id="irr-`+q+`" name="verdict" value="irrelevant"`)
	// Closing first: the quartet (2 days) comes before the Greek concert (9 days); the open residency comes last.
	if a, b, c := strings.Index(body, "quartet wanted"), strings.Index(body, "Συναυλία"), strings.Index(body, "Open call for folk"); !(a < b && b < c) {
		t.Errorf("rows not in deadline order: %d %d %d", a, b, c)
	}
	body = rGet(t, s, "/results?order=amount", http.StatusOK)
	if a, b := strings.Index(body, "Jazzabende"), strings.Index(body, "Sesiones"); a > b {
		t.Error("highest amount does not come first")
	}

	// Filters and counts follow each other.
	body = rGet(t, s, "/results?show=all&show=judge&type=residency", http.StatusOK)
	rHas(t, body, `value="judge" aria-pressed="true"`, `>All<b>1</b>`, `>Gigs<b>4</b>`, `value="" aria-pressed="true" form="rf">Residencies<b>1</b>`,
		`<input type="hidden" name="type" value="residency">`)
	rLacks(t, body, "quartet wanted")
	body = rGet(t, s, "/results?q=hall", http.StatusOK)
	rHas(t, body, "Example Hall winter season", "abende im Hafen", "Open call for folk", ">All<b>3</b>", "2 of 7 judged")
	rLacks(t, body, "quartet wanted")
	body = rGet(t, s, "/results?search="+id(fx.Searches["Folk"]), http.StatusOK)
	rHas(t, body, `selected>Folk</option>`, "Open call for folk", "Συναυλία")
	rLacks(t, body, "quartet wanted")

	// Empty views.
	rHas(t, rGet(t, s, "/results?q=zzz", http.StatusOK), `<p style="padding: 28px 0">Nothing fits. Change the filters above.</p>`, ">All<b>0</b>", "2 of 7 judged")
	rHas(t, rGet(t, s, "/results?show=fav&type=gig&search="+id(fx.Searches["Everything from Example Hall"]), http.StatusOK),
		"No favourites here yet. Press the star next to an item to keep it.")
	rHas(t, rGet(t, s, "/results?show=judge&q=quartet", http.StatusOK), "You have judged everything here.")
	empty, _ := rServer(t, false)
	rHas(t, rGet(t, empty, "/results", http.StatusOK), `Nothing here yet. <a href="/searches">Add a search</a> or <a href="/sources">a source</a>.`,
		`<th scope="col" style="width: 36%">Title and venue</th>`, "0 of 0 judged")
}

func TestResultsOpenSplitMerge(t *testing.T) {
	s, fx := rServer(t, true)
	h := id(fx.Items["harbour"])
	body := rGet(t, s, "/results?open="+h, http.StatusOK)
	rHas(t, body, `<input type="hidden" name="open" value="`+h+`">`,
		`id="ttl-`+h+`" name="open" value="" form="rf" lang="de" aria-expanded="true" autofocus>`,
		`<p class="muted">Found by Jazz nights: title says “jazz*”</p>`,
		`<p class="muted">Found by Everything from Example Hall: venue is Example Hall</p>`,
		`<p class="muted">2,421,189 EUR. Apply by: Fri 8 January, 12:00</p>`,
		`<dt style="font-weight: 600">Apply by</dt><dd>Gig Board says 8 January, Example Hall says 10 January. <span class="muted">Showing the earlier date.</span></dd>`,
		`<dt style="font-weight: 600">Length</dt><dd>Gig Board says 36 months, Example Hall says 30 months.`,
		`<a href="https://board.example/harbour-board" rel="noreferrer">Open in Gig Board</a><a href="https://board.example/harbour-hall" rel="noreferrer">Open in Example Hall</a>`,
		`<form method="post" action="/split"`, "Not the same gig? Separate them")
	if n := strings.Count(body, `aria-expanded="true"`); n != 1 {
		t.Errorf("%d items open, want 1", n)
	}
	// An htmx request (a filter changed in place) does not move the focus.
	req := httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8484/results?open="+h, nil)
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), "autofocus") {
		t.Error("autofocus in an htmx response")
	}

	to := rPost(t, s, "/split", url.Values{"id": {h}, "back": {"/results?q=jazz&open=" + h}})
	if to != "/results?focus=ttl-"+h+"&open="+h+"&q=jazz" {
		t.Fatalf("split redirects to %q", to)
	}
	body = rGet(t, s, to, http.StatusOK)
	rHas(t, body, "Same gig after all? Merge them again", `<a href="https://board.example/harbour-board" rel="noreferrer">Open in Gig Board</a>`)
	rLacks(t, body, "sources disagree", "Open in Example Hall", "Separate them")
	if strings.Count(body, "abende im Hafen") != 2 {
		t.Error("split did not give two rows")
	}
	to = rPost(t, s, "/merge", url.Values{"id": {h}, "back": {"/results"}})
	if to != "/results?focus=ttl-"+h+"&open="+h {
		t.Fatalf("merge redirects to %q", to)
	}
	body = rGet(t, s, to, http.StatusOK)
	rHas(t, body, "2 sources disagree", "Separate them")

	// An item of one source cannot be separated.
	q := id(fx.Items["quartet"])
	to = rPost(t, s, "/split", url.Values{"id": {q}, "back": {"/results"}})
	rHas(t, rGet(t, s, to, http.StatusOK), `<p class="alarm" role="alert">This item has only one source.</p>`)
}

func TestVerdictAndFavourite(t *testing.T) {
	s, fx := rServer(t, true)
	g := fx.Items["greek"]
	if to := rPost(t, s, "/verdict", url.Values{"id": {id(g)}, "verdict": {"relevant"}, "back": {"/results?show=judge"}}); to != "/results?focus=rel-"+id(g)+"&show=judge" {
		t.Errorf("verdict redirects to %q", to)
	}
	if it, _ := s.Store.Item(g); it.Verdict != core.VerdictRelevant {
		t.Errorf("verdict %q", it.Verdict)
	}
	body := rGet(t, s, "/results?show=judge", http.StatusOK)
	rLacks(t, body, "Συναυλία")
	rHas(t, rGet(t, s, "/results", http.StatusOK), "3 of 7 judged", `id="rel-`+id(g)+`" name="verdict" value="" aria-label="Relevant" title="Relevant" aria-pressed="true"`)
	rPost(t, s, "/verdict", url.Values{"id": {id(g)}, "verdict": {""}, "back": {"/results"}})
	if it, _ := s.Store.Item(g); it.Verdict != "" {
		t.Errorf("verdict %q after clearing", it.Verdict)
	}
	to := rPost(t, s, "/verdict", url.Values{"id": {id(g)}, "verdict": {"maybe"}, "back": {"/results"}})
	rHas(t, rGet(t, s, to, http.StatusOK), `role="alert">unknown verdict &#34;maybe&#34;</p>`)
	to = rPost(t, s, "/verdict", url.Values{"id": {"999"}, "verdict": {"relevant"}, "back": {"/results"}})
	rHas(t, rGet(t, s, to, http.StatusOK), "item 999 does not exist")

	if to := rPost(t, s, "/favourite", url.Values{"id": {id(g)}, "on": {"1"}, "back": {"/results"}}); to != "/results?focus=star-"+id(g) {
		t.Errorf("favourite redirects to %q", to)
	}
	if it, _ := s.Store.Item(g); !it.Favourite {
		t.Error("not a favourite")
	}
	rHas(t, rGet(t, s, "/results", http.StatusOK), `id="star-`+id(g)+`" aria-pressed="true"`, ">Favourites<b>3</b>")
}

// Without JavaScript every change loads the page again: the focus goes back to
// the pressed button, or to the title of the item just closed.
func TestFocusAfterReload(t *testing.T) {
	s, fx := rServer(t, true)
	g := id(fx.Items["greek"])
	focused := func(path, button string) {
		t.Helper()
		body := rGet(t, s, path, http.StatusOK)
		i := strings.Index(body, " autofocus")
		if i < 0 || strings.Count(body, " autofocus") != 1 || !strings.Contains(body[strings.LastIndex(body[:i], "<"):i], `id="`+button+`"`) {
			t.Errorf("%s: the focus is not on %s", path, button)
		}
	}
	for _, c := range []struct{ verdict, button string }{{"irrelevant", "irr-"}, {"", "irr-"}, {"relevant", "rel-"}, {"", "rel-"}} {
		focused(rPost(t, s, "/verdict", url.Values{"id": {g}, "verdict": {c.verdict}, "back": {"/results?open=" + g}}), c.button+g)
	}
	focused(rPost(t, s, "/favourite", url.Values{"id": {g}, "on": {"1"}, "back": {"/results"}}), "star-"+g)
	focused("/results?open="+g, "ttl-"+g)
	focused("/results?show=all&open="+g+"&open=", "ttl-"+g)
	rHas(t, rGet(t, s, "/favourites?open="+g, http.StatusOK), `hidden><input type="hidden" name="open" value="`+g+`"></form>`)
	focused("/favourites?open="+g+"&open=", "ttl-"+g)

	// With JavaScript the page is swapped in place.
	form := url.Values{"id": {g}, "verdict": {"relevant"}, "back": {"/results"}}
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8484/verdict", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	s.Handler().ServeHTTP(rec, req)
	if to := rec.Header().Get("Location"); to != "/results" {
		t.Errorf("htmx request redirects to %q", to)
	}
}

func TestFavouritesPage(t *testing.T) {
	s, fx := rServer(t, true)
	body := rGet(t, s, "/favourites", http.StatusOK)
	rHas(t, body, `<form id="ff" method="get" action="/favourites" hidden></form>`,
		`<section class="sheet" aria-label="Saved items" style="padding: 4px 20px">`,
		`<th scope="col" style="width: 48%">Title and venue</th>`, "Open call for folk",
		"quartet wanted", `form="ff"`, `<h2 class="h2">Closed</h2>`, `<section class="sheet" aria-label="Closed favourites"`,
		`<span class="big" style="color: var(--mist)">Closed<small></small></span><span class="muted">16 Dec</span>`, "Last-minute <mark>jazz</mark> brunch")
	rLacks(t, body, "Relevant?", "/verdict", "abende im Hafen")
	if a, b := strings.Index(body, "quartet wanted"), strings.Index(body, "Open call for folk"); a > b {
		t.Error("next deadline does not come first")
	}
	r := id(fx.Items["residency"])
	rLacks(t, rGet(t, s, "/favourites?open="+r, http.StatusOK), "Separate them", "/split")

	to := rPost(t, s, "/favourite", url.Values{"id": {r}, "on": {"0"}, "back": {"/favourites"}})
	if to != "/favourites?undo="+r {
		t.Fatalf("removing redirects to %q", to)
	}
	body = rGet(t, s, to, http.StatusOK)
	rLacks(t, body, "Open call for folk")
	rHas(t, body, `<div role="status" style="display: flex; flex-wrap: wrap; align-items: center; gap: 12px"><p>Removed from favourites.</p><form method="post" action="/favourite" style="display:contents"><input type="hidden" name="id" value="`+r+`"><input type="hidden" name="on" value="1"><input type="hidden" name="back" value="/favourites?focus=star-`+r+`"><button class="btn" autofocus>Undo</button></form></div>`)
	if to := rPost(t, s, "/favourite", url.Values{"id": {r}, "on": {"1"}, "back": {"/favourites?focus=star-" + r}}); to != "/favourites?focus=star-"+r {
		t.Errorf("undo redirects to %q", to)
	}
	// After Undo the focus goes to the star of the item back on the list.
	rHas(t, rGet(t, s, "/favourites?focus=star-"+r, http.StatusOK), `id="star-`+r+`" aria-pressed="true" aria-label="Favourite" autofocus>`)
	body = rGet(t, s, "/favourites?undo="+r, http.StatusOK)
	rHas(t, body, "Open call for folk")
	rLacks(t, body, "Removed from favourites.")

	empty, _ := rServer(t, false)
	body = rGet(t, empty, "/favourites", http.StatusOK)
	rHas(t, body, `<p style="padding: 28px 0">No favourites yet. Press the star next to an item in <a href="/results">Results</a> to keep it here.</p>`)
	rLacks(t, body, "Closed")
}

// A favourite that only a "never" search matches has level drop and still
// shows on Results and Favourites.
func TestDropLevelShows(t *testing.T) {
	s, fx := rServer(t, true)
	it, err := s.Store.Item(fx.Items["festival"])
	if err != nil {
		t.Fatal(err)
	}
	it.Level = core.LevelDrop
	if err := s.Store.UpdateItem(it); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.SetFavourite(it.ID, true, rNow); err != nil {
		t.Fatal(err)
	}
	rHas(t, rGet(t, s, "/results", http.StatusOK), "de verano en la plaza")
	rHas(t, rGet(t, s, "/favourites", http.StatusOK), "de verano en la plaza")
}
