package engine_test

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/internal/kittest"
	"github.com/0xandi/foghorn/kit/store"
)

var now = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

func open(t testing.TB) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "kit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

// post is an entry a fake poller gives, with the poller's rating.
type post struct {
	key   string
	en    core.Entry
	level core.Level
}

// fake polls its posts, each source key once, through Run.State and
// Run.Save, like the real pollers.
type fake struct {
	posts  []post
	scopes map[string]core.Scope
	read   []string // the keys State let through
}

func (f *fake) Keys() (sources, others []string) {
	for _, p := range f.posts {
		sources = append(sources, p.key)
	}
	return sources, nil
}

func (f *fake) Describe() []core.SourceInfo {
	var out []core.SourceInfo
	for _, key := range f.keys() {
		out = append(out, core.SourceInfo{Key: key, Name: key, Scope: f.scopes[key]})
	}
	return out
}

func (f *fake) keys() []string {
	keys, _ := f.Keys()
	slices.Sort(keys)
	return slices.Compact(keys)
}

func (f *fake) Poll(ctx context.Context, r *engine.Run) error {
	for _, key := range f.keys() {
		st, ok, err := r.State(key)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		f.read = append(f.read, key)
		for _, p := range f.posts {
			if p.key != key {
				continue
			}
			if err := r.Save(r.Store, key, core.Subject{ID: "gigs", Name: "Gigs"}, p.en, p.level, "rated"); err != nil {
				return err
			}
		}
		r.Succeed(&st)
		st.Key = key
		if err := r.Store.SaveSourceState(st); err != nil {
			return err
		}
	}
	return nil
}

type quiet struct{ alerts []core.Item }

func (q *quiet) Alert(_ context.Context, it core.Item) error {
	q.alerts = append(q.alerts, it)
	return nil
}
func (q *quiet) Digest(context.Context, core.Digest) error { return nil }

func poll(t testing.TB, st *store.Store, f *core.Flavour, at time.Time, p *fake) *quiet {
	t.Helper()
	q := &quiet{}
	e := &engine.Engine{Store: st, Notify: q, Flavour: f, Now: func() time.Time { return at },
		Load: func() (engine.Plan, error) { return engine.Plan{Pollers: []engine.Poller{p}}, nil }}
	if err := e.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	return q
}

func entry(guid, title string, keys ...string) core.Entry {
	return core.Entry{GUID: guid, Title: title, URL: "https://board.example/" + guid, Keys: keys}
}

func TestSaveFlavour(t *testing.T) {
	st := open(t)
	f := kittest.Flavour()
	jazz := core.Search{Name: "Jazz nights", Words: []string{"jazz*"}, NoAmount: true, Notify: core.NotifyNow}
	folk := core.Search{Name: "Folk", Words: []string{"folk"}, NoAmount: true, Notify: core.NotifySummary}
	quietSearch := core.Search{Name: "Brass", Words: []string{"brass"}, NoAmount: true, Notify: core.NotifyNever}
	for _, s := range []*core.Search{&jazz, &folk, &quietSearch} {
		if err := st.SaveSearch(s, now); err != nil {
			t.Fatal(err)
		}
	}
	hall := core.Org{Role: "venue", Name: "Example Hall", Country: "DEU"}
	a := entry("a", "Jazz night at the harbour", "GIG-1")
	a.Orgs = []core.Org{hall}
	a.Lang = "en"
	core.SetFact(&a, "deadline", core.Date{At: now.AddDate(0, 0, 10)})
	b := entry("b", "Folk evening")
	c := entry("c", "Brass band")
	d := entry("d", "Strings only")
	p := &fake{posts: []post{
		{kittest.Board, a, core.LevelAlert},
		{kittest.Board, b, core.LevelAlert},
		{kittest.Board, c, core.LevelAlert},
		{kittest.Board, d, core.LevelAlert},
	}, scopes: map[string]core.Scope{kittest.Hall: core.ScopeOrganisation}}
	q := poll(t, st, f, now, p)
	items, err := st.Items(store.ItemFilter{MinLevel: core.LevelDrop, WithMatches: true})
	if err != nil {
		t.Fatal(err)
	}
	byGUID := map[string]core.Item{}
	for _, it := range items {
		byGUID[it.GUID] = it
	}
	want := map[string]struct {
		level  core.Level
		reason string
	}{
		"a": {core.LevelAlert, "Jazz nights: title says “jazz*”"},
		"b": {core.LevelDigest, "Folk: title says “folk”"},
		"c": {core.LevelDrop, ""}, // only a search that never tells
		"d": {core.LevelDrop, ""}, // no search
	}
	for guid, w := range want {
		it := byGUID[guid]
		if it.Level != w.level || it.Reason != w.reason {
			t.Errorf("%s: %s %q, want %s %q", guid, it.Level, it.Reason, w.level, w.reason)
		}
	}
	if len(byGUID["c"].Matches) != 1 || len(byGUID["d"].Matches) != 0 {
		t.Errorf("matches of c %v, d %v", byGUID["c"].Matches, byGUID["d"].Matches)
	}
	if len(q.alerts) != 1 || q.alerts[0].GUID != "a" {
		t.Errorf("alerts = %v", q.alerts)
	}
	ents, err := st.ItemEntities(byGUID["a"].ID)
	if err != nil || len(ents) != 1 || ents[0].Name != "Example Hall" {
		t.Errorf("entities = %v, %v", ents, err)
	}
	if byGUID["a"].Lang != "en" {
		t.Errorf("lang = %q", byGUID["a"].Lang)
	}

	// The hall reports the same gig under the shared key a day later: one item
	// with two records, the hall's scope, no second alert.
	a2 := entry("hall-a", "Jazz night at the harbour (updated)", "gig-1")
	a2.Orgs = []core.Org{hall}
	a2.Lang = "de"
	core.SetFact(&a2, "deadline", core.Date{At: now.AddDate(0, 0, 12)})
	p.posts = append(p.posts, post{kittest.Hall, a2, core.LevelDigest})
	q = poll(t, st, f, now.Add(24*time.Hour), p)
	recs, err := st.Records(byGUID["a"].ID)
	if err != nil || len(recs) != 2 {
		t.Fatalf("records = %v, %v", recs, err)
	}
	if recs[1].Scope != core.ScopeOrganisation || recs[0].Scope != core.ScopePlatform {
		t.Errorf("scopes %s %s", recs[0].Scope, recs[1].Scope)
	}
	it, err := st.Item(byGUID["a"].ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(it.Also) != 1 || it.Lang != "de" || len(q.alerts) != 0 {
		t.Errorf("also %v, lang %q (want the organisation's), alerts %v", it.Also, it.Lang, q.alerts)
	}
	if dl, _ := core.FactOf[core.Date](*it, "deadline"); !dl.At.Equal(now.AddDate(0, 0, 10)) {
		t.Errorf("deadline = %v, want the earlier", dl)
	}
	if n, _ := st.Count(store.ItemFilter{MinLevel: core.LevelDrop}); n != 4 {
		t.Errorf("items = %d, want 4", n)
	}
}

func TestRunState(t *testing.T) {
	path := filepath.Join(t.TempDir(), "kit.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	f := kittest.Flavour()
	p := &fake{posts: []post{{kittest.Board, entry("a", "x"), core.LevelDrop}, {kittest.Hall, entry("b", "y"), core.LevelDrop}}}
	poll(t, st, f, now, p)
	if len(p.read) != 2 {
		t.Fatalf("first poll read %v", p.read)
	}
	if err := st.SetSourcePaused(kittest.Board, true); err != nil {
		t.Fatal(err)
	}
	if err := st.SetSourceSettings(kittest.Hall, 3*time.Hour, ""); err != nil {
		t.Fatal(err)
	}
	p.read = nil
	poll(t, st, f, now.Add(time.Hour), p)
	if len(p.read) != 0 {
		t.Errorf("read %v: want the paused one and the one read an hour ago (every 3h) skipped", p.read)
	}
	// "Read now" from another handle, as the web page does: read once, even
	// when paused, and the flag is gone afterwards.
	web, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer web.Close()
	e := &engine.Engine{Store: web, Now: func() time.Time { return now.Add(time.Hour) }}
	if err := e.ReadNow(kittest.Board); err != nil {
		t.Fatal(err)
	}
	poll(t, st, f, now.Add(2*time.Hour), p)
	if !slices.Equal(p.read, []string{kittest.Board}) {
		t.Errorf("read %v, want the board once", p.read)
	}
	p.read = nil
	poll(t, st, f, now.Add(2*time.Hour+time.Minute), p)
	if len(p.read) != 0 {
		t.Errorf("read %v after the flag was cleared", p.read)
	}
	p.read = nil
	poll(t, st, f, now.Add(4*time.Hour), p)
	if !slices.Equal(p.read, []string{kittest.Hall}) {
		t.Errorf("read %v, want the hall after its 3 hours", p.read)
	}
}

func TestSplitUnsplit(t *testing.T) {
	st := open(t)
	f := kittest.Flavour()
	fx := kittest.Seed(t, st, now)
	id := fx.Items["harbour"]
	it, err := st.Item(id)
	if err != nil {
		t.Fatal(err)
	}
	diffs, err := engine.Diffs(st, f, *it, nil)
	if err != nil || len(diffs) != 2 {
		t.Fatalf("diffs before = %+v, %v", diffs, err)
	}
	if err := st.SetVerdictAt(id, core.VerdictRelevant, now); err != nil {
		t.Fatal(err)
	}
	if err := st.SetFavourite(id, true, now); err != nil {
		t.Fatal(err)
	}
	ids, err := engine.Split(st, f, id, now)
	if err != nil || len(ids) != 2 || ids[0] != id {
		t.Fatalf("Split = %v, %v", ids, err)
	}
	if _, err := engine.Split(st, f, id, now); err == nil || err.Error() != "This item has only one source." {
		t.Errorf("second split: %v", err)
	}
	for _, id := range ids {
		it, err := st.Item(id)
		if err != nil {
			t.Fatal(err)
		}
		if d, _ := engine.Diffs(st, f, *it, nil); len(d) != 0 {
			t.Errorf("item %d still has diffs %+v", id, d)
		}
		if !it.Favourite || it.Verdict != core.VerdictRelevant || it.Level != core.LevelDigest {
			t.Errorf("item %d: favourite %v, verdict %q, level %s; want them copied", id, it.Favourite, it.Verdict, it.Level)
		}
	}
	other, _ := st.Item(ids[1])
	if other.SourceKey != kittest.Hall || other.GUID != "harbour-hall" {
		t.Errorf("new item %s %s", other.SourceKey, other.GUID)
	}
	if m, _ := core.FactOf[core.Months](*other, "length"); m.N != 30 {
		t.Errorf("new item length %v", m)
	}

	// The board gives its record again (known: stays), and the hall gives a
	// new record with the shared key: it joins the hall's item.
	board, _ := st.Records(ids[0])
	again := board[0].Entry
	again.Title += " (edited)"
	fresh := entry("harbour-hall-2", "Jazzabende im Hafen, zweiter Termin", "GIG-SHARED")
	p := &fake{posts: []post{{kittest.Board, again, core.LevelDigest}, {kittest.Hall, fresh, core.LevelDigest}}}
	poll(t, st, f, now.Add(time.Hour), p)
	if recs, _ := st.Records(ids[0]); len(recs) != 1 || recs[0].Title != again.Title {
		t.Errorf("board item records %+v", recs)
	}
	if recs, _ := st.Records(ids[1]); len(recs) != 2 {
		t.Errorf("hall item has %d records, want 2", len(recs))
	}

	target, err := engine.Unsplit(st, f, ids[1], now)
	if err != nil || target != id {
		t.Fatalf("Unsplit = %d, %v", target, err)
	}
	if _, err := st.Item(ids[1]); err == nil {
		t.Error("the other item still exists")
	}
	it, _ = st.Item(id)
	if recs, _ := st.Records(id); len(recs) != 3 {
		t.Errorf("records after unsplit %d", len(recs))
	}
	if d, _ := engine.Diffs(st, f, *it, nil); len(d) == 0 {
		t.Error("no diffs after unsplit")
	}
	if !it.Favourite || it.Verdict != core.VerdictRelevant {
		t.Errorf("after unsplit: favourite %v, verdict %q", it.Favourite, it.Verdict)
	}
	if partners, _ := st.SplitPartners(id); len(partners) != 0 {
		t.Errorf("splits left %v", partners)
	}
}

func TestRematchAndPreview(t *testing.T) {
	st := open(t)
	f := kittest.Flavour()
	fx := kittest.Seed(t, st, now)
	counts := map[string]int{"Jazz nights": 4, "Everything from Example Hall": 3, "Folk": 2, "Summer festivals": 1} // paused searches are rebuilt too
	for name, want := range counts {
		n, err := engine.Rematch(st, f, fx.Searches[name], now)
		if err != nil || n != want {
			t.Errorf("Rematch(%s) = %d, %v; want %d", name, n, err, want)
		}
	}
	res, err := engine.Preview(st, f, core.Search{Words: []string{"jazz*"}, NoAmount: true}, now, 2)
	if err != nil {
		t.Fatal(err)
	}
	if res.Open != 9 || res.Count != 3 || len(res.Hits) != 2 || res.Hits[0].Item.ID != fx.Items["quartet"] {
		t.Errorf("Preview = open %d count %d hits %+v", res.Open, res.Count, res.Hits)
	}
	if err := st.DeleteSearch(fx.Searches["Folk"], now); err != nil {
		t.Fatal(err)
	}
	if n, err := engine.Rematch(st, f, fx.Searches["Folk"], now); err != nil || n != 0 {
		t.Errorf("Rematch of a deleted search = %d, %v", n, err)
	}
}

// BenchmarkRematch measures Rematch and Preview over 20,000 items (8.3).
func BenchmarkRematch(b *testing.B) {
	st := open(b)
	f := kittest.Flavour()
	err := st.Tx(func(tx *store.Store) error {
		for i := range 20000 {
			en := entry(fmt.Sprint(i), fmt.Sprintf("Gig number %d with jazz and folk", i))
			en.Text = "A longer description of the evening, the stage, the sound and the audience."
			core.SetFact(&en, "deadline", core.Date{At: now.AddDate(0, 0, i%60-10)})
			core.SetFact(&en, "fee", core.Money{Amount: float64(i), Currency: "EUR"})
			core.SetFact(&en, "genres", []string{"jazz"})
			it := core.Item{SourceKey: kittest.Board, SubjectID: "gigs", Entry: en, Level: core.LevelDrop, SeenAt: now}
			if err := tx.InsertItem(&it); err != nil {
				return err
			}
			rc := core.Record{ItemID: it.ID, SubjectID: "gigs", SourceKey: kittest.Board, Entry: en, Scope: core.ScopePlatform, SeenAt: now, UpdatedAt: now}
			if err := tx.SaveRecord(&rc); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	s := core.Search{Name: "Jazz", Words: []string{"jazz*"}, NoAmount: true, Notify: core.NotifySummary}
	if err := st.SaveSearch(&s, now); err != nil {
		b.Fatal(err)
	}
	b.Run("Rematch", func(b *testing.B) {
		for b.Loop() {
			if _, err := engine.Rematch(st, f, s.ID, now); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("Preview", func(b *testing.B) {
		for b.Loop() {
			if _, err := engine.Preview(st, f, s, now, 20); err != nil {
				b.Fatal(err)
			}
		}
	})
}

// Poll-time matching and Rematch read the same organisation names: those
// of the stored entity, which an id joins even when a record names it
// otherwise.
func TestEntityNamesMatchAlike(t *testing.T) {
	st := open(t)
	f := kittest.Flavour()
	short := core.Search{Name: "KH", Orgs: []string{"KH"}, NoAmount: true, Notify: core.NotifySummary}
	long := core.Search{Name: "Kreditanstalt", Orgs: []string{"kreditanstalt"}, NoAmount: true, Notify: core.NotifySummary}
	for _, s := range []*core.Search{&short, &long} {
		if err := st.SaveSearch(s, now); err != nil {
			t.Fatal(err)
		}
	}
	a := entry("a", "First gig")
	a.Orgs = []core.Org{{Role: "venue", Name: "Kreditanstalt Hall", IDs: []string{"ID:1"}}}
	b := entry("b", "Second gig")
	b.Orgs = []core.Org{{Role: "venue", Name: "KH", IDs: []string{"ID:1"}}}
	poll(t, st, f, now, &fake{posts: []post{{kittest.Board, a, core.LevelDigest}, {kittest.Board, b, core.LevelDigest}}})
	for _, s := range []core.Search{short, long} {
		items, err := st.Items(store.ItemFilter{MinLevel: core.LevelDrop, SearchID: s.ID})
		if err != nil {
			t.Fatal(err)
		}
		n, err := engine.Rematch(st, f, s.ID, now)
		if err != nil {
			t.Fatal(err)
		}
		if n != len(items) {
			t.Errorf("search %s: poll time matched %d items, Rematch %d", s.Name, len(items), n)
		}
	}
	if items, _ := st.Items(store.ItemFilter{MinLevel: core.LevelDrop, SearchID: long.ID}); len(items) != 2 {
		t.Errorf("the entity's own name matched %d items, want 2", len(items))
	}
}

// midPoll saves a search, as the web page would between two transactions
// of a running poll, and then saves an item that the search finds.
type midPoll struct {
	st *store.Store
	f  *core.Flavour
	id int64
}

func (m *midPoll) Keys() ([]string, []string) { return []string{kittest.Board}, nil }
func (m *midPoll) Poll(ctx context.Context, r *engine.Run) error {
	s := core.Search{Name: "Brass", Words: []string{"brass"}, NoAmount: true, Notify: core.NotifySummary}
	if err := m.st.SaveSearch(&s, now); err != nil {
		return err
	}
	if _, err := engine.Rematch(m.st, m.f, s.ID, now); err != nil {
		return err
	}
	m.id = s.ID
	return r.Save(r.Store, kittest.Board, core.Subject{ID: "gigs", Name: "Gigs"}, entry("x", "Brass band night"), core.LevelDigest, "rated")
}

// A search saved while a poll runs matches the items that poll stores
// after it.
func TestSearchSavedDuringPoll(t *testing.T) {
	st := open(t)
	f := kittest.Flavour()
	m := &midPoll{st: st, f: f}
	e := &engine.Engine{Store: st, Notify: &quiet{}, Flavour: f, Now: func() time.Time { return now },
		Load: func() (engine.Plan, error) { return engine.Plan{Pollers: []engine.Poller{m}}, nil }}
	if err := e.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	items, err := st.Items(store.ItemFilter{MinLevel: core.LevelDrop, SearchID: m.id})
	if err != nil || len(items) != 1 || items[0].Level != core.LevelDigest {
		t.Errorf("matched by the new search: %+v, %v; want the item at digest", items, err)
	}
}

// Split and Unsplit keep the time of a verdict: one without a time (from
// before schema 5) is never counted as judged.
func TestSplitKeepsVerdictTime(t *testing.T) {
	st := open(t)
	f := kittest.Flavour()
	fx := kittest.Seed(t, st, now)
	id := fx.Items["harbour"]
	if err := st.SetVerdictAt(id, core.VerdictRelevant, time.Time{}); err != nil {
		t.Fatal(err)
	}
	judged := func() int {
		t.Helper()
		tot, err := st.Totals(now.Add(-30 * 24 * time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		return tot.Judged
	}
	base := judged() // the fixture's other verdicts
	ids, err := engine.Split(st, f, id, now)
	if err != nil || len(ids) != 2 {
		t.Fatalf("Split = %v, %v", ids, err)
	}
	if n := judged(); n != base {
		t.Errorf("after the split %d verdicts count as judged, want %d", n, base)
	}
	other, _ := st.Item(ids[1])
	if other.Verdict != core.VerdictRelevant {
		t.Errorf("new item verdict %q", other.Verdict)
	}
	if err := st.SetVerdictAt(ids[0], "", now); err != nil { // the merged item takes the other's verdict
		t.Fatal(err)
	}
	if _, err := engine.Unsplit(st, f, ids[1], now); err != nil {
		t.Fatal(err)
	}
	it, _ := st.Item(id)
	if it.Verdict != core.VerdictRelevant || judged() != base {
		t.Errorf("after unsplit: verdict %q, judged %d; want relevant, %d", it.Verdict, judged(), base)
	}
}

// Unsplit keeps an alert that is still to be sent, and sends no other.
func TestUnsplitKeepsPendingAlert(t *testing.T) {
	hour := func(n int) time.Time { return now.Add(time.Duration(n) * time.Hour) }
	for name, c := range map[string]struct {
		alertA, sentA, alertB, sentB time.Time
		due                          bool
		alertAt, sentAt              time.Time
	}{
		"never sent":          {alertB: hour(-1), due: true, alertAt: hour(-1)},
		"an update":           {alertA: hour(-9), sentA: hour(-9), alertB: hour(-1), due: true, alertAt: hour(-1), sentAt: hour(-9)},
		"the other sent last": {alertA: hour(-1), sentA: hour(-1), alertB: hour(-2), due: true, alertAt: hour(-2)},
		"given up":            {alertA: hour(-1), sentA: hour(-1), alertB: hour(-30), alertAt: hour(-1), sentAt: hour(-1)},
		"both sent":           {alertA: hour(-9), sentA: hour(-9), alertB: hour(-2), sentB: hour(-2), alertAt: hour(-2), sentAt: hour(-2)},
	} {
		t.Run(name, func(t *testing.T) {
			st, f := open(t), kittest.Flavour()
			ids, err := engine.Split(st, f, kittest.Seed(t, st, now).Items["harbour"], now)
			if err != nil {
				t.Fatal(err)
			}
			for i, at := range [][2]time.Time{{c.alertA, c.sentA}, {c.alertB, c.sentB}} {
				it, err := st.Item(ids[i])
				if err != nil {
					t.Fatal(err)
				}
				it.AlertAt, it.SentAt, it.Reason = at[0], at[1], []string{"a", "b"}[i]
				if !it.AlertAt.IsZero() {
					it.Level = core.LevelAlert
				}
				if err := st.UpdateItem(it); err != nil {
					t.Fatal(err)
				}
			}
			id, err := engine.Unsplit(st, f, ids[0], now)
			if err != nil {
				t.Fatal(err)
			}
			it, _ := st.Item(id)
			if it.Level != core.LevelAlert || !it.AlertAt.Equal(c.alertAt) || !it.SentAt.Equal(c.sentAt) || c.due && it.Reason != "b" {
				t.Errorf("level %s, alert %s, sent %s, reason %q", it.Level, it.AlertAt, it.SentAt, it.Reason)
			}
			if due, err := st.UnsentAlerts(hour(-24)); err != nil || (len(due) == 1) != c.due {
				t.Errorf("%d alerts due, %v; want due %v", len(due), err, c.due)
			}
		})
	}
}
