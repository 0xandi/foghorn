package store

import (
	"bytes"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

// oldDB writes a database from the SQL in file and returns its path.
func oldDB(t *testing.T, file string) string {
	t.Helper()
	script, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "old.db")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(string(script)); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestMigrateFromSchema5(t *testing.T) {
	path := oldDB(t, "testdata/schema5.sql")
	for range 2 { // the second open changes nothing
		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		var version int
		if err := s.pool.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != 6 {
			t.Errorf("user_version = %d, %v", version, err)
		}
		searches, err := s.Searches()
		if err != nil || len(searches) != 1 || searches[0].Name != "Mine" || searches[0].Managed != "" || !searches[0].Paused || searches[0].Words[0] != "flaw" {
			t.Errorf("searches = %+v, %v", searches, err)
		}
		// Every item has the record of its own source, as the item now is.
		for id := int64(1); id <= 3; id++ {
			it, err := s.Item(id)
			if err != nil {
				t.Fatal(err)
			}
			recs, err := s.Records(id)
			if err != nil || len(recs) != 1 {
				t.Fatalf("item %d: records %+v, %v", id, recs, err)
			}
			r := recs[0]
			if r.SourceKey != it.SourceKey || r.GUID != it.GUID || r.SubjectID != it.SubjectID || r.Title != it.Title || r.URL != it.URL || r.Text != it.Text ||
				string(r.Extra) != string(it.Extra) || !reflect.DeepEqual(r.Keys, it.Keys) || r.Level != it.Level || r.Reason != it.Reason ||
				r.Kind != it.Kind || r.Lang != it.Lang || !r.SeenAt.Equal(it.SeenAt) {
				t.Errorf("item %d %+v\nrecord %+v", id, it, r)
			}
		}
		if it, _ := s.Item(1); it.Verdict != core.VerdictRelevant || it.SentAt.IsZero() || it.Title != "Data breach (edited)" {
			t.Errorf("item 1 = %+v", it)
		}
		s.Close()
	}
}

// Every older schema ends with the same tables and indexes as a new one.
func TestMigratedSchemaIsTheNewOne(t *testing.T) {
	shape := func(s *Store) string {
		var out string
		if err := s.pool.QueryRow(`SELECT group_concat(x, char(10)) FROM (
			SELECT m.name || ': ' || coalesce((SELECT group_concat(name, ' ') FROM (SELECT name FROM pragma_table_info(m.name) ORDER BY name)), '') AS x
			FROM sqlite_master m WHERE m.name NOT LIKE 'sqlite_%' ORDER BY m.name)`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	want := shape(newStore(t))
	file4 := filepath.Join(t.TempDir(), "schema4.sql")
	if err := os.WriteFile(file4, []byte(schema4), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"../../testdata/v0.1.0.sql", file4, "testdata/schema5.sql"} {
		s, err := Open(oldDB(t, file))
		if err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if got := shape(s); got != want {
			t.Errorf("%s:\n got %s\nwant %s", file, got, want)
		}
		sr := core.Search{Name: "Watch", Managed: "watch:acme", Subjects: []string{"acme"}, AsRated: true, NoAmount: true}
		if err := s.SaveManaged(&sr, time.Now()); err != nil {
			t.Errorf("%s: %v", file, err)
		}
		s.Close()
	}
}

func TestManagedSearches(t *testing.T) {
	s := newStore(t)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	sr := core.Search{Name: "Acme", Managed: "watch:acme", Subjects: []string{"acme"}, AsRated: true, NoAmount: true, Notify: core.NotifyNow}
	if err := s.SaveSearch(&sr, now); !errors.Is(err, ErrManaged) {
		t.Errorf("SaveSearch of a managed one: %v", err)
	}
	if err := s.SaveManaged(&sr, now); err != nil {
		t.Fatal(err)
	}
	got, err := s.Search(sr.ID)
	if err != nil || !reflect.DeepEqual(*got, sr) {
		t.Errorf("stored %+v, %v\nwant %+v", got, err, sr)
	}
	twin := core.Search{Name: "Twin", Managed: "watch:acme"}
	if err := s.SaveManaged(&twin, now); err == nil {
		t.Error("two searches with one key")
	}
	// The stored row decides, not what the caller says.
	forged := *got
	forged.Managed, forged.Name = "", "Mine now"
	for name, err := range map[string]error{"save": s.SaveSearch(&forged, now), "pause": s.PauseSearch(sr.ID, true, now), "delete": s.DeleteSearch(sr.ID, now)} {
		if !errors.Is(err, ErrManaged) {
			t.Errorf("%s: %v, want ErrManaged", name, err)
		}
	}
	if again, _ := s.Search(sr.ID); !reflect.DeepEqual(again, got) {
		t.Errorf("changed to %+v", again)
	}
	mine := core.Search{Name: "Mine", NoAmount: true}
	if err := s.SaveSearch(&mine, now); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteManaged(mine.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Search(mine.ID); err != nil {
		t.Errorf("DeleteManaged took the user's: %v", err)
	}
	if err := s.PauseSearch(99, true, now); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown search: %v", err)
	}
	// Deleted for good: the key is free at once.
	if err := s.DeleteManaged(sr.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveManaged(&twin, now); err != nil {
		t.Errorf("same key again: %v", err)
	}
}

// Items at drop that only an as-rated search matched are not found.
func TestFoundLeavesOutRatedDrops(t *testing.T) {
	s := newStore(t)
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	rated := core.Search{Name: "Acme", Managed: "watch:acme", AsRated: true, NoAmount: true}
	if err := s.SaveManaged(&rated, now); err != nil {
		t.Fatal(err)
	}
	mine := core.Search{Name: "Mine", NoAmount: true}
	if err := s.SaveSearch(&mine, now); err != nil {
		t.Fatal(err)
	}
	drop := add(t, s, "acme", "drop", core.LevelDrop, now)
	digest := add(t, s, "acme", "digest", core.LevelDigest, now)
	both := add(t, s, "acme", "both", core.LevelDrop, now)
	for _, it := range []core.Item{drop, digest, both} {
		rc := core.Record{ItemID: it.ID, SubjectID: "acme", SourceKey: "osv:npm:" + it.GUID, Entry: it.Entry, SeenAt: now, UpdatedAt: now}
		if err := s.SaveRecord(&rc); err != nil {
			t.Fatal(err)
		}
	}
	all := core.Hit{Where: core.HitAll}
	if err := s.SetMatches(rated.ID, map[int64]core.Hit{drop.ID: all, digest.ID: all, both.ID: all}, now); err != nil {
		t.Fatal(err)
	}
	if err := s.SetMatches(mine.ID, map[int64]core.Hit{both.ID: all}, now); err != nil {
		t.Fatal(err)
	}
	for id, want := range map[int64]int{AnySearch: 2, rated.ID: 2, mine.ID: 1, 0: 3} {
		if n, err := s.Count(ItemFilter{MinLevel: core.LevelDrop, SearchID: id}); err != nil || n != want {
			t.Errorf("search %d finds %d, %v; want %d", id, n, err, want)
		}
	}
	if n, err := s.Count(ItemFilter{MinLevel: core.LevelDrop, SearchID: rated.ID, RatedDrops: true}); err != nil || n != 3 {
		t.Errorf("with rated drops %d, %v", n, err)
	}
	if subs, err := s.Subjects(); err != nil || len(subs) != 1 || subs[0].ID != "acme" {
		t.Errorf("Subjects = %+v, %v", subs, err)
	}
	if c, err := s.SearchCounts("", now, now); err != nil || c[rated.ID].Open != 2 || c[mine.ID].Open != 1 {
		t.Errorf("SearchCounts = %+v, %v", c, err)
	}
	c, err := s.SourceCounts(now.Add(-time.Hour), func(string) string { return "osv:npm" })
	if want := map[string]SourceCount{"osv:npm": {Delivered: 3, Matched: 2}}; err != nil || !reflect.DeepEqual(c, want) {
		t.Errorf("SourceCounts = %+v, %v; want %+v", c, err, want)
	}
	if tot, err := s.Totals(now.Add(-time.Hour)); err != nil || tot.Delivered != 3 || tot.Matched != 2 {
		t.Errorf("Totals = %+v, %v", tot, err)
	}
}

func TestReadSearches(t *testing.T) {
	dir := t.TempDir()
	missing := filepath.Join(dir, "none.db")
	if got, err := ReadSearches(missing); err != nil || got != nil {
		t.Errorf("missing file: %v, %v", got, err)
	}
	if _, err := os.Stat(missing); !errors.Is(err, os.ErrNotExist) {
		t.Error("ReadSearches created the database")
	}
	if got, err := ReadSearches(oldDB(t, "../../testdata/v0.1.0.sql")); err != nil || got != nil {
		t.Errorf("schema without searches: %v, %v", got, err)
	}
	path := oldDB(t, "testdata/schema5.sql")
	before, _ := os.ReadFile(path)
	got, err := ReadSearches(path)
	if err != nil || len(got) != 1 || got[0].Name != "Mine" || !got[0].Paused {
		t.Errorf("schema 5: %+v, %v", got, err)
	}
	if after, _ := os.ReadFile(path); !bytes.Equal(before, after) {
		t.Error("ReadSearches changed the database")
	}
	s, err := Open(path) // now schema 6, in WAL mode and open elsewhere
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if got, err := ReadSearches(path); err != nil || len(got) != 1 {
		t.Errorf("schema 6: %+v, %v", got, err)
	}
	junk := filepath.Join(dir, "odd name?#.db")
	if err := os.WriteFile(junk, []byte("this is not a database, but text long enough to be read as one"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadSearches(junk); err == nil {
		t.Error("no error for a file that is no database")
	}
}

// Several processes that open an old database at the same moment all succeed:
// one brings it up to date, the others wait and find it done.
func TestMigrateConcurrently(t *testing.T) {
	file4 := filepath.Join(t.TempDir(), "schema4.sql")
	if err := os.WriteFile(file4, []byte(schema4), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"../../testdata/v0.1.0.sql", file4, "testdata/schema5.sql"} {
		for range 5 {
			path := oldDB(t, file)
			errs := make(chan error, 4)
			for range cap(errs) {
				go func() {
					s, err := Open(path)
					if err == nil {
						err = s.Close()
					}
					errs <- err
				}()
			}
			for range cap(errs) {
				if err := <-errs; err != nil {
					t.Errorf("%s: %v", file, err)
				}
			}
		}
	}
}
