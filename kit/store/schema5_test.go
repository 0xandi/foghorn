package store

import (
	"database/sql"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

// schema4 is the schema of v0.2.0 (user_version 4), with three items (one
// judged relevant, one irrelevant, one not judged) and one source state.
const schema4 = `
CREATE TABLE sources (key TEXT PRIMARY KEY, baseline_at TEXT NOT NULL DEFAULT '', cursor TEXT NOT NULL DEFAULT '',
	etag TEXT NOT NULL DEFAULT '', last_modified TEXT NOT NULL DEFAULT '', last_success TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '', failing_since TEXT NOT NULL DEFAULT '', failures INTEGER NOT NULL DEFAULT 0,
	skip_until TEXT NOT NULL DEFAULT '', newest TEXT NOT NULL DEFAULT '');
CREATE TABLE seen (source TEXT NOT NULL, guid TEXT NOT NULL, url TEXT NOT NULL DEFAULT '',
	title TEXT NOT NULL DEFAULT '', PRIMARY KEY (source, guid));
CREATE TABLE items (id INTEGER PRIMARY KEY, source_key TEXT NOT NULL, tech_id TEXT NOT NULL,
	tech_name TEXT NOT NULL DEFAULT '', guid TEXT NOT NULL, title TEXT NOT NULL DEFAULT '', url TEXT NOT NULL DEFAULT '',
	text TEXT NOT NULL DEFAULT '', published TEXT NOT NULL DEFAULT '', keys TEXT NOT NULL DEFAULT '[]',
	extra TEXT NOT NULL DEFAULT '{}', level TEXT NOT NULL DEFAULT '', seen_at TEXT NOT NULL,
	alert_at TEXT NOT NULL DEFAULT '', sent_at TEXT NOT NULL DEFAULT '', verdict TEXT NOT NULL DEFAULT '',
	reason TEXT NOT NULL DEFAULT '', also TEXT NOT NULL DEFAULT '[]', UNIQUE (source_key, guid, tech_id));
CREATE INDEX items_seen_at ON items (seen_at);
CREATE INDEX items_alert_at ON items (alert_at);
CREATE TABLE item_keys (key TEXT NOT NULL, item_id INTEGER NOT NULL REFERENCES items (id) ON DELETE CASCADE,
	PRIMARY KEY (key, item_id));
CREATE INDEX item_keys_item ON item_keys (item_id);
CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL);
INSERT INTO sources (key, last_success, failures) VALUES ('rss:acme:x', '2026-11-01T08:00:00.000000000Z', 1);
INSERT INTO items (source_key, tech_id, guid, title, keys, extra, level, seen_at, verdict, reason) VALUES
	('rss:acme:x', 'acme', 'p1', 'Data breach', '["CVE-2026-1"]', '{"severity":"HIGH"}', 'alert', '2026-11-01T08:00:00.000000000Z', 'relevant', 'why'),
	('rss:acme:x', 'acme', 'p2', 'Maintenance', '[]', '{}', 'drop', '2026-11-02T08:00:00.000000000Z', 'irrelevant', ''),
	('rss:acme:x', 'acme', 'p3', 'Release', '[]', '{"kev":true}', 'digest', '2026-11-03T08:00:00.000000000Z', '', '');
INSERT INTO item_keys (key, item_id) VALUES ('CVE-2026-1', 1);
PRAGMA user_version = 4;
`

// columnNames lists a table's columns by name.
func columnNames(t *testing.T, s *Store, table string) string {
	t.Helper()
	var names string
	if err := s.pool.QueryRow("SELECT group_concat(name, ' ') FROM (SELECT name FROM pragma_table_info(?) ORDER BY name)", table).Scan(&names); err != nil {
		t.Fatal(err)
	}
	return names
}

func TestMigrateFromSchema4(t *testing.T) {
	path := filepath.Join(t.TempDir(), "foghorn.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(schema4); err != nil {
		t.Fatal(err)
	}
	old.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()

	var version int
	if err := s.pool.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 6 {
		t.Errorf("user_version = %d, %v", version, err)
	}
	// Verdicts moved, with no time (D19), so they never count as judged lately.
	var n, untimed int
	if err := s.pool.QueryRow("SELECT count(*), sum(at = '') FROM verdicts").Scan(&n, &untimed); err != nil || n != 2 || untimed != 2 {
		t.Errorf("verdicts: %d rows, %d without time, %v", n, untimed, err)
	}
	now := time.Date(2026, 11, 5, 8, 0, 0, 0, time.UTC)
	if tot, err := s.Totals(now.Add(-30 * 24 * time.Hour)); err != nil || tot.Judged != 0 {
		t.Errorf("Totals = %+v, %v; want Judged 0", tot, err)
	}
	for id, want := range map[int64]string{1: core.VerdictRelevant, 2: core.VerdictIrrelevant, 3: ""} {
		if it, err := s.Item(id); err != nil || it.Verdict != want {
			t.Errorf("item %d verdict = %v, %v; want %q", id, it, err, want)
		}
	}
	if err := s.pool.QueryRow("SELECT count(*) FROM pragma_table_info('items') WHERE name = 'verdict'").Scan(&n); err != nil || n != 0 {
		t.Errorf("items still has a verdict column (%d, %v)", n, err)
	}
	// One record per item, its facts the old extra fields.
	for id, facts := range map[int64]string{1: `{"severity":"HIGH"}`, 2: "", 3: `{"kev":true}`} {
		recs, err := s.Records(id)
		if err != nil || len(recs) != 1 {
			t.Fatalf("item %d records = %+v, %v", id, recs, err)
		}
		r := recs[0]
		if string(r.Extra) != facts || r.SourceKey != "rss:acme:x" || r.SubjectID != "acme" || !r.UpdatedAt.Equal(r.SeenAt) {
			t.Errorf("item %d record = %+v", id, r)
		}
	}
	if recs, _ := s.Records(1); recs[0].Level != core.LevelAlert || recs[0].Reason != "why" || recs[0].Keys[0] != "CVE-2026-1" {
		t.Errorf("record 1 = %+v", recs[0])
	}
	st, err := s.SourceState("rss:acme:x")
	if err != nil || st.Failures != 1 || st.Paused || st.Every != 0 || st.Ask != "" || st.ErrorKind != "" {
		t.Errorf("source state = %+v, %v", st, err)
	}
	fresh := newStore(t)
	for _, table := range []string{"items", "sources"} {
		if got, want := columnNames(t, s, table), columnNames(t, fresh, table); got != want {
			t.Errorf("%s columns:\n got %s\nwant %s", table, got, want)
		}
	}
}

func TestSaveSourceStateKeepsSettings(t *testing.T) {
	s := newStore(t)
	if err := s.SetSourcePaused("rss:a:x", true); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSourceSettings("rss:a:x", 6*time.Hour, "all"); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveSourceState(core.SourceState{Key: "rss:a:x", Failures: 2, LastError: "x", ErrorKind: "auth"}); err != nil {
		t.Fatal(err)
	}
	st, err := s.SourceState("rss:a:x")
	want := core.SourceState{Key: "rss:a:x", Failures: 2, LastError: "x", ErrorKind: "auth", Paused: true, Every: 6 * time.Hour, Ask: "all"}
	if err != nil || !reflect.DeepEqual(st, want) {
		t.Errorf("state = %+v, %v\nwant %+v", st, err, want)
	}
	// Settings change nothing else.
	if err := s.SetSourcePaused("rss:a:x", false); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSourceSettings("rss:a:x", 0, ""); err != nil {
		t.Fatal(err)
	}
	want.Paused, want.Every, want.Ask = false, 0, ""
	if st, _ := s.SourceState("rss:a:x"); !reflect.DeepEqual(st, want) {
		t.Errorf("state = %+v, want %+v", st, want)
	}
	if err := s.SetSourceSettings("rss:a:x", 0, "some"); err == nil {
		t.Error("accepted an unknown ask")
	}
}

func TestPruneSourcesDropsSettings(t *testing.T) {
	s := newStore(t)
	if err := s.SetSourcePaused("rss:a:x", true); err != nil {
		t.Fatal(err)
	}
	if err := s.PruneSources([]string{"rss:b:y"}); err != nil {
		t.Fatal(err)
	}
	if st, err := s.SourceState("rss:a:x"); err != nil || st.Paused {
		t.Errorf("a source that left and came back = %+v, %v; want unpaused", st, err)
	}
}

func TestSearchSpecRoundTrip(t *testing.T) {
	s := newStore(t)
	sr := core.Search{Name: "All of it", Words: []string{"jazz*", "folk"}, Not: []string{"cancelled"}, Codes: []string{"c1"},
		Kinds: []string{"gig"}, Forms: []string{"f"}, Stages: []string{"open"}, Orgs: []string{"Hall"}, Places: []string{"DEU"},
		MinAmount: 500, NoAmount: true, MinDays: 7, Sources: []string{"rss:a:x"}, Notify: core.NotifyNow, Paused: true}
	if err := s.SaveSearch(&sr, t0); err != nil {
		t.Fatal(err)
	}
	got, err := s.Search(sr.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := sr
	want.CreatedAt, want.UpdatedAt = t0, t0
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("round trip:\n got %+v\nwant %+v", *got, want)
	}
	// A spec without no_amount reads as false, never true.
	if _, err := s.pool.Exec("UPDATE searches SET spec = '{}' WHERE id = ?", sr.ID); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Search(sr.ID); got.NoAmount || got.Words != nil {
		t.Errorf("empty spec = %+v", got)
	}
	// Update keeps CreatedAt.
	sr.Name, sr.Paused = "Renamed", false
	if err := s.SaveSearch(&sr, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Search(sr.ID); got.Name != "Renamed" || got.Paused || !got.CreatedAt.Equal(t0) || !got.UpdatedAt.Equal(t0.Add(time.Hour)) {
		t.Errorf("after update = %+v", got)
	}
	if _, err := s.pool.Exec("INSERT INTO searches (name, notify, created_at, updated_at) VALUES ('x', 'loud', '', '')"); err == nil {
		t.Error("the table accepted an unknown notify")
	}
}

func TestDeleteSearchKeepsItemsAndVerdicts(t *testing.T) {
	s := newStore(t)
	it := add(t, s, "a", "g", core.LevelDigest, t0)
	if err := s.SetVerdict(it.ID, core.VerdictRelevant); err != nil {
		t.Fatal(err)
	}
	sr := core.Search{Name: "S"}
	if err := s.SaveSearch(&sr, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMatches(sr.ID, map[int64]core.Hit{it.ID: {Where: core.HitAll}}, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteSearch(sr.ID, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Item(it.ID); err != nil || got.Verdict != core.VerdictRelevant {
		t.Errorf("item after delete = %+v, %v", got, err)
	}
	if list, _ := s.Searches(); len(list) != 0 {
		t.Errorf("Searches lists a deleted one: %+v", list)
	}
	if got, err := s.Search(sr.ID); err != nil || got.DeletedAt.IsZero() {
		t.Errorf("deleted search = %+v, %v", got, err)
	}
	var n int
	if err := s.pool.QueryRow("SELECT count(*) FROM matches").Scan(&n); err != nil || n != 0 {
		t.Errorf("matches after delete = %d, %v", n, err)
	}
	if err := s.RestoreSearch(sr.ID, t0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if list, _ := s.Searches(); len(list) != 1 {
		t.Errorf("restored search not listed")
	}
	// Purging removes only searches deleted before the time.
	if err := s.DeleteSearch(sr.ID, t0.Add(3*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.PurgeSearches(t0.Add(3 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Search(sr.ID); err != nil {
		t.Errorf("purged too early: %v", err)
	}
	if err := s.PurgeSearches(t0.Add(4 * time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Search(sr.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("not purged: %v", err)
	}
}

// deadline sets a deadline fact on an item.
func withDeadline(t *testing.T, s *Store, guid string, d core.Date) core.Item {
	t.Helper()
	it := core.Item{SourceKey: "src", SubjectID: "a", Entry: core.Entry{GUID: guid}, Level: core.LevelDigest, SeenAt: t0}
	if d != (core.Date{}) {
		core.SetFact(&it.Entry, "deadline", d)
	}
	if err := s.InsertItem(&it); err != nil {
		t.Fatal(err)
	}
	return it
}

// TestExpiredSQL checks the four cases of the expiry rule.
func TestExpiredSQL(t *testing.T) {
	s := newStore(t)
	now := time.Date(2026, 12, 22, 16, 37, 30, 0, time.UTC)
	today := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	day := func(d int) time.Time { return today.AddDate(0, 0, d) }
	yesterday := withDeadline(t, s, "yesterday", core.Date{At: day(-1)})
	todays := withDeadline(t, s, "today", core.Date{At: day(0)})
	secondAgo := withDeadline(t, s, "second", core.Date{At: now.Add(-time.Second), Time: true})
	inAMinute := withDeadline(t, s, "minute", core.Date{At: now.Add(time.Minute), Time: true})
	open := withDeadline(t, s, "open", core.Date{Open: true})
	none := withDeadline(t, s, "none", core.Date{})
	f := ItemFilter{MinLevel: core.LevelDrop, DeadlineKey: "deadline", Now: now, Today: today, Order: "closing"}
	f.Open = true
	got, err := s.Items(f)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int64{todays.ID, inAMinute.ID, open.ID, none.ID}; !reflect.DeepEqual(ids(got), want) {
		t.Errorf("open = %v, want %v", ids(got), want)
	}
	f.Open, f.Closed, f.ClosedFrom, f.Order = false, true, day(-30), "latest"
	if got, err = s.Items(f); err != nil {
		t.Fatal(err)
	}
	if want := []int64{secondAgo.ID, yesterday.ID}; !reflect.DeepEqual(ids(got), want) {
		t.Errorf("closed = %v, want %v", ids(got), want)
	}
	f.ClosedFrom = day(0)
	if got, _ := s.Items(f); !reflect.DeepEqual(ids(got), []int64{secondAgo.ID}) {
		t.Errorf("closed since today = %v", ids(got))
	}
	if n, err := s.Count(ItemFilter{MinLevel: core.LevelDrop, DeadlineKey: "deadline", Now: now, Today: today, Open: true}); err != nil || n != 4 {
		t.Errorf("Count = %d, %v", n, err)
	}
	if _, err := s.Items(ItemFilter{Open: true}); err == nil {
		t.Error("Open without DeadlineKey accepted")
	}
}

func TestItemFilterUserState(t *testing.T) {
	s := newStore(t)
	mk := func(guid, title, kind string, amount *core.Money) core.Item {
		it := core.Item{SourceKey: "src", SubjectID: "a", Entry: core.Entry{GUID: guid, Title: title, Kind: kind}, Level: core.LevelDrop, SeenAt: t0}
		if amount != nil {
			core.SetFact(&it.Entry, "fee", *amount)
		}
		if err := s.InsertItem(&it); err != nil {
			t.Fatal(err)
		}
		return it
	}
	a := mk("a", "Ωραία ΣΥΝΑΥΛΙΑ", "gig", &core.Money{Amount: 500, Currency: "EUR"})
	b := mk("b", "Straßenfest", "residency", &core.Money{Amount: 9000, Currency: "USD"})
	c := mk("c", "Open stage", "gig", &core.Money{Amount: 2000, Currency: "eur"})
	if err := s.SetFavourite(b.ID, true, t0); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFavourite(b.ID, true, t0); err != nil { // twice is fine
		t.Fatal(err)
	}
	if err := s.SetVerdict(c.ID, core.VerdictIrrelevant); err != nil {
		t.Fatal(err)
	}
	if err := s.SetFavourite(99, true, t0); !errors.Is(err, ErrNotFound) {
		t.Errorf("favourite of an unknown item: %v", err)
	}
	ent, err := s.EnsureEntity(core.Org{Name: "Δημοτικό Θέατρο", Country: "GRC"}, t0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetItemEntities(c.ID, []core.ItemEntity{{EntityID: ent, Role: "venue"}}); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		f    ItemFilter
		want []int64
	}{
		{"Greek title, other case", ItemFilter{Query: "συναυλία"}, nil}, // accents are not folded
		{"Greek title", ItemFilter{Query: "ΣΥΝΑΥΛΙΑ"}, []int64{a.ID}},
		{"lower case of non-ASCII", ItemFilter{Query: "ωραία"}, []int64{a.ID}},
		{"German", ItemFilter{Query: "STRASSE"}, nil},
		{"German sharp s", ItemFilter{Query: "straß"}, []int64{b.ID}},
		{"entity name", ItemFilter{Query: "θέατρο"}, []int64{c.ID}},
		{"favourites", ItemFilter{Favourite: true}, []int64{b.ID}},
		{"not judged", ItemFilter{Verdict: "none"}, []int64{b.ID, a.ID}},
		{"irrelevant", ItemFilter{Verdict: core.VerdictIrrelevant}, []int64{c.ID}},
		{"kind", ItemFilter{Kind: "gig"}, []int64{c.ID, a.ID}},
		{"ids", ItemFilter{IDs: []int64{a.ID, c.ID}}, []int64{c.ID, a.ID}},
		{"amount order", ItemFilter{Order: "amount", AmountKey: "fee", AmountCurrency: "EUR"}, []int64{c.ID, a.ID, b.ID}},
	}
	for _, tt := range tests {
		tt.f.MinLevel = core.LevelDrop
		got, err := s.Items(tt.f)
		if err != nil {
			t.Errorf("%s: %v", tt.name, err)
			continue
		}
		if !reflect.DeepEqual(ids(got), tt.want) {
			t.Errorf("%s: got %v, want %v", tt.name, ids(got), tt.want)
		}
	}
	if got, _ := s.Item(b.ID); !got.Favourite {
		t.Error("Favourite not read")
	}
	if err := s.SetFavourite(b.ID, false, t0); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Item(b.ID); got.Favourite {
		t.Error("Favourite not cleared")
	}
	if err := s.DeleteItem(c.ID); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.pool.QueryRow("SELECT (SELECT count(*) FROM verdicts) + (SELECT count(*) FROM item_entities)").Scan(&n); err != nil || n != 0 {
		t.Errorf("rows left after DeleteItem: %d, %v", n, err)
	}
	if err := s.DeleteItem(c.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete: %v", err)
	}
}

func TestRecords(t *testing.T) {
	s := newStore(t)
	it := add(t, s, "a", "g", core.LevelDigest, t0)
	r := core.Record{ItemID: it.ID, SubjectID: "a", SourceKey: "src", Entry: core.Entry{GUID: "g", Title: "T", Keys: []string{"K"},
		Orgs: []core.Org{{Role: "venue", Name: "Hall"}}}, Scope: core.ScopeOrganisation, Level: core.LevelAlert, SeenAt: t0, UpdatedAt: t0}
	core.SetFact(&r.Entry, "fee", core.Money{Amount: 5, Currency: "EUR"})
	if err := s.SaveRecord(&r); err != nil || r.ID == 0 {
		t.Fatalf("insert: %v, id %d", err, r.ID)
	}
	got, err := s.Record("src", "g", "a")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*got, r) {
		t.Errorf("round trip:\n got %+v\nwant %+v", *got, r)
	}
	// Saving the same again keeps UpdatedAt; a new level is no change.
	same := r
	same.ID, same.ItemID, same.SeenAt, same.UpdatedAt, same.Level = 0, 0, t0.Add(time.Hour), t0.Add(time.Hour), core.LevelDrop
	if err := s.SaveRecord(&same); err != nil {
		t.Fatal(err)
	}
	if same.ID != r.ID || same.ItemID != it.ID || !same.SeenAt.Equal(t0) || !same.UpdatedAt.Equal(t0) {
		t.Errorf("unchanged save = %+v", same)
	}
	changed := same
	changed.UpdatedAt = t0.Add(2 * time.Hour)
	core.SetFact(&changed.Entry, "fee", core.Money{Amount: 6, Currency: "EUR"})
	if err := s.SaveRecord(&changed); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Record("src", "g", "a"); !got.UpdatedAt.Equal(t0.Add(2*time.Hour)) || got.Level != core.LevelDrop {
		t.Errorf("changed save = %+v", got)
	}
	if _, err := s.Record("src", "other", "a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown record: %v", err)
	}
	if err := s.SaveRecord(&core.Record{SubjectID: "a", SourceKey: "src", Entry: core.Entry{GUID: "x"}}); err == nil {
		t.Error("inserted a record without an item")
	}

	// A second item with a record of another source, split from the first.
	it2 := add(t, s, "a", "g2", core.LevelDigest, t0.Add(time.Minute), "k")
	r2 := core.Record{ItemID: it2.ID, SubjectID: "a", SourceKey: "other", Entry: core.Entry{GUID: "g2"}, SeenAt: t0.Add(-time.Minute)}
	if err := s.SaveRecord(&r2); err != nil {
		t.Fatal(err)
	}
	if err := s.AddSplit(r2.ID, r.ID, t0); err != nil {
		t.Fatal(err)
	}
	if p, err := s.SplitPartners(it.ID); err != nil || !reflect.DeepEqual(p, []int64{it2.ID}) {
		t.Errorf("SplitPartners = %v, %v", p, err)
	}
	if split, err := s.SplitFrom(it.ID, "other"); err != nil || !split {
		t.Errorf("SplitFrom = %v, %v", split, err)
	}
	if src, err := s.ItemSources([]int64{it.ID, it2.ID}); err != nil || !reflect.DeepEqual(src, map[int64][]string{it.ID: {"src"}, it2.ID: {"other"}}) {
		t.Errorf("ItemSources = %v, %v", src, err)
	}
	if err := s.MoveRecords([]int64{r2.ID}, it.ID); err != nil {
		t.Fatal(err)
	}
	if recs, err := s.RecordsOf([]int64{it.ID}); err != nil || len(recs[it.ID]) != 2 || recs[it.ID][0].ID != r2.ID {
		t.Errorf("RecordsOf after move = %+v, %v", recs, err)
	}
	if err := s.RemoveSplits([]int64{it.ID}); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.SplitPartners(it.ID); len(p) != 0 {
		t.Errorf("split left: %v", p)
	}
	if got, err := s.ItemsByKeys("a", []string{"K", "nope"}); err != nil || !reflect.DeepEqual(ids(got), []int64{it2.ID}) {
		t.Errorf("ItemsByKeys = %v, %v", ids(got), err)
	}
}

func TestEntities(t *testing.T) {
	s := newStore(t)
	a, err := s.EnsureEntity(core.Org{Name: "Example  Hall", Country: "deu", IDs: []string{"id:DEU:de 123"}}, t0)
	if err != nil {
		t.Fatal(err)
	}
	same := []core.Org{
		{Name: "Other name", IDs: []string{"ID:DEU:DE123"}}, // by id
		{Name: "example hall", Country: "DEU"},              // by name and country
	}
	for _, o := range same {
		if id, err := s.EnsureEntity(o, t0); err != nil || id != a {
			t.Errorf("EnsureEntity(%+v) = %d, %v; want %d", o, id, err, a)
		}
	}
	b, err := s.EnsureEntity(core.Org{Name: "Example Hall", Country: "AUT"}, t0)
	if err != nil || b == a {
		t.Errorf("another country gave %d, %v", b, err)
	}
	if err := s.AddEntityName(a, "The Hall"); err != nil {
		t.Fatal(err)
	}
	e, err := s.Entity(a)
	if err != nil || e.Name != "Example  Hall" || e.Country != "DEU" || !reflect.DeepEqual(e.Names, []string{"The Hall"}) || !reflect.DeepEqual(e.IDs, []string{"ID:DEU:DE123"}) {
		t.Errorf("Entity = %+v, %v", e, err)
	}
	it := add(t, s, "x", "g", core.LevelDigest, t0)
	if err := s.SetItemEntities(it.ID, []core.ItemEntity{{EntityID: b, Role: "promoter"}, {EntityID: a, Role: "venue"}, {EntityID: a, Role: "venue"}}); err != nil {
		t.Fatal(err)
	}
	links, err := s.ItemEntities(it.ID)
	want := []core.ItemEntity{{ItemID: it.ID, EntityID: b, Role: "promoter", Name: "Example Hall", Country: "AUT"}, {ItemID: it.ID, EntityID: a, Role: "venue", Name: "Example  Hall", Country: "DEU"}}
	if err != nil || !reflect.DeepEqual(links, want) {
		t.Errorf("ItemEntities = %+v, %v", links, err)
	}
	if list, err := s.Entities(EntityFilter{Query: "the hall"}); err != nil || len(list) != 1 || list[0].ID != a {
		t.Errorf("Entities by extra name = %+v, %v", list, err)
	}
	if list, err := s.Entities(EntityFilter{Role: "promoter"}); err != nil || len(list) != 1 || list[0].ID != b {
		t.Errorf("Entities by role = %+v, %v", list, err)
	}
	if items, err := s.EntityItems(a, "venue", 0); err != nil || len(items) != 1 || items[0].Item.ID != it.ID || items[0].Role != "venue" {
		t.Errorf("EntityItems = %+v, %v", items, err)
	}
	if roles, err := s.EntityRoles(a); err != nil || !reflect.DeepEqual(roles, map[string]int{"venue": 1}) {
		t.Errorf("EntityRoles = %v, %v", roles, err)
	}
	if err := s.SetItemEntities(it.ID, []core.ItemEntity{{EntityID: b, Role: "promoter"}}); err != nil {
		t.Fatal(err)
	}
	if list, err := s.Entities(EntityFilter{}); err != nil || len(list) != 1 || list[0].ID != b {
		t.Errorf("Entities lists one no item names: %+v, %v", list, err)
	}
	if _, err := s.Entity(99); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown entity: %v", err)
	}
}

func TestMatchesAndCounts(t *testing.T) {
	s := newStore(t)
	now := t0.Add(48 * time.Hour)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
	fresh := core.Item{SourceKey: "src", SubjectID: "a", Entry: core.Entry{GUID: "fresh"}, Level: core.LevelDrop, SeenAt: now.Add(-time.Hour)}
	core.SetFact(&fresh.Entry, "deadline", core.Date{At: today.AddDate(0, 0, 3)})
	core.SetFact(&fresh.Entry, "city", []string{"deu", "AUT"})
	old := core.Item{SourceKey: "src", SubjectID: "a", Entry: core.Entry{GUID: "old"}, Level: core.LevelDrop, SeenAt: now.Add(-10 * 24 * time.Hour), SentAt: now.Add(-time.Hour)}
	core.SetFact(&old.Entry, "deadline", core.Date{At: today.AddDate(0, 0, -1)})
	core.SetFact(&old.Entry, "city", []string{"DEU"})
	for _, it := range []*core.Item{&fresh, &old} {
		if err := s.InsertItem(it); err != nil {
			t.Fatal(err)
		}
		r := core.Record{ItemID: it.ID, SubjectID: "a", SourceKey: "src", Entry: it.Entry, SeenAt: it.SeenAt}
		if err := s.SaveRecord(&r); err != nil {
			t.Fatal(err)
		}
	}
	sa, sb := core.Search{Name: "A"}, core.Search{Name: "B"}
	for _, sr := range []*core.Search{&sa, &sb} {
		if err := s.SaveSearch(sr, t0); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetMatches(sa.ID, map[int64]core.Hit{fresh.ID: {Where: core.HitTitle, Word: "x"}, old.ID: {Where: core.HitAll}}, t0); err != nil {
		t.Fatal(err)
	}
	// Unchanged rows keep their time, changed ones get the new one.
	if err := s.SetMatches(sa.ID, map[int64]core.Hit{fresh.ID: {Where: core.HitTitle, Word: "x"}, old.ID: {Where: core.HitOrg, Word: "y"}}, t0.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.SetItemMatches(fresh.ID, []int64{sb.ID}, map[int64]core.Hit{sb.ID: {Where: core.HitAll}}, t0.Add(2*time.Hour)); err != nil {
		t.Fatal(err)
	}
	got, err := s.Matches(fresh.ID)
	want := []core.Match{
		{SearchID: sa.ID, Search: "A", Hit: core.Hit{Where: core.HitTitle, Word: "x"}, At: t0},
		{SearchID: sb.ID, Search: "B", Hit: core.Hit{Where: core.HitAll}, At: t0.Add(2 * time.Hour)},
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("Matches = %+v, %v\nwant %+v", got, err, want)
	}
	if m, _ := s.Matches(old.ID); len(m) != 1 || !m[0].At.Equal(t0.Add(time.Hour)) {
		t.Errorf("changed match = %+v", m)
	}
	items, err := s.Items(ItemFilter{MinLevel: core.LevelDrop, SearchID: AnySearch, WithMatches: true})
	if err != nil || len(items) != 2 || len(items[0].Matches) != 2 {
		t.Errorf("Items WithMatches = %+v, %v", items, err)
	}
	if got, _ := s.Items(ItemFilter{MinLevel: core.LevelDrop, SearchID: sb.ID}); !reflect.DeepEqual(ids(got), []int64{fresh.ID}) {
		t.Errorf("by search = %v", ids(got))
	}
	counts, err := s.SearchCounts("deadline", now, today)
	if err != nil || !reflect.DeepEqual(counts, map[int64]SearchCount{sa.ID: {New: 1, Open: 1, Month: 2}, sb.ID: {New: 1, Open: 1, Month: 1}}) {
		t.Errorf("SearchCounts = %v, %v", counts, err)
	}
	// SetItemMatches leaves searches it was not given alone, and deletes the others' rows.
	if err := s.SetItemMatches(fresh.ID, []int64{sb.ID}, nil, now); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.Matches(fresh.ID); len(m) != 1 || m[0].SearchID != sa.ID {
		t.Errorf("after SetItemMatches = %+v", m)
	}
	if err := s.SetVerdictAt(fresh.ID, core.VerdictRelevant, now); err != nil {
		t.Fatal(err)
	}
	tot, err := s.Totals(now.Add(-24 * time.Hour))
	if err != nil || tot != (Totals{Delivered: 1, Matched: 1, AtOnce: 1, Judged: 1}) {
		t.Errorf("Totals = %+v, %v", tot, err)
	}
	sc, err := s.SourceCounts(now.Add(-30*24*time.Hour), func(key string) string { return key })
	if err != nil || sc["src"] != (SourceCount{Delivered: 2, Matched: 2}) {
		t.Errorf("SourceCounts = %v, %v", sc, err)
	}
	places, err := s.PlaceCounts("city", 8)
	if err != nil || !reflect.DeepEqual(places, []string{"DEU", "AUT"}) {
		t.Errorf("PlaceCounts = %v, %v", places, err)
	}
	// Matches of a deleted search are gone at once.
	if err := s.DeleteSearch(sa.ID, now); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Items(ItemFilter{MinLevel: core.LevelDrop, SearchID: AnySearch}); len(got) != 0 {
		t.Errorf("items of a deleted search: %v", ids(got))
	}
	if counts, _ := s.SearchCounts("", now, today); len(counts) != 0 {
		t.Errorf("counts of a deleted search: %v", counts)
	}
}

// A search that goes by the poller's rating did not find an item the rating
// dropped and another search raised. An item without another search keeps it.
func TestRatedDropIsNotFoundByTheRating(t *testing.T) {
	s := newStore(t)
	rated, own := core.Search{Name: "Rated", AsRated: true}, core.Search{Name: "Own"}
	for _, sr := range []*core.Search{&rated, &own} {
		if err := s.SaveSearch(sr, t0); err != nil {
			t.Fatal(err)
		}
	}
	add := func(guid string, rating core.Level, searches ...int64) int64 {
		t.Helper()
		it := core.Item{SourceKey: "src", SubjectID: "a", Entry: core.Entry{GUID: guid}, Level: core.LevelDigest, SeenAt: t0}
		if err := s.InsertItem(&it); err != nil {
			t.Fatal(err)
		}
		if err := s.SaveRecord(&core.Record{ItemID: it.ID, SubjectID: "a", SourceKey: "src", Entry: it.Entry, Level: rating, SeenAt: t0}); err != nil {
			t.Fatal(err)
		}
		hits := map[int64]core.Hit{}
		for _, id := range searches {
			hits[id] = core.Hit{Where: core.HitAll}
		}
		if err := s.SetItemMatches(it.ID, searches, hits, t0); err != nil {
			t.Fatal(err)
		}
		return it.ID
	}
	raised := add("raised", core.LevelDrop, rated.ID, own.ID)
	both := add("both", core.LevelDigest, rated.ID, own.ID)
	listed := add("listed", core.LevelDrop, rated.ID) // raised by something other than a search
	for id, want := range map[int64]int{raised: 1, both: 2, listed: 1} {
		if m, err := s.Matches(id); err != nil || len(m) != want {
			t.Errorf("item %d: matches %+v, %v, want %d", id, m, err, want)
		}
	}
	counts, err := s.SearchCounts("", t0, t0)
	if err != nil || counts[rated.ID].Open != 2 || counts[own.ID].Open != 2 {
		t.Errorf("counts = %v, %v", counts, err)
	}
	got, err := s.Items(ItemFilter{MinLevel: core.LevelDrop, SearchID: rated.ID})
	if err != nil || len(got) != 2 || slices.Contains(ids(got), raised) {
		t.Errorf("rated finds %v, %v", ids(got), err)
	}
}

// An organisation stored without a country is the one of its name that comes
// with a country later; two countries stay two organisations.
func TestEntityGetsItsCountry(t *testing.T) {
	s := newStore(t)
	ensure := func(country string, ids ...string) int64 {
		t.Helper()
		id, err := s.EnsureEntity(core.Org{Name: "Example Hall", Country: country, IDs: ids}, t0)
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	a := ensure("")
	if got := ensure("DEU", "id:DEU:1"); got != a {
		t.Errorf("with a country: entity %d, want %d", got, a)
	}
	if e, err := s.Entity(a); err != nil || e.Country != "DEU" || len(e.IDs) != 1 {
		t.Errorf("entity = %+v, %v", e, err)
	}
	if got := ensure(""); got != a {
		t.Errorf("without a country, one of that name: entity %d, want %d", got, a)
	}
	b := ensure("AUT")
	if b == a || ensure("DEU") != a || ensure("AUT") != b {
		t.Errorf("another country gave %d beside %d", b, a)
	}
	if c := ensure(""); c == a || c == b {
		t.Errorf("without a country, two of that name: took %d", c)
	}
}
