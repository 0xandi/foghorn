package store_test

import (
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/internal/kittest"
	"github.com/0xandi/foghorn/kit/store"
)

var now = time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)

func seeded(t *testing.T) (*store.Store, kittest.Fixture) {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "kit.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st, kittest.Seed(t, st, now)
}

func ids(items []core.Item) []int64 {
	var out []int64
	for _, it := range items {
		out = append(out, it.ID)
	}
	return out
}

func TestSeedFilters(t *testing.T) {
	st, fx := seeded(t)
	today := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	open := store.ItemFilter{MinLevel: core.LevelDrop, DeadlineKey: "deadline", Open: true, Now: now, Today: today}
	tests := []struct {
		name string
		f    store.ItemFilter
		want []string // item names, in order; nil: only the count matters
		n    int
	}{
		{"open", open, nil, 9},
		{"jazz, closing first", with(open, func(f *store.ItemFilter) { f.SearchID, f.Order = fx.Searches["Jazz nights"], "closing" }),
			[]string{"quartet", "harbour", "sessions"}, 3},
		{"any search", with(open, func(f *store.ItemFilter) { f.SearchID = store.AnySearch }), nil, 7}, // a paused search counts
		{"favourites open", with(open, func(f *store.ItemFilter) { f.Favourite = true; f.Order = "closing" }), []string{"quartet", "residency"}, 2},
		{"favourites closed", store.ItemFilter{MinLevel: core.LevelDrop, Favourite: true, DeadlineKey: "deadline", Closed: true,
			ClosedFrom: today.AddDate(0, 0, -30), Now: now, Today: today, Order: "latest"}, []string{"brunch"}, 1},
		{"not judged", with(open, func(f *store.ItemFilter) { f.Verdict = "none" }), nil, 7},
		{"residencies", with(open, func(f *store.ItemFilter) { f.Kind = "residency" }), []string{"residency"}, 1},
		{"query in an organisation", with(open, func(f *store.ItemFilter) { f.Query = "blue note" }), []string{"quartet"}, 1},
		{"query in a title", with(open, func(f *store.ItemFilter) { f.Query = "ORCHESTER" }), []string{"orchestra"}, 1},
		{"amount", with(open, func(f *store.ItemFilter) {
			f.Order, f.AmountKey, f.AmountCurrency = "amount", "fee", "EUR"
			f.Limit = 3
		}),
			[]string{"harbour", "orchestra", "sessions"}, 3},
	}
	names := map[int64]string{}
	for name, id := range fx.Items {
		names[id] = name
	}
	for _, tt := range tests {
		items, err := st.Items(tt.f)
		if err != nil {
			t.Errorf("%s: %v", tt.name, err)
			continue
		}
		var got []string
		for _, id := range ids(items) {
			got = append(got, names[id])
		}
		if len(items) != tt.n || tt.want != nil && !slices.Equal(got, tt.want) {
			t.Errorf("%s: %v, want %d %v", tt.name, got, tt.n, tt.want)
		}
		if n, err := st.Count(tt.f); err != nil || tt.f.Limit == 0 && n != tt.n {
			t.Errorf("%s: Count = %d, %v", tt.name, n, err)
		}
	}
}

func with(f store.ItemFilter, change func(*store.ItemFilter)) store.ItemFilter {
	change(&f)
	return f
}

// An item matched only by searches that never tell stays at level drop, and
// still shows on Results, which reads every level.
func TestNeverSearchShowsAtDrop(t *testing.T) {
	st, fx := seeded(t)
	never := core.Search{Name: "Orchestras", Words: []string{"orchesterreise"}, NoAmount: true, Notify: core.NotifyNever}
	if err := st.SaveSearch(&never, now); err != nil {
		t.Fatal(err)
	}
	id := fx.Items["orchestra"]
	it, err := st.Item(id)
	if err != nil {
		t.Fatal(err)
	}
	it.Level = core.LevelDrop
	if err := st.UpdateItem(it); err != nil {
		t.Fatal(err)
	}
	if err := st.SetItemMatches(id, []int64{never.ID}, map[int64]core.Hit{never.ID: {Where: core.HitTitle, Word: "orchesterreise"}}, now); err != nil {
		t.Fatal(err)
	}
	if items, _ := st.Items(store.ItemFilter{SearchID: never.ID}); len(items) != 0 {
		t.Errorf("default MinLevel (digest) shows %v", ids(items))
	}
	items, err := st.Items(store.ItemFilter{SearchID: never.ID, MinLevel: core.LevelDrop, WithMatches: true})
	if err != nil || len(items) != 1 || items[0].ID != id || len(items[0].Matches) != 1 || items[0].Matches[0].Search != "Orchestras" {
		t.Errorf("MinLevel drop = %+v, %v", items, err)
	}
}

func TestSeedCounts(t *testing.T) {
	st, fx := seeded(t)
	today := time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)
	counts, err := st.SearchCounts("deadline", now, today)
	if err != nil {
		t.Fatal(err)
	}
	if c := counts[fx.Searches["Jazz nights"]]; c.Open != 3 || c.Month != 4 || c.New != 1 {
		t.Errorf("Jazz nights counts %+v", c)
	}
	tot, err := st.Totals(now.Add(-30 * 24 * time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if tot.Delivered != 10 || tot.Judged != 2 {
		t.Errorf("totals %+v", tot)
	}
	src, err := st.SourceCounts(now.Add(-7*24*time.Hour), func(key string) string { return key })
	if err != nil {
		t.Fatal(err)
	}
	if src[kittest.Hall].Delivered != 3 || src[kittest.Board].Delivered != 7 {
		t.Errorf("source counts %+v", src)
	}
	places, err := st.PlaceCounts("city", 2)
	if err != nil || !slices.Equal(places, []string{"DEU", "ESP"}) {
		t.Errorf("places %v, %v", places, err)
	}
	ents, err := st.Entities(store.EntityFilter{})
	if err != nil || len(ents) != 7 {
		t.Errorf("entities %d, %v", len(ents), err)
	}
}
