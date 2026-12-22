package engine_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/internal/kittest"
	"github.com/0xandi/foghorn/kit/sources"
	"github.com/0xandi/foghorn/kit/store"
)

// watch is the managed search of the subject "gigs": the poller's rating
// decides.
var watch = core.Search{Name: "Gigs", Managed: "watch:gigs", Subjects: []string{"gigs"}, AsRated: true, NoAmount: true, Notify: core.NotifyNow}

// world runs polls over a store with a clock the test sets.
type world struct {
	*engine.Engine
	t    *testing.T
	at   time.Time
	plan engine.Plan
	err  error // of Load
	sent *quiet
}

func newWorld(t *testing.T, f *core.Flavour, searches ...core.Search) *world {
	w := &world{t: t, at: now, sent: &quiet{}, plan: engine.Plan{Searches: searches}}
	client := sources.NewClient(core.App{Command: "testapp"})
	client.ExecExtra = func(item json.RawMessage) (any, error) { // the facts of posts
		var v struct {
			Extra map[string]json.RawMessage `json:"extra"`
		}
		err := json.Unmarshal(item, &v)
		return v.Extra, err
	}
	w.Engine = &engine.Engine{Store: open(t), Client: client, Notify: w.sent, Flavour: f,
		Now: func() time.Time { return w.at }, Load: func() (engine.Plan, error) { return w.plan, w.err }}
	return w
}

// poll runs one poll an hour after the last one.
func (w *world) poll(pollers ...engine.Poller) {
	w.t.Helper()
	w.at = w.at.Add(time.Hour)
	if pollers != nil {
		w.plan.Pollers = pollers
	}
	if err := w.Poll(context.Background()); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) item(guid string) core.Item {
	w.t.Helper()
	items, err := w.Store.Items(store.ItemFilter{MinLevel: core.LevelDrop, WithMatches: true})
	if err != nil {
		w.t.Fatal(err)
	}
	for _, it := range items {
		if it.GUID == guid {
			return it
		}
	}
	w.t.Fatalf("no item %s in %+v", guid, items)
	return core.Item{}
}

func (w *world) count() int {
	n, err := w.Store.Count(store.ItemFilter{MinLevel: core.LevelDrop})
	if err != nil {
		w.t.Fatal(err)
	}
	return n
}

// save adds a search of the user.
func (w *world) save(s core.Search) int64 {
	w.t.Helper()
	s.NoAmount = true
	if err := w.Store.SaveSearch(&s, now); err != nil {
		w.t.Fatal(err)
	}
	return s.ID
}

func rated(key string, en core.Entry, level core.Level) *fake {
	return &fake{posts: []post{{key, en, level}}}
}

// Rule 1 and 2: AsRated gives the entry's level and reason, others only
// raise above it, and an expired item stays drop.
func TestAsRated(t *testing.T) {
	w := newWorld(t, kittest.Flavour(), watch)
	w.save(core.Search{Name: "Jazz", Words: []string{"jazz"}, Notify: core.NotifySummary})
	w.save(core.Search{Name: "Brass", Words: []string{"brass"}, Notify: core.NotifyNow})
	late := entry("late", "Late gig")
	core.SetFact(&late, "deadline", core.Date{At: now.AddDate(0, 0, -3)})
	w.poll(&fake{posts: []post{
		{kittest.Board, entry("alert", "Brass and jazz"), core.LevelAlert},
		{kittest.Board, entry("digest", "Jazz"), core.LevelDigest},
		{kittest.Board, entry("drop", "Folk"), core.LevelDrop},
		{kittest.Board, entry("raised", "More jazz"), core.LevelDrop},
		{kittest.Board, entry("brass", "Only brass"), core.LevelDrop},
		{kittest.Board, late, core.LevelAlert},
	}})
	for guid, want := range map[string][2]string{
		"alert":  {"alert", "rated"}, // a tie: the rating wins
		"digest": {"digest", "rated"},
		"drop":   {"drop", "rated"},
		"raised": {"digest", "Jazz: title says “jazz”"},
		"brass":  {"digest", "Brass: title says “brass”"}, // at once needs a rating of alert
		"late":   {"drop", "rated"},
	} {
		if it := w.item(guid); string(it.Level) != want[0] || it.Reason != want[1] {
			t.Errorf("%s: %s %q, want %v", guid, it.Level, it.Reason, want)
		}
	}
	if len(w.sent.alerts) != 1 || w.sent.alerts[0].GUID != "alert" {
		t.Errorf("sent %+v", w.sent.alerts)
	}
	// A lower rating later sinks nothing, a higher one raises.
	w.poll(&fake{posts: []post{{kittest.Board, entry("alert", "Brass and jazz"), core.LevelDrop}, {kittest.Board, entry("drop", "Folk"), core.LevelDigest}}})
	if a, d := w.item("alert"), w.item("drop"); a.Level != core.LevelAlert || d.Level != core.LevelDigest || !d.SeenAt.Equal(now.Add(time.Hour)) {
		t.Errorf("after new ratings: %s, %s seen %s", a.Level, d.Level, d.SeenAt)
	}
}

// The rating other searches use is the highest of the item's records and of
// the entry.
func TestRatingOfRecords(t *testing.T) {
	f := kittest.Flavour()
	w := newWorld(t, f)
	w.poll(rated(kittest.Board, entry("a", "Strings", "K-1"), core.LevelAlert)) // no search yet
	w.save(core.Search{Name: "Strings", Words: []string{"strings"}, Notify: core.NotifyNow})
	w.poll(rated(kittest.Hall, entry("b", "Strings again", "K-1"), core.LevelDrop))
	if it := w.item("a"); it.Level != core.LevelAlert || it.Reason != "Strings: title says “strings”" {
		t.Errorf("%s %q", it.Level, it.Reason)
	}
}

// posts is an exec source whose output the test changes.
type posts struct {
	t    *testing.T
	file string
	*engine.Feeds
	key string
}

func newPosts(t *testing.T, group time.Duration) *posts {
	p := &posts{t: t, file: filepath.Join(t.TempDir(), "out.json")}
	src := core.Source{Type: "exec", Command: []string{"cat", p.file}, Kind: "gig"}
	p.key = src.Key("gigs")
	p.Feeds = &engine.Feeds{Subjects: []core.Subject{{ID: "gigs", Name: "Gigs", Sources: []core.Source{src}}}, GroupWithin: group,
		Level: func(en core.Entry, _ core.Source, _ time.Time) (core.Level, string) {
			switch {
			case strings.Contains(en.Title, "urgent"):
				return core.LevelAlert, "says urgent"
			case strings.Contains(en.Title, "soon"):
				return core.LevelDigest, "says soon"
			}
			return core.LevelDrop, "says nothing"
		}}
	p.set()
	return p
}

func (p *posts) set(entries ...core.Entry) {
	data, err := json.Marshal(append([]core.Entry{}, entries...))
	if err == nil {
		err = os.WriteFile(p.file, data, 0o600)
	}
	if err != nil {
		p.t.Fatal(err)
	}
}

// Parse reads facts and organisations out of a feed's entry, and an alert
// names the organisations.
func TestFeedsParse(t *testing.T) {
	w := newWorld(t, kittest.Flavour(), watch)
	p := newPosts(t, 0)
	p.Parse = func(_ core.Source, en *core.Entry) {
		if title, hall, ok := strings.Cut(en.Title, " at "); ok {
			en.Title, en.Orgs = title, []core.Org{{Role: "venue", Name: hall}}
		}
	}
	w.poll(p)
	p.set(entry("a", "An urgent gig at Example Hall"))
	w.poll(p)
	if it := w.item("a"); it.Title != "An urgent gig" {
		t.Errorf("title %q", it.Title)
	}
	if len(w.sent.alerts) != 1 || len(w.sent.alerts[0].Orgs) != 1 || w.sent.alerts[0].Orgs[0].Name != "Example Hall" {
		t.Errorf("sent %+v", w.sent.alerts)
	}
}

// Rule 3: an edited post is levelled again when its title or text changed,
// and is news when that raised it.
func TestEditedPost(t *testing.T) {
	w := newWorld(t, kittest.Flavour(), watch)
	p := newPosts(t, 0)
	w.poll(p)
	en := entry("a", "A gig")
	p.set(en)
	w.poll(p)
	first := w.item("a")
	if first.Level != core.LevelDrop || first.Reason != "says nothing" || first.Kind != "gig" {
		t.Fatalf("new post: %s %q, kind %q", first.Level, first.Reason, first.Kind)
	}

	en.Title = "A gig soon"
	p.set(en)
	w.poll(p)
	raised := w.item("a")
	if raised.Level != core.LevelDigest || raised.Reason != "edited post: says soon" || !raised.SeenAt.Equal(w.at) || raised.Title != en.Title {
		t.Errorf("edited: %s %q seen %s", raised.Level, raised.Reason, raised.SeenAt)
	}

	// Only the link and a fact: the record and the link follow, no level.
	p.Level = func(core.Entry, core.Source, time.Time) (core.Level, string) { return core.LevelAlert, "new rules" }
	en.URL = "https://board.example/moved"
	core.SetFact(&en, "deadline", core.Date{At: now.AddDate(0, 0, 9)})
	p.set(en)
	w.poll(p)
	it := w.item("a")
	rec, err := w.Store.Record(p.key, "a", "gigs")
	if err != nil {
		t.Fatal(err)
	}
	if it.Level != core.LevelDigest || !it.SeenAt.Equal(raised.SeenAt) || it.URL != en.URL || rec.URL != en.URL || rec.Level != core.LevelDigest || rec.Reason != "says soon" {
		t.Errorf("link and fact changed: item %+v\nrecord %+v", it, rec)
	}
	if _, ok := w.Flavour.DeadlineOf(it); !ok {
		t.Error("the new fact did not reach the item")
	}
	// The same post again is not levelled at all.
	w.poll(p)
	if it := w.item("a"); it.Level != core.LevelDigest || len(w.sent.alerts) != 0 {
		t.Errorf("unchanged post: %s, sent %d", it.Level, len(w.sent.alerts))
	}
	// The text changed: levelled by the new rules.
	en.Text = "More"
	p.set(en)
	w.poll(p)
	if it := w.item("a"); it.Level != core.LevelAlert || it.Reason != "edited post: new rules" || len(w.sent.alerts) != 1 {
		t.Errorf("text changed: %s %q", it.Level, it.Reason)
	}
}

// Without a search AsRated an edit that raises an item is news too, with
// that search's reason.
func TestEditedPostFoundBySearch(t *testing.T) {
	w := newWorld(t, kittest.Flavour())
	w.save(core.Search{Name: "Jazz", Words: []string{"jazz"}, Notify: core.NotifySummary})
	p := newPosts(t, 0)
	w.poll(p)
	p.set(entry("a", "A gig"))
	w.poll(p)
	p.set(entry("a", "A jazz gig"))
	w.poll(p)
	if it := w.item("a"); it.Level != core.LevelDigest || it.Reason != "Jazz: title says “jazz”" || !it.SeenAt.Equal(w.at) {
		t.Errorf("%s %q seen %s, want now", it.Level, it.Reason, it.SeenAt)
	}
}

// An edit of a post that was merged into another item changes its record
// and never the level.
func TestEditedMergedPost(t *testing.T) {
	for _, keyed := range []bool{false, true} {
		f := kittest.Flavour()
		f.Keyed = keyed
		w := newWorld(t, f, watch)
		p := newPosts(t, 0)
		w.poll(p, rated(kittest.Board, entry("a", "The matter", "K-1"), core.LevelDrop))
		en := entry("b", "Same matter", "K-1")
		p.set(en)
		w.poll(p)
		before := w.item("a")
		if w.count() != 1 || len(before.Also) != 1 {
			t.Fatalf("keyed %v: not merged: %+v", keyed, before)
		}
		en.Title = "Same matter, urgent"
		p.set(en)
		w.poll(p)
		if rec, err := w.Store.Record(p.key, "b", "gigs"); err != nil || rec.Title != en.Title {
			t.Errorf("keyed %v: record %+v, %v", keyed, rec, err)
		}
		after := w.item("a")
		if after.Level != core.LevelDrop || after.Title != "The matter" || after.URL != before.URL || !after.SeenAt.Equal(before.SeenAt) || !reflect.DeepEqual(after.Also, before.Also) {
			t.Errorf("keyed %v: item changed:\n%+v\n%+v", keyed, before, after)
		}
	}
}

// Rule 4: grouping goes by the rating, for every product, and a grouped
// post is a report without a record.
func TestGroup(t *testing.T) {
	w := newWorld(t, nil, watch)
	p := newPosts(t, 72*time.Hour)
	w.poll(p)
	a, b := entry("a", "urgent one"), entry("b", "urgent two")
	p.set(a)
	w.poll(p)
	p.set(b, a)
	w.poll(p)
	it := w.item("a")
	if w.count() != 1 || len(it.Also) != 1 || it.Also[0].Title != "urgent two" || !it.AlertAt.Equal(w.at) || it.Reason != "says urgent" {
		t.Errorf("item %+v", it)
	}
	if recs, _ := w.Store.Records(it.ID); len(recs) != 1 {
		t.Errorf("%d records, want only the item's own", len(recs))
	}
	if len(w.sent.alerts) != 2 || w.sent.alerts[1].SentAt.IsZero() {
		t.Errorf("sent %+v, want the alert and an update", w.sent.alerts)
	}
	w.poll(p)
	if w.count() != 1 || len(w.item("a").Also) != 1 {
		t.Error("the grouped post came back")
	}
}

// Rule 5: with Keyed an entry goes to the oldest item that shares a key,
// also when its own record sits in another item.
func TestKeyed(t *testing.T) {
	merged := 0
	run := func(keyed bool) *world {
		f := kittest.Flavour()
		f.Keyed = keyed
		w := newWorld(t, f, watch)
		merged = 0
		w.Merge = func(it *core.Item, en core.Entry) string { merged++; return "" }
		w.poll(rated(kittest.Hall, entry("old", "Old", "K-1"), core.LevelDrop))
		w.poll(rated(kittest.Board, entry("b", "Other", "K-2"), core.LevelDrop))
		// The board now says that its matter is K-1 too.
		w.poll(rated(kittest.Board, entry("b", "Other, linked", "K-2", "K-1"), core.LevelDigest))
		return w
	}
	w := run(true)
	old, b := w.item("old"), w.item("b")
	if old.Level != core.LevelDigest || !slices.Equal(old.Keys, []string{"K-1", "K-2"}) || len(old.Also) != 1 || merged != 1 {
		t.Errorf("oldest item: %+v, merged %d", old, merged)
	}
	if b.Level != core.LevelDrop || b.Title != "Other" || !slices.Equal(b.Keys, []string{"K-2"}) {
		t.Errorf("the record's item changed: %+v", b)
	}
	if rec, _ := w.Store.Record(kittest.Board, "b", "gigs"); rec.ItemID != b.ID || rec.Title != "Other, linked" {
		t.Errorf("record %+v, want it updated in item %d", rec, b.ID)
	}
	// Its own item when nothing older shares a key.
	w.poll(rated(kittest.Board, entry("b", "Other, alone", "K-3"), core.LevelAlert))
	if b := w.item("b"); b.Level != core.LevelAlert || b.Title != "Other, alone" {
		t.Errorf("own item: %+v", b)
	}

	w = run(false)
	if old, b := w.item("old"), w.item("b"); old.Level != core.LevelDrop || b.Level != core.LevelDigest || b.Title != "Other, linked" {
		t.Errorf("without Keyed: old %+v\nb %+v", old, b)
	}
}

// With Keyed an entry does not join an item it was split from, and an
// edited post brings neither keys nor a merge.
func TestKeyedSplitAndEdit(t *testing.T) {
	f := kittest.Flavour()
	f.Keyed = true
	w := newWorld(t, f, watch)
	w.poll(rated(kittest.Hall, entry("a", "A", "K-1"), core.LevelDrop))
	w.poll(rated(kittest.Board, entry("b", "B", "K-1"), core.LevelDrop))
	if ids, err := engine.Split(w.Store, f, w.item("a").ID, w.at); err != nil || len(ids) != 2 {
		t.Fatal(ids, err)
	}
	w.poll(rated(kittest.Board, entry("c", "C", "K-1"), core.LevelDigest))
	if a, b := w.item("a"), w.item("b"); a.Level != core.LevelDrop || b.Level != core.LevelDigest || w.count() != 2 {
		t.Errorf("a %s, b %s, %d items", a.Level, b.Level, w.count())
	}

	merges := 0
	w.Merge = func(*core.Item, core.Entry) string { merges++; return "again" }
	p := newPosts(t, 0)
	w.poll(p)
	p.set(entry("p", "Post", "K-9"))
	w.poll(p)
	p.set(entry("p", "Post, edited", "K-9", "K-10"))
	w.poll(p)
	if it := w.item("p"); !slices.Equal(it.Keys, []string{"K-9"}) || merges != 0 || it.Level != core.LevelDrop {
		t.Errorf("edited post: keys %v, %d merges, %s", it.Keys, merges, it.Level)
	}
}

// Rule 6: an item without records keeps what it holds.
func TestItemWithoutRecords(t *testing.T) {
	f := kittest.Flavour()
	st := open(t)
	en := entry("a", "Jazz", "K-1")
	en.Lang = "de"
	core.SetFact(&en, "deadline", core.Date{At: now.AddDate(0, 0, 9)})
	it := core.Item{SourceKey: kittest.Board, SubjectID: "gigs", Entry: en, Level: core.LevelDigest, SeenAt: now}
	if err := st.InsertItem(&it); err != nil {
		t.Fatal(err)
	}
	hall, err := st.EnsureEntity(core.Org{Role: "venue", Name: "Example Hall"}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SetItemEntities(it.ID, []core.ItemEntity{{ItemID: it.ID, EntityID: hall, Role: "venue"}}); err != nil {
		t.Fatal(err)
	}
	s := core.Search{Name: "Hall", Orgs: []string{"example"}, NoAmount: true}
	if err := st.SaveSearch(&s, now); err != nil {
		t.Fatal(err)
	}
	f.Upgrade = func(it *core.Item, recs []core.Record) bool { it.Title += "!"; return true }
	if err := engine.Upgrade(st, f, now); err != nil {
		t.Fatal(err)
	}
	got, _ := st.Item(it.ID)
	ents, _ := st.ItemEntities(it.ID)
	if _, ok := f.DeadlineOf(*got); !ok || got.Title != "Jazz!" || got.Lang != "de" || !slices.Equal(got.Keys, []string{"K-1"}) || len(ents) != 1 {
		t.Errorf("item %+v, entities %+v", got, ents)
	}
	if m, _ := st.Matches(it.ID); len(m) != 1 || m[0].SearchID != s.ID {
		t.Errorf("matches %+v", m)
	}
}

// Upgrade runs once per version, keeps what was told, and keeps keys that
// no record has.
func TestUpgradeVersions(t *testing.T) {
	st := open(t)
	f := kittest.Flavour()
	poll(t, st, f, now, rated(kittest.Board, entry("a", "Venue: Jazz", "K-1"), core.LevelDigest))
	items, _ := st.Items(store.ItemFilter{MinLevel: core.LevelDrop})
	it := items[0]
	it.Keys = append(it.Keys, "K-ITEM")
	it.Level, it.Reason, it.AlertAt, it.SentAt = core.LevelAlert, "why", now, now
	if err := st.UpdateItem(&it); err != nil {
		t.Fatal(err)
	}
	calls := 0
	f.Upgrade = func(it *core.Item, recs []core.Record) bool {
		calls++
		it.Title = strings.TrimPrefix(it.Title, "Venue: ")
		it.Level, it.SeenAt, it.Reason = core.LevelDrop, time.Time{}, ""
		for i := range recs {
			recs[i].Title = it.Title
			recs[i].Orgs = []core.Org{{Role: "venue", Name: "Venue"}}
			core.SetFact(&recs[i].Entry, "deadline", core.Date{At: now.AddDate(0, 0, 9)})
		}
		return true
	}
	upgrade := func(want int) {
		t.Helper()
		if err := engine.Upgrade(st, f, now); err != nil {
			t.Fatal(err)
		}
		if calls != want {
			t.Errorf("version %d: %d calls, want %d", f.UpgradeVersion, calls, want)
		}
	}
	upgrade(1)
	upgrade(1)
	got, _ := st.Item(it.ID)
	recs, _ := st.Records(it.ID)
	ents, _ := st.ItemEntities(it.ID)
	if _, ok := f.DeadlineOf(*got); !ok || got.Title != "Jazz" || recs[0].Title != "Jazz" || len(ents) != 1 {
		t.Errorf("item %+v\nrecords %+v\nentities %+v", got, recs, ents)
	}
	if got.Level != core.LevelAlert || got.Reason != "why" || !got.SeenAt.Equal(it.SeenAt) || !got.AlertAt.Equal(now) || !got.SentAt.Equal(now) || !slices.Equal(got.Keys, []string{"K-1", "K-ITEM"}) {
		t.Errorf("level, times or keys changed: %+v", got)
	}
	f.UpgradeVersion = 1
	upgrade(1)
	f.UpgradeVersion = 2
	upgrade(2)
	// A time is what engines before versions stored: version 1.
	if err := st.SetMeta("flavour-upgrade", "2026-12-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	upgrade(3)
	f.UpgradeVersion = 1
	upgrade(3)
}

func TestSyncSearches(t *testing.T) {
	f := kittest.Flavour()
	w := newWorld(t, f, watch)
	mine := w.save(core.Search{Name: "Mine", Words: []string{"folk"}, Notify: core.NotifyNever})
	p := rated(kittest.Board, entry("a", "Folk"), core.LevelDrop)
	managed := func() []core.Search {
		t.Helper()
		all, err := w.Store.Searches()
		if err != nil {
			t.Fatal(err)
		}
		if len(all) == 0 || all[0].ID != mine || all[0].Name != "Mine" || !all[0].UpdatedAt.Equal(now) {
			t.Errorf("the user's search changed: %+v", all)
		}
		return slices.DeleteFunc(all, func(s core.Search) bool { return s.Managed == "" })
	}

	w.poll(p) // added
	first := managed()
	if len(first) != 1 || first[0].Managed != watch.Managed || !first[0].AsRated || !slices.Equal(first[0].Subjects, []string{"gigs"}) {
		t.Fatalf("added: %+v", first)
	}
	before := w.item("a")
	w.poll() // the same: not written again
	if got := managed(); !reflect.DeepEqual(got, first) {
		t.Errorf("unchanged: %+v, want %+v", got, first)
	}
	// Changed: updated and rematched, no level changed and nothing sent.
	renamed := watch
	renamed.Name, renamed.Not = "Concerts", []string{"folk"}
	w.plan.Searches = []core.Search{renamed}
	idle := &fake{}
	w.poll(idle)
	if got := managed(); len(got) != 1 || got[0].ID != first[0].ID || got[0].Name != "Concerts" || !got[0].UpdatedAt.Equal(w.at) {
		t.Errorf("changed: %+v", got)
	}
	if it := w.item("a"); len(it.Matches) != 1 || it.Matches[0].SearchID != mine || it.Level != before.Level || !it.SeenAt.Equal(before.SeenAt) || !it.AlertAt.IsZero() || len(w.sent.alerts) != 0 {
		t.Errorf("after the change: %+v", it)
	}
	// Gone, but the list is incomplete: kept.
	w.plan.Searches, w.err = nil, engine.ErrWatchListIncomplete
	w.poll()
	if got := managed(); len(got) != 1 {
		t.Errorf("incomplete list: %+v", got)
	}
	// An empty plan touches nothing.
	w.err = nil
	w.plan.Pollers = nil
	w.poll()
	if got := managed(); len(got) != 1 {
		t.Errorf("empty plan: %+v", got)
	}
	// Gone, and added again at once.
	w.poll(idle)
	if got := managed(); len(got) != 0 {
		t.Errorf("gone: %+v", got)
	}
	w.plan.Searches = []core.Search{watch}
	w.poll()
	got := managed()
	if len(got) != 1 {
		t.Fatalf("again: %+v", got)
	}
	// Rematched: the item is there with the drops, though its rating did not find it.
	if n, err := w.Store.Count(store.ItemFilter{MinLevel: core.LevelDrop, SearchID: got[0].ID, RatedDrops: true}); err != nil || n != 1 {
		t.Errorf("again: %d items, %v", n, err)
	}
	// Mistakes of the app stop the poll.
	for _, bad := range [][]core.Search{{{Name: "No key"}}, {watch, watch}} {
		w.plan.Searches = bad
		if err := w.Poll(context.Background()); err == nil {
			t.Errorf("no error for %+v", bad)
		}
	}
}

// A search for one subject is matched over its items only, and SourceOf maps
// record keys to the polled source.
func TestSubjectsAndSourceOf(t *testing.T) {
	f := kittest.Flavour()
	f.SourceOf = func(key string) string {
		if strings.HasPrefix(key, "api:board:") {
			return "api:board"
		}
		return ""
	}
	w := newWorld(t, f)
	bySource := w.save(core.Search{Name: "Board", Sources: []string{"api:board"}})
	bySubject := w.save(core.Search{Name: "Others", Subjects: []string{"other"}})
	w.poll(&fake{posts: []post{{"api:board:one", entry("a", "A"), core.LevelDrop}, {kittest.Hall, entry("b", "B"), core.LevelDrop}}})
	for range 2 {
		if a, b := w.item("a"), w.item("b"); len(a.Matches) != 1 || a.Matches[0].SearchID != bySource || len(b.Matches) != 0 {
			t.Errorf("a %+v, b %+v", a.Matches, b.Matches)
		}
		for id, want := range map[int64]int{bySource: 1, bySubject: 0} {
			if n, err := engine.Rematch(w.Store, f, id, w.at); err != nil || n != want {
				t.Errorf("Rematch(%d) = %d, %v; want %d", id, n, err, want)
			}
		}
	}
}

// Rule 8.
func TestWarnsWithoutSearch(t *testing.T) {
	w := newWorld(t, nil)
	var log bytes.Buffer
	w.Log = slog.New(slog.NewTextHandler(&log, nil))
	w.poll(&fake{})
	if !strings.Contains(log.String(), "level=WARN msg=\"no active search") {
		t.Errorf("no warning: %s", log.String())
	}
	log.Reset()
	w.plan.Searches = []core.Search{watch}
	w.poll()
	if strings.Contains(log.String(), "no active search") {
		t.Errorf("warned with a search: %s", log.String())
	}
}

// A nil Level rates every entry alert, so "now" works without ratings.
func TestNilLevel(t *testing.T) {
	w := newWorld(t, nil)
	w.save(core.Search{Name: "Jazz", Words: []string{"jazz"}, Notify: core.NotifyNow})
	p := newPosts(t, 0)
	p.Level = nil
	w.poll(p)
	p.set(entry("a", "Jazz"), entry("b", "Folk"))
	w.poll(p)
	if a, b := w.item("a"), w.item("b"); a.Level != core.LevelAlert || b.Level != core.LevelDrop {
		t.Errorf("a %s, b %s", a.Level, b.Level)
	}
	res := engine.Check(t.Context(), w.Client, p.Subjects[0], nil)
	if len(res) != 1 || len(res[0].Levels) != 2 || res[0].Levels[0] != core.LevelAlert {
		t.Errorf("Check = %+v", res)
	}
}

// Rule 7: a poll by hand, or a restart, does not put off a regular poll of
// Serve; the polls between regular ones leave a source without its own
// interval alone.
func TestRegularPolls(t *testing.T) {
	w := newWorld(t, nil, watch)
	f := &fake{posts: []post{{kittest.Board, entry("a", "A"), core.LevelDrop}, {kittest.Hall, entry("b", "B"), core.LevelDrop}}}
	w.poll(f) // by hand
	f.read = nil
	polled := make(chan []string)
	ctx, cancel := context.WithCancel(t.Context())
	w.plan.Pollers = []engine.Poller{f, afterPoll(func() { polled <- f.read; f.read = nil })}
	w.at = w.at.Add(time.Minute)
	done := make(chan error)
	go func() { done <- w.Serve(ctx, time.Hour, "off", "") }()
	next := func() []string {
		select {
		case got := <-polled:
			return got
		case <-time.After(5 * time.Second):
			t.Fatal("no poll")
			return nil
		}
	}
	if got := next(); len(got) != 2 {
		t.Errorf("first poll after a restart read %v, want both", got)
	}
	if err := w.ReadNow(kittest.Board); err != nil {
		t.Fatal(err)
	}
	if got := next(); !slices.Equal(got, []string{kittest.Board}) {
		t.Errorf("read now read %v, want only the board", got)
	}
	cancel()
	if err := <-done; err != nil && !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}

// afterPoll is a poller without sources that calls the func.
type afterPoll func()

func (afterPoll) Keys() (polled, others []string) { return nil, nil }
func (f afterPoll) Poll(context.Context, *engine.Run) error {
	f()
	return nil
}
