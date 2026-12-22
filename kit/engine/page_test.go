package engine_test

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/internal/kittest"
	"github.com/0xandi/foghorn/kit/sources"
	"github.com/0xandi/foghorn/kit/store"
)

// A page source of an organisation: its links are records
// that carry the organisation, and an edited link changes its record.
func TestPageSourceFlavour(t *testing.T) {
	var mu sync.Mutex
	page := `<a href="/gigs/one">Folk evening</a>`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path == "/gigs/" {
			w.Write([]byte(page))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	setPage := func(s string) { mu.Lock(); page = s; mu.Unlock() }

	st, err := store.Open(filepath.Join(t.TempDir(), "kit.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	f := kittest.Flavour()
	src := core.Source{Type: "page", Name: "Example Hall", Note: "Its own list", Scope: core.ScopeOrganisation, URL: srv.URL + "/gigs/"}
	feeds := &engine.Feeds{Subjects: []core.Subject{{ID: "gigs", Name: "Gigs", Sources: []core.Source{src}}},
		Level: func(core.Entry, core.Source, time.Time) (core.Level, string) { return core.LevelDigest, "listed" }}
	search := core.Search{Name: "Hall", Orgs: []string{"example hall"}, NoAmount: true, Notify: core.NotifySummary}
	if err := st.SaveSearch(&search, time.Now()); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	e := &engine.Engine{Store: st, Client: sources.NewClient(core.App{Command: "testapp"}), Notify: &quiet{}, Flavour: f,
		Load: func() (engine.Plan, error) { return engine.Plan{Pollers: []engine.Poller{feeds}}, nil }, Now: func() time.Time { return at }}
	pollAt := func(d time.Duration) {
		t.Helper()
		at = at.Add(d)
		if err := e.Poll(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	all := func() []core.Item {
		t.Helper()
		its, err := st.Items(store.ItemFilter{MinLevel: core.LevelDrop})
		if err != nil {
			t.Fatal(err)
		}
		return its
	}

	pollAt(0) // the first read records only
	if n := len(all()); n != 0 {
		t.Fatalf("first read stored %d items", n)
	}
	setPage(`<a href="/gigs/two">Jazz at the harbour</a> <a href="/gigs/one">Folk evening</a>`)
	pollAt(time.Hour)
	its := all()
	if len(its) != 1 || its[0].Title != "Jazz at the harbour" || its[0].Level != core.LevelDigest || its[0].Reason != "Hall: venue is example hall" {
		t.Fatalf("items: %+v", its)
	}
	ents, err := st.ItemEntities(its[0].ID)
	if err != nil || len(ents) != 1 || ents[0].Role != "venue" || ents[0].Name != "Example Hall" {
		t.Errorf("entities: %+v, %v", ents, err)
	}

	setPage(`<a href="/gigs/two">Jazz at the harbour, moved to May</a> <a href="/gigs/one">Folk evening</a>`)
	pollAt(time.Hour)
	its = all()
	recs, _ := st.Records(its[0].ID)
	if len(its) != 1 || its[0].Title != "Jazz at the harbour, moved to May" || len(recs) != 1 || recs[0].Title != its[0].Title || !recs[0].UpdatedAt.Equal(at) {
		t.Errorf("edited: %+v, records %+v", its, recs)
	}

	infos := feeds.Describe()
	want := core.SourceInfo{Key: src.Key("gigs"), Name: "Example Hall", Note: "Its own list", Arrival: core.ArrivalPage, Access: core.AccessOpen,
		Scope: core.ScopeOrganisation, Org: "Example Hall", Config: true}
	if len(infos) != 1 || infos[0] != want {
		t.Errorf("Describe = %+v, want %+v", infos, want)
	}
}
