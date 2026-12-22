package web_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/internal/kittest"
)

func TestDashboard(t *testing.T) {
	s, fx := rServer(t, true)
	if err := s.Store.SaveSourceState(core.SourceState{Key: kittest.Hall, Failures: 2, ErrorKind: "auth", LastSuccess: rNow.Add(-72 * time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err := s.Store.SaveSourceState(core.SourceState{Key: kittest.Board, LastSuccess: rNow.Add(-time.Hour)}); err != nil {
		t.Fatal(err)
	}
	body := rGet(t, s, "/", http.StatusOK)
	rHas(t, body,
		`<div style="display: flex; flex-direction: column; gap: 10px"><h1 class="h1">A favourite closes in 2 days</h1>`,
		`<p class="muted"><span class="alarm">Example Hall cannot sign in.</span> Nothing has been read there since 18 December. <a href="/sources">Fix it in Sources</a></p>`,
		`<form id="cal" method="get" action="/" style="display:contents"><input type="hidden" name="shift" value="0">`,
		`<button class="icon" id="cal-prev" name="shift" value="-4" aria-label="Four weeks earlier">`, `<button class="icon" id="cal-next" name="shift" value="4" aria-label="Four weeks later">`,
		`<p style="font-weight: 600" role="status">21 Dec to 31 Jan</p>`,
		`<div><div class="day" data-today="true">21</div></div><div><div class="day" data-today="false">22</div></div>`,
		`<div><button class="day" id="day-2026-12-23" name="day" value="2026-12-23" data-today="false" data-soon="true" aria-pressed="false" aria-label="23 Dec, 1 closing, with a favourite"><span>23</span><span class="dots"><span class="dot" data-fav="true"></span></span></button></div>`,
		`aria-label="30 Dec, 1 closing"><span>30</span><span class="dots"><span class="dot" data-fav="false"></span></span>`,
		`data-soon="false" aria-pressed="false" aria-label="8 Jan, 1 closing">`,
		`<h2 class="h2">Closing next</h2></div>`,
		`<h3 lang="en" style="font: 700 18px/1.35 var(--text); hyphens: auto"><span class="clamp"><mark>Jazz</mark> quartet wanted for winter nights</span></h3><p style="margin-top: 2px">Blue Note Club</p><p class="muted">Starts Mar 2027, 24 months</p>`,
		`<span class="big" style="color: var(--fog)">2k <small>EUR</small></span><span class="big" style="color: var(--alarm)">2<small> days</small></span>`,
		`<span class="big" style="color: var(--mist)"> <small>No fee stated</small></span><span class="big" style="color: var(--fog)">9<small> days</small></span>`,
		`<h2 class="h2">New since yesterday</h2>`, `<p style="margin-top: 4px">Blue Note Club</p><p class="muted">Mar 2027, 24 months</p>`,
		`<span class="big">2k <small>EUR</small></span><span class="big">2<small> days</small></span>`,
		`<span class="num" style="font-size: 38px">10</span><div style="display: flex; flex-direction: column; gap: 6px"><span>delivered by your sources</span><span aria-hidden="true" style="display: block; height: 6px; width: 100%; background: var(--fog)">`,
		`<span>matched a search</span><span aria-hidden="true" style="display: block; height: 6px; width: 80%;`,
		`<span>sent to you at once</span><span aria-hidden="true" style="display: block; height: 6px; width: 0;`,
		`<span>judged by you, collected for the later filter</span><span aria-hidden="true" style="display: block; height: 6px; width: 20%;`,
		`<a class="btn go" href="/results" style="align-self: flex-start">Judge results</a>`)
	rLacks(t, body, "Show all", "model", "Open call for folk", "brunch")
	if n := strings.Count(body, `<li style="display: flex; gap: 18px; padding: 14px 0">`); n != 4 {
		t.Errorf("closing next lists %d items, want 4", n)
	}

	body = rGet(t, s, "/?day=2026-12-30", http.StatusOK)
	rHas(t, body, `<button class="day" id="day-2026-12-30" name="day" value="" data-today="false" data-soon="false" aria-pressed="true" aria-label="30 Dec, 1 closing">`,
		`<h2 class="h2">Closing on 30 Dec</h2><button class="btn quiet" type="submit" name="day" value="" form="cal">Show all</button>`, "Συναυλία")
	if n := strings.Count(body, `<li style="display: flex; gap: 18px; padding: 14px 0">`); n != 1 {
		t.Errorf("the day lists %d items, want 1", n)
	}
	rHas(t, rGet(t, s, "/?shift=0&shift=4", http.StatusOK), `role="status">18 Jan to 28 Feb</p>`, `name="shift" value="0" aria-label="Four weeks earlier"`)

	// Without a favourite closing soon, the headline counts what closes.
	if err := s.Store.SetFavourite(fx.Items["quartet"], false, rNow); err != nil {
		t.Fatal(err)
	}
	rHas(t, rGet(t, s, "/", http.StatusOK), `<h1 class="h1">1 closing in the next 7 days</h1>`)
}

// A day shows a few dots however much closes on it; its label has the number.
func TestDashboardFullDay(t *testing.T) {
	s, _ := rServer(t, false)
	for i := range 9 {
		it := core.Item{SourceKey: kittest.Board, SubjectID: "gigs", Entry: core.Entry{GUID: string(rune('a' + i)), Title: "Gig"}, Level: core.LevelDigest, SeenAt: rNow}
		core.SetFact(&it.Entry, "deadline", core.Date{At: rNow.AddDate(0, 0, 3)})
		if err := s.Store.InsertItem(&it); err != nil {
			t.Fatal(err)
		}
		if i == 8 {
			if err := s.Store.SetFavourite(it.ID, true, rNow); err != nil {
				t.Fatal(err)
			}
		}
	}
	dot := `<span class="dot" data-fav="false"></span>`
	rHas(t, rGet(t, s, "/", http.StatusOK), `aria-label="24 Dec, 9 closing, with a favourite"><span>24</span><span class="dots"><span class="dot" data-fav="true"></span>`+dot+dot+`</span></button>`)
}

func TestDashboardEmpty(t *testing.T) {
	s, _ := rServer(t, false)
	body := rGet(t, s, "/", http.StatusOK)
	rHas(t, body, `<h1 class="h1">Nothing closes this week</h1>`,
		`<li style="padding: 14px 0"><p class="muted">Nothing with a deadline yet.</p></li>`,
		`<li style="padding: 16px 0"><p>Nothing new since yesterday.</p><p class="muted">No source has been read yet.</p></li>`,
		`<span class="num" style="font-size: 38px">0</span>`, `width: 0;`)
	rLacks(t, body, "cannot", "<button class=\"day\"")

	if err := s.Store.SaveSourceState(core.SourceState{Key: kittest.Board, LastSuccess: rNow.Add(-time.Hour), Failures: 1, LastError: "HTTP 500"}); err != nil {
		t.Fatal(err)
	}
	body = rGet(t, s, "/", http.StatusOK)
	rHas(t, body, `<p class="muted">Last read Today, 15:37.</p>`,
		`<span class="alarm">Gig Board cannot be read.</span> Nothing has been read there since 21 December.`)
	if err := s.Store.SetSourcePaused(kittest.Board, true); err != nil {
		t.Fatal(err)
	}
	rLacks(t, rGet(t, s, "/", http.StatusOK), "cannot be read")
}
