package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

var t0 = time.Date(2026, 10, 21, 10, 0, 0, 0, time.UTC)

// fullItem sets every field of core.Item except ID.
func fullItem() core.Item {
	return core.Item{
		SourceKey:   "rss:railway:https://blog.railway.com/rss.xml",
		SubjectID:   "railway",
		SubjectName: "Railway",
		Entry: core.Entry{
			GUID:      "post-1",
			Title:     "Security incident",
			URL:       "https://blog.railway.com/p/incident",
			Text:      "We detected unauthorized access.",
			Published: time.Date(2026, 10, 21, 9, 30, 0, 123456789, time.UTC),
			Keys:      []string{"CVE-2026-0001", "GHSA-aaaa-bbbb-cccc"},
			Extra:     json.RawMessage(`{"severity":"CRITICAL","kev":true}`),
		},
		Level:   core.LevelAlert,
		SeenAt:  t0.Add(5),
		AlertAt: t0.Add(6),
		SentAt:  t0.Add(8),
		Verdict: core.VerdictRelevant,
		Reason:  `title says "security incident"`,
		Also:    []core.Report{{Source: "kev", Title: "Railway CLI flaw", URL: "https://www.cisa.gov/kev", SeenAt: t0.Add(7)}},
	}
}

// add inserts a small item and returns it with its ID set.
func add(t *testing.T, s *Store, tech, guid string, level core.Level, seen time.Time, keys ...string) core.Item {
	t.Helper()
	it := core.Item{SourceKey: "src", SubjectID: tech, Entry: core.Entry{GUID: guid, Keys: keys}, Level: level, SeenAt: seen}
	if err := s.InsertItem(&it); err != nil {
		t.Fatal(err)
	}
	return it
}

func ids(items []core.Item) []int64 {
	var out []int64
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

func TestInsertItemRoundTrip(t *testing.T) {
	s := newStore(t)
	want := fullItem()
	if err := s.InsertItem(&want); err != nil {
		t.Fatal(err)
	}
	if want.ID == 0 {
		t.Fatal("InsertItem did not set ID")
	}

	got, err := s.Item(want.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("Item:\n got %+v\nwant %+v", *got, want)
	}

	got, err = s.ItemByGUID(want.SourceKey, want.GUID, want.SubjectID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("ItemByGUID:\n got %+v\nwant %+v", *got, want)
	}

	// An item with only the required fields keeps its zero values.
	bare := core.Item{SourceKey: "src", SubjectID: "x", Entry: core.Entry{GUID: "g"}, SeenAt: t0}
	if err := s.InsertItem(&bare); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Item(bare.ID); !reflect.DeepEqual(*got, bare) {
		t.Errorf("minimal item:\n got %+v\nwant %+v", *got, bare)
	}
}

func TestInsertItemDuplicate(t *testing.T) {
	s := newStore(t)
	it := fullItem()
	if err := s.InsertItem(&it); err != nil {
		t.Fatal(err)
	}
	dup := fullItem()
	if err := s.InsertItem(&dup); err == nil {
		t.Error("duplicate insert: want an error")
	}
	if dup.ID != 0 {
		t.Errorf("duplicate insert set ID %d", dup.ID)
	}

	// The same entry for another technology is a separate item.
	other := fullItem()
	other.SubjectID = "cloudflare"
	if err := s.InsertItem(&other); err != nil {
		t.Fatal(err)
	}
	if other.ID == it.ID {
		t.Error("other technology reused the item ID")
	}
}

func TestInsertItemDefaultsSeenAt(t *testing.T) {
	s := newStore(t)
	before := time.Now()
	it := core.Item{SourceKey: "src", SubjectID: "x", Entry: core.Entry{GUID: "g"}, Level: core.LevelDigest}
	if err := s.InsertItem(&it); err != nil {
		t.Fatal(err)
	}
	got, _ := s.Item(it.ID)
	if got.SeenAt.Before(before.Add(-time.Second)) || !got.SeenAt.Equal(it.SeenAt) {
		t.Errorf("SeenAt = %v, want about %v", got.SeenAt, before)
	}
}

func TestUpdateItem(t *testing.T) {
	s := newStore(t)
	orig := fullItem()
	if err := s.InsertItem(&orig); err != nil {
		t.Fatal(err)
	}

	upd := orig
	upd.Title, upd.URL, upd.Text = "New title", "https://example.org/new", "new text"
	upd.Published = time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC)
	upd.Keys = []string{"CVE-2026-0002"}
	upd.Extra = json.RawMessage(`{"severity":"HIGH"}`)
	upd.Level, upd.SentAt = core.LevelDigest, time.Time{}
	upd.SeenAt, upd.AlertAt = t0.Add(time.Hour), t0.Add(2*time.Hour)
	upd.Reason, upd.Also = "severity HIGH", append(upd.Also, core.Report{Source: "osv:npm:x", Title: "GHSA", SeenAt: t0})
	// Fields that UpdateItem must not touch. The verdict is the user's: a
	// mark made while the engine held a copy of the item must survive.
	upd.SourceKey, upd.SubjectID, upd.SubjectName, upd.GUID = "other", "other", "Other", "other"
	upd.Verdict = core.VerdictIrrelevant
	upd.Favourite = true
	upd.Kind, upd.Form, upd.Stage, upd.Lang = "k", "f", "s", "de"
	if err := s.UpdateItem(&upd); err != nil {
		t.Fatal(err)
	}

	want := upd
	want.SourceKey, want.SubjectID, want.SubjectName, want.GUID = orig.SourceKey, orig.SubjectID, orig.SubjectName, orig.GUID
	want.Verdict, want.Favourite = orig.Verdict, orig.Favourite
	got, err := s.Item(orig.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*got, want) {
		t.Errorf("after update:\n got %+v\nwant %+v", *got, want)
	}

	// Keys were replaced, not added to.
	if _, err := s.ItemByKeys(orig.SubjectID, []string{"CVE-2026-0001"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("old key still found: %v", err)
	}
	if it, err := s.ItemByKeys(orig.SubjectID, []string{"cve-2026-0002"}); err != nil || it.ID != orig.ID {
		t.Errorf("new key: %v, %v", it, err)
	}

	missing := fullItem()
	missing.ID = 999
	if err := s.UpdateItem(&missing); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown id: err = %v, want ErrNotFound", err)
	}
}

func TestItemNotFound(t *testing.T) {
	s := newStore(t)
	if _, err := s.Item(42); !errors.Is(err, ErrNotFound) {
		t.Errorf("Item: %v", err)
	}
	if _, err := s.ItemByGUID("src", "g", "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("ItemByGUID: %v", err)
	}
}

func TestRecentAlert(t *testing.T) {
	s := newStore(t)
	insert := func(src, tech, guid string, level core.Level, seen time.Time) int64 {
		t.Helper()
		it := core.Item{SourceKey: src, SubjectID: tech, Entry: core.Entry{GUID: guid}, Level: level, SeenAt: seen}
		if err := s.InsertItem(&it); err != nil {
			t.Fatal(err)
		}
		return it.ID
	}
	insert("src", "x", "old", core.LevelAlert, t0)
	newest := insert("src", "x", "newest", core.LevelAlert, t0.Add(time.Hour))
	insert("src", "x", "digest", core.LevelDigest, t0.Add(2*time.Hour))
	insert("other", "x", "other-source", core.LevelAlert, t0.Add(3*time.Hour))
	insert("src", "y", "other-tech", core.LevelAlert, t0.Add(3*time.Hour))

	if got, err := s.RecentAlert("src", "x", t0.Add(-time.Hour)); err != nil || got.ID != newest {
		t.Errorf("RecentAlert = %+v, %v; want item %d", got, err, newest)
	}
	if _, err := s.RecentAlert("src", "x", t0.Add(time.Hour)); !errors.Is(err, ErrNotFound) {
		t.Errorf("since is exclusive: got %v, want ErrNotFound", err)
	}
}

func TestItemByKeys(t *testing.T) {
	s := newStore(t)
	first := add(t, s, "next", "a", core.LevelDigest, t0, "CVE-2026-1", "GHSA-1")
	add(t, s, "next", "b", core.LevelDigest, t0.Add(time.Hour), "CVE-2026-1")
	other := add(t, s, "django", "c", core.LevelDigest, t0, "CVE-2026-2")

	tests := []struct {
		name   string
		tech   string
		keys   []string
		wantID int64 // 0 = ErrNotFound
	}{
		{"exact", "next", []string{"CVE-2026-1"}, first.ID},
		{"case-insensitive", "next", []string{"ghsa-1"}, first.ID},
		{"any of several", "next", []string{"CVE-9", " cve-2026-1 "}, first.ID},
		{"other technology", "django", []string{"cve-2026-2"}, other.ID},
		{"key of another technology", "next", []string{"CVE-2026-2"}, 0},
		{"no match", "next", []string{"CVE-9"}, 0},
		{"no keys", "next", nil, 0},
		{"empty key", "next", []string{""}, 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.ItemByKeys(tt.tech, tt.keys)
			if tt.wantID == 0 {
				if !errors.Is(err, ErrNotFound) {
					t.Errorf("got %v, %v, want ErrNotFound", got, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.ID != tt.wantID {
				t.Errorf("got item %d, want %d", got.ID, tt.wantID)
			}
		})
	}
}

func TestItemsWithKey(t *testing.T) {
	s := newStore(t)
	a := add(t, s, "next", "a", core.LevelDigest, t0, "CVE-2026-1")
	add(t, s, "next", "b", core.LevelDigest, t0, "CVE-2026-2")
	c := add(t, s, "react", "c", core.LevelDrop, t0, "cve-2026-1", "CVE-2026-1") // keys differing in case only

	got, err := s.ItemsWithKey("Cve-2026-1")
	if err != nil {
		t.Fatal(err)
	}
	if want := []int64{a.ID, c.ID}; !reflect.DeepEqual(ids(got), want) {
		t.Errorf("ItemsWithKey = %v, want %v", ids(got), want)
	}
	if got, err := s.ItemsWithKey("CVE-9"); err != nil || len(got) != 0 {
		t.Errorf("unknown key = %v, %v", got, err)
	}
}

func TestItems(t *testing.T) {
	s := newStore(t)
	drop := add(t, s, "next", "drop", core.LevelDrop, t0)
	digest := add(t, s, "next", "digest", core.LevelDigest, t0.Add(1*time.Hour))
	alert := add(t, s, "railway", "alert", core.LevelAlert, t0.Add(2*time.Hour))
	// Inserted last but seen first: ordering follows SeenAt, not ID.
	early := add(t, s, "railway", "early", core.LevelAlert, t0.Add(-time.Hour))
	// Same SeenAt as alert, but a nanosecond later.
	late := add(t, s, "next", "late", core.LevelDigest, t0.Add(2*time.Hour+1))

	tests := []struct {
		name string
		f    ItemFilter
		want []int64
	}{
		{"default excludes drop", ItemFilter{}, []int64{late.ID, alert.ID, digest.ID, early.ID}},
		{"min drop includes all", ItemFilter{MinLevel: core.LevelDrop}, []int64{late.ID, alert.ID, digest.ID, drop.ID, early.ID}},
		{"min alert", ItemFilter{MinLevel: core.LevelAlert}, []int64{alert.ID, early.ID}},
		{"since is inclusive", ItemFilter{Since: t0.Add(time.Hour)}, []int64{late.ID, alert.ID, digest.ID}},
		{"until is exclusive", ItemFilter{Until: t0.Add(2 * time.Hour), MinLevel: core.LevelDrop}, []int64{digest.ID, drop.ID, early.ID}},
		{"since and until", ItemFilter{Since: t0, Until: t0.Add(2*time.Hour + 1), MinLevel: core.LevelDrop}, []int64{alert.ID, digest.ID, drop.ID}},
		{"since in another zone", ItemFilter{Since: t0.Add(time.Hour).In(time.FixedZone("X", -5*3600))}, []int64{late.ID, alert.ID, digest.ID}},
		{"technology", ItemFilter{SubjectID: "railway"}, []int64{alert.ID, early.ID}},
		{"exact level", ItemFilter{Level: core.LevelDigest}, []int64{late.ID, digest.ID}},
		{"exact level drop", ItemFilter{Level: core.LevelDrop}, []int64{drop.ID}},
		{"limit", ItemFilter{Limit: 2}, []int64{late.ID, alert.ID}},
		{"no match", ItemFilter{SubjectID: "nope"}, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := s.Items(tt.f)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(ids(got), tt.want) {
				t.Errorf("got %v, want %v", ids(got), tt.want)
			}
		})
	}
}

func TestItemsReplayOrder(t *testing.T) {
	s := newStore(t)
	// A replay stores many items at one SeenAt: the newest news comes first.
	insert := func(guid string, published time.Time) int64 {
		t.Helper()
		it := core.Item{SourceKey: "src", SubjectID: "x", Entry: core.Entry{GUID: guid, Published: published}, Level: core.LevelDigest, SeenAt: t0}
		if err := s.InsertItem(&it); err != nil {
			t.Fatal(err)
		}
		return it.ID
	}
	hour := insert("hour", t0.Add(-time.Hour))
	twoDays := insert("two-days", t0.Add(-48*time.Hour))
	minute := insert("minute", t0.Add(-time.Minute))
	unknown := insert("unknown", time.Time{})
	hourToo := insert("hour-too", t0.Add(-time.Hour))
	got, err := s.Items(ItemFilter{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []int64{minute, hourToo, hour, twoDays, unknown}; !reflect.DeepEqual(ids(got), want) {
		t.Errorf("order = %v, want %v", ids(got), want)
	}
}

func TestUnsentAlerts(t *testing.T) {
	s := newStore(t)
	insert := func(guid string, level core.Level, alertAt, sentAt time.Time) int64 {
		t.Helper()
		it := core.Item{SourceKey: "src", SubjectID: "x", Entry: core.Entry{GUID: guid}, Level: level, SeenAt: t0,
			AlertAt: alertAt, SentAt: sentAt}
		if err := s.InsertItem(&it); err != nil {
			t.Fatal(err)
		}
		return it.ID
	}
	later := insert("later", core.LevelAlert, t0.Add(2*time.Hour), time.Time{})
	insert("sent", core.LevelAlert, t0.Add(time.Hour), t0.Add(time.Hour))
	update := insert("update", core.LevelAlert, t0.Add(3*time.Hour), t0.Add(time.Hour)) // sent before, not since
	insert("too-old", core.LevelAlert, t0.Add(-time.Minute), time.Time{})
	insert("digest", core.LevelDigest, time.Time{}, time.Time{})
	insert("never-alert-at", core.LevelAlert, time.Time{}, time.Time{})
	first := insert("first", core.LevelAlert, t0, time.Time{})
	got, err := s.UnsentAlerts(t0)
	if err != nil {
		t.Fatal(err)
	}
	if want := []int64{first, later, update}; !reflect.DeepEqual(ids(got), want) {
		t.Errorf("UnsentAlerts = %v, want %v", ids(got), want)
	}
}

func TestCountItems(t *testing.T) {
	s := newStore(t)
	add(t, s, "x", "before", core.LevelDrop, t0.Add(-time.Second))
	add(t, s, "x", "first", core.LevelDrop, t0)
	add(t, s, "y", "inside", core.LevelDrop, t0.Add(time.Hour))
	add(t, s, "x", "digest", core.LevelDigest, t0.Add(time.Hour))
	add(t, s, "x", "at-until", core.LevelDrop, t0.Add(2*time.Hour))
	tests := []struct {
		level core.Level
		want  int
	}{
		{core.LevelDrop, 2},
		{core.LevelDigest, 1},
		{core.LevelAlert, 0},
	}
	for _, tt := range tests {
		got, err := s.CountItems(tt.level, t0, t0.Add(2*time.Hour))
		if err != nil || got != tt.want {
			t.Errorf("CountItems(%s) = %d, %v; want %d", tt.level, got, err, tt.want)
		}
	}
}

func TestSetVerdict(t *testing.T) {
	s := newStore(t)
	it := add(t, s, "next", "a", core.LevelDigest, t0)
	for _, v := range []string{core.VerdictIrrelevant, core.VerdictRelevant, ""} {
		if err := s.SetVerdict(it.ID, v); err != nil {
			t.Fatal(err)
		}
		if got, _ := s.Item(it.ID); got.Verdict != v {
			t.Errorf("Verdict = %q, want %q", got.Verdict, v)
		}
	}
	if err := s.SetVerdict(999, core.VerdictRelevant); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown id: %v", err)
	}
	if err := s.SetVerdict(it.ID, "maybe"); err == nil {
		t.Error("accepted unknown verdict")
	}
	// "" deletes the row; a verdict carries its time.
	var n int
	if err := s.pool.QueryRow("SELECT count(*) FROM verdicts").Scan(&n); err != nil || n != 0 {
		t.Errorf("verdict rows after clearing = %d, %v", n, err)
	}
	if err := s.SetVerdictAt(it.ID, core.VerdictRelevant, t0); err != nil {
		t.Fatal(err)
	}
	var at string
	if err := s.pool.QueryRow("SELECT at FROM verdicts WHERE item_id = ?", it.ID).Scan(&at); err != nil || at != formatTime(t0) {
		t.Errorf("verdict at = %q, %v", at, err)
	}
	if _, err := s.pool.Exec("INSERT INTO verdicts (item_id, verdict, at) VALUES (?, 'maybe', '')", it.ID+1); err == nil {
		t.Error("the table accepted an unknown verdict")
	}
}

func TestConcurrentUse(t *testing.T) {
	s := newStore(t)
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			for j := range 10 {
				guid := fmt.Sprintf("%d-%d", i, j)
				it := core.Item{SourceKey: "src", SubjectID: "x", Entry: core.Entry{GUID: guid, Keys: []string{"CVE-1"}}, Level: core.LevelDigest, SeenAt: t0}
				if err := s.InsertItem(&it); err != nil {
					t.Error(err)
				}
				if err := s.MarkSeen("src", core.Entry{GUID: guid}); err != nil {
					t.Error(err)
				}
				if _, err := s.Items(ItemFilter{Limit: 5}); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Wait()
	if got, _ := s.ItemsWithKey("CVE-1"); len(got) != 80 {
		t.Errorf("stored %d items, want 80", len(got))
	}
}

// Change works on the item as it is stored, so writers that hold an older
// copy lose nothing; SetSent writes only the time.
func TestChangeAndSetSent(t *testing.T) {
	s := newStore(t)
	it := add(t, s, "acme", "g", core.LevelAlert, t0)
	if err := s.Change(it.ID, func(it *core.Item) error {
		it.SetExtra(map[string]string{"note": "checked"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSent(it.ID, t0.Add(time.Hour)); err != nil { // the sender's copy has no note
		t.Fatal(err)
	}
	got, err := s.Item(it.ID)
	if err != nil || string(got.Extra) != `{"note":"checked"}` || !got.SentAt.Equal(t0.Add(time.Hour)) {
		t.Errorf("item = %+v, %v; want the note and the time", got, err)
	}

	boom := errors.New("boom")
	if err := s.Change(it.ID, func(it *core.Item) error { it.Title = "changed"; return boom }); err != boom {
		t.Errorf("err = %v, want fn's", err)
	}
	if got, _ := s.Item(it.ID); got.Title != "" {
		t.Error("a failed change was stored")
	}
	if err := s.Change(999, func(*core.Item) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Errorf("Change of an unknown id: %v", err)
	}
	if err := s.SetSent(999, t0); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetSent of an unknown id: %v", err)
	}
}
