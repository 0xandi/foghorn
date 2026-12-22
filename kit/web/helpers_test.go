package web

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

// This is an internal test, so it cannot use kit/internal/kittest (that
// imports store and engine, as web does not, but the rule of 3.9 keeps
// kittest out of internal tests). helperFlavour has the facts the helpers
// render.
func helperFlavour() *core.Flavour {
	return &core.Flavour{
		Item: "gig", Items: "gigs",
		Facts: []core.Fact{
			{Key: "deadline", Type: core.FactDate, Label: "Apply by"},
			{Key: "fee", Type: core.FactMoney, Label: "Fee"},
			{Key: "start", Type: core.FactMonth, Label: "Start", Phrase: "Starts %s"},
			{Key: "length", Type: core.FactMonths, Label: "Length"},
			{Key: "city", Type: core.FactPlace, Label: "Place"},
			{Key: "genres", Type: core.FactCode, Label: "Genre"},
			{Key: "seats", Type: core.FactBool, Label: "Seats"},
			{Key: "page", Type: core.FactLink, Label: "Call page"},
		},
		Line: []string{"start", "length"}, Deadline: "deadline", Amount: "fee", Currency: "EUR", Place: "city",
		Roles:   []core.Role{{Value: "venue", Filter: true}, {Value: "promoter", Filter: true}},
		Subline: []string{"venue", "promoter"}, OrgNoun: "venue", Location: time.UTC,
	}
}

var helperNow = time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

func helperServer(t *testing.T) *Server {
	s := newServer(t)
	s.Flavour = helperFlavour()
	s.Now = func() time.Time { return helperNow }
	return s
}

func item(facts map[string]any) core.Item {
	var it core.Item
	for k, v := range facts {
		core.SetFact(&it.Entry, k, v)
	}
	return it
}

func day(d, hour int) core.Date {
	return core.Date{At: time.Date(2026, 12, 21+d, hour, 0, 0, 0, time.UTC), Time: hour != 0}
}

func TestFactCell(t *testing.T) {
	s := helperServer(t)
	eur := func(n float64, max bool) core.Money { return core.Money{Amount: n, Currency: "EUR", Max: max} }
	tests := []struct {
		key  string
		it   core.Item
		want template.HTML
	}{
		{"fee", item(map[string]any{"fee": eur(1392258, false)}), `<span class="big" style="color: var(--fog)">1.4M <small>EUR</small></span><span class="muted"></span>`},
		{"fee", item(map[string]any{"fee": eur(80000, true)}), `<span class="big" style="color: var(--fog)">80k <small>EUR</small></span><span class="muted">up to</span>`},
		{"fee", item(nil), `<span class="big" style="color: var(--mist)">– <small></small></span><span class="muted">not stated</span>`},
		{"deadline", item(map[string]any{"deadline": day(2, 12)}), `<span class="big" style="color: var(--alarm)">2<small> days</small></span><span class="muted" style="color: var(--alarm)">23 Dec</span>`},
		{"deadline", item(map[string]any{"deadline": day(28, 12)}), `<span class="big" style="color: var(--fog)">28<small> days</small></span><span class="muted">18 Jan</span>`},
		{"deadline", item(map[string]any{"deadline": day(1, 0)}), `<span class="big" style="color: var(--alarm)">1<small> day</small></span><span class="muted" style="color: var(--alarm)">22 Dec</span>`},
		{"deadline", item(map[string]any{"deadline": core.Date{Open: true}}), `<span class="big" style="color: var(--fog)">Open<small></small></span><span class="muted">no deadline</span>`},
		{"start", item(map[string]any{"start": "2027-03"}), `<span style="color: var(--fog)">Mar 2027</span>`},
		{"start", item(map[string]any{"start": "any"}), `<span style="color: var(--fog)">Any time</span>`},
		{"start", item(nil), `<span style="color: var(--mist)">Not stated</span>`},
		{"length", item(map[string]any{"length": core.Months{N: 36, Max: true}}), `<span style="color: var(--fog)">Up to 36 months</span>`},
		{"length", item(map[string]any{"length": core.Months{N: 24}}), `<span style="color: var(--fog)">24 months</span>`},
		{"page", item(map[string]any{"page": "javascript:alert(1)"}), ``},
		{"page", item(map[string]any{"page": "https://hall.example/call?a=1&b=2"}), `<a href="https://hall.example/call?a=1&amp;b=2" rel="noreferrer">Call page</a>`},
		{"city", item(map[string]any{"city": []string{"COD", "DEU"}}), `DR Congo, Germany`},
	}
	for _, tt := range tests {
		if got := s.factCell(tt.key, tt.it); got != tt.want {
			t.Errorf("factCell(%s, %s):\n got %s\nwant %s", tt.key, tt.it.Extra, got, tt.want)
		}
	}
}

func TestFactFull(t *testing.T) {
	s := helperServer(t)
	tests := []struct {
		key  string
		it   core.Item
		want template.HTML
	}{
		{"fee", item(map[string]any{"fee": core.Money{Amount: 2421189, Currency: "EUR"}}), `2,421,189 EUR`},
		{"fee", item(nil), `Fee not stated`},
		{"deadline", item(map[string]any{"deadline": core.Date{At: time.Date(2027, 1, 18, 12, 0, 0, 0, time.UTC), Time: true}}), `Apply by: Mon 18 January, 12:00`},
		{"start", item(map[string]any{"start": "2027-03"}), `Mar 2027`},
		{"genres", item(map[string]any{"genres": []string{"jazz", "folk"}}), `Genre: jazz, folk`},
		{"seats", item(map[string]any{"seats": true}), `Seats: yes`},
		{"city", item(map[string]any{"city": []string{"DEU"}}), `Germany`},
	}
	for _, tt := range tests {
		if got := s.factFull(tt.key, tt.it); got != tt.want {
			t.Errorf("factFull(%s, %s) = %s, want %s", tt.key, tt.it.Extra, got, tt.want)
		}
	}
}

func TestBigSpans(t *testing.T) {
	s := helperServer(t)
	fee := item(map[string]any{"fee": core.Money{Amount: 2421189, Currency: "EUR"}, "deadline": day(2, 12)})
	tests := []struct{ got, want template.HTML }{
		{s.bigAmount(fee, true), `<span class="big" style="color: var(--fog)">2.4M <small>EUR</small></span>`},
		{s.bigAmount(fee, false), `<span class="big">2.4M <small>EUR</small></span>`},
		{s.bigAmount(item(nil), true), `<span class="big" style="color: var(--mist)"> <small>No fee stated</small></span>`},
		{s.bigDays(fee, true), `<span class="big" style="color: var(--alarm)">2<small> days</small></span>`},
		{s.bigDays(fee, false), `<span class="big">2<small> days</small></span>`},
		{s.bigDays(item(map[string]any{"deadline": day(0, 18)}), true), `<span class="big" style="color: var(--alarm)">Today<small></small></span>`},
		{s.bigDays(item(map[string]any{"deadline": day(30, 0)}), true), `<span class="big" style="color: var(--fog)">30<small> days</small></span>`},
	}
	for i, tt := range tests {
		if tt.got != tt.want {
			t.Errorf("%d: got %s, want %s", i, tt.got, tt.want)
		}
	}
}

func TestTitleAndLines(t *testing.T) {
	s := helperServer(t)
	for _, tt := range []struct {
		title string
		h     core.Hit
		want  template.HTML
	}{
		{"API 02. Control de visitantes", core.Hit{Where: core.HitTitle, Word: "API"}, `<mark>API</mark> 02. Control de visitantes`},
		{"Two APIs & more", core.Hit{Where: core.HitTitle, Word: "api*"}, `Two <mark>API</mark>s &amp; more`},
		{"Αγορά <b>", core.Hit{Where: core.HitText, Word: "αγορά"}, `Αγορά &lt;b&gt;`},
	} {
		if got := titleMark(tt.title, tt.h); got != tt.want {
			t.Errorf("titleMark(%q) = %s, want %s", tt.title, got, tt.want)
		}
	}
	it := item(map[string]any{"start": "2027-03", "length": core.Months{N: 30}, "city": []string{"COD"}})
	if got := s.lineText(it, false); got != "Mar 2027, 30 months" {
		t.Errorf("lineText = %q", got)
	}
	if got := s.lineText(it, true); got != "Starts Mar 2027, 30 months" {
		t.Errorf("lineText with phrases = %q", got)
	}
	if got := s.placeText(it); got != `, <span class="muted">DR Congo</span>` {
		t.Errorf("placeText = %s", got)
	}
	it.Orgs = []core.Org{{Role: "promoter", Name: "Example Tours"}}
	if got := s.subline(it); got != "Example Tours" {
		t.Errorf("subline = %q", got)
	}
	if got := s.sentence(core.Hit{Where: core.HitTitle, Word: "jazz*"}); got != "Title says “jazz*”" {
		t.Errorf("sentence = %q", got)
	}
	got := diffText(core.Diff{Says: []core.Said{{Source: "Board", Value: "18 January"}, {Source: "Hall", Value: "20 January"}}, Note: core.NoteEarlier})
	if got != `Board says 18 January, Hall says 20 January. <span class="muted">Showing the earlier date.</span>` {
		t.Errorf("diffText = %s", got)
	}
}

func TestPhrase(t *testing.T) {
	s := helperServer(t)
	sr := core.Search{Name: "Jazz", Words: []string{"jazz*"}, NoAmount: true, Notify: core.NotifyNow}
	if err := s.Store.SaveSearch(&sr, helperNow); err != nil {
		t.Fatal(err)
	}
	id := addItem(t, s, core.Item{Entry: core.Entry{GUID: "a", Title: "Jazz night"}, Level: core.LevelDigest, SeenAt: helperNow})
	if err := s.Store.SetItemMatches(id, []int64{sr.ID}, map[int64]core.Hit{sr.ID: {Where: core.HitTitle, Word: "jazz*"}}, helperNow); err != nil {
		t.Fatal(err)
	}
	it, err := s.Store.Item(id)
	if err != nil {
		t.Fatal(err)
	}
	if got := s.phrase(sr.ID, *it); got != "title says “jazz*”" {
		t.Errorf("phrase = %q", got)
	}
	if got := s.phrase(sr.ID+1, *it); got != "" {
		t.Errorf("phrase of another search = %q", got)
	}
}

func TestFuncsUnique(t *testing.T) {
	s := helperServer(t)
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("allFuncs panicked: %v", r)
		}
	}()
	funcs := s.allFuncs()
	for name := range s.baseFuncs() {
		if _, ok := funcs[name]; !ok {
			t.Errorf("%s missing", name)
		}
	}
	// Every page's funcs carry its prefix, so they cannot clash.
	for prefix, m := range map[string]template.FuncMap{"r": s.rFuncs(), "dash": s.dashFuncs(), "q": s.qFuncs(), "s": s.sFuncs()} {
		for name := range m {
			rest, ok := strings.CutPrefix(name, prefix)
			if !ok || rest == "" || rest[0] < 'A' || rest[0] > 'Z' {
				t.Errorf("func %q of page %q lacks the prefix and a capital", name, prefix)
			}
		}
	}
}

func TestTemplateNames(t *testing.T) {
	s := helperServer(t)
	tm, err := s.tmpl()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"top", "bottom", "status", "undo", "results", "favourites", "dashboard", "searches", "sources",
		"svg-star", "svg-tick", "svg-cross", "svg-left", "svg-right", "svg-dots", "svg-chip-x"} {
		if tm.Lookup(name) == nil {
			t.Errorf("template %q missing", name)
		}
	}
	var b strings.Builder
	if err := tm.ExecuteTemplate(&b, "undo", Undo{Text: "Removed from favourites.", Action: "/favourite", Fields: []Field{{"id", "7"}}}); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(b.String(), `<div role="status" style="display: flex; flex-wrap: wrap; align-items: center; gap: 12px"><p>Removed from favourites.</p>`) ||
		!strings.Contains(b.String(), `<button class="btn" autofocus>Undo</button>`) {
		t.Errorf("undo = %s", b.String())
	}
}

func TestFlavourRoutes(t *testing.T) {
	s := helperServer(t)
	h := s.Handler()
	for _, path := range []string{"/", "/results", "/favourites", "/searches", "/searches/new", "/sources"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8484"+path, nil))
		if rec.Code == http.StatusNotFound {
			t.Errorf("GET %s: not found", path)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "http://127.0.0.1:8484/static/none.css", nil))
	if rec.Code != http.StatusNotFound {
		t.Errorf("GET /static/none.css: %d", rec.Code)
	}
	if SourceID("rss:a:https://x.example/feed?token=s") != SourceID("rss:a:https://x.example/feed?token=s") || len(SourceID("x")) != 12 {
		t.Error("SourceID")
	}
	r := httptest.NewRequest(http.MethodGet, "/results?sort=new&sort=closing", nil)
	if Last(r, "sort") != "closing" || Last(r, "none") != "" {
		t.Error("Last")
	}
	r.Form = url.Values{"sort": {"a", "b"}}
	if Last(r, "sort") != "b" {
		t.Error("Last of a form")
	}
	if !slices.Contains([]string{"Testapp"}, s.brand()) {
		t.Errorf("brand = %q", s.brand())
	}
}
