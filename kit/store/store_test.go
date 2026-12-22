package store

import (
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

func newStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestOpenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "foghorn.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	pragmas := map[string]string{
		"journal_mode": "wal",
		"busy_timeout": "5000",
		"foreign_keys": "1",
		"user_version": "6",
	}
	for name, want := range pragmas {
		var got string
		if err := s.pool.QueryRow("PRAGMA " + name).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("PRAGMA %s = %s, want %s", name, got, want)
		}
	}
	if err := s.SetMeta("k", "v"); err != nil {
		t.Fatal(err)
	}
	// Source keys may hold tokens, so the file is private like foghorn.yaml.
	if fi, err := os.Stat(path); err != nil {
		t.Fatal(err)
	} else if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Errorf("database mode = %v, want 0600", fi.Mode().Perm())
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	// Reopening keeps the data.
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := s.Meta("k"); err != nil || v != "v" {
		t.Errorf("Meta after reopen = %q, %v", v, err)
	}

	// A database from a newer version is refused.
	if _, err := s.pool.Exec("PRAGMA user_version = 99"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(path); err == nil {
		t.Error("Open accepted a newer schema version")
	}
}

// Two processes starting at once (serve and poll) may both create the file.
func TestOpenConcurrently(t *testing.T) {
	for range 20 {
		path := filepath.Join(t.TempDir(), "foghorn.db")
		errs := make(chan error, 2)
		for range 2 {
			go func() {
				s, err := Open(path)
				if err == nil {
					err = s.Close()
				}
				errs <- err
			}()
		}
		for range 2 {
			if err := <-errs; err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestMemoryDatabasesArePrivate(t *testing.T) {
	a, b := newStore(t), newStore(t)
	if err := a.SetMeta("k", "a"); err != nil {
		t.Fatal(err)
	}
	if v, _ := b.Meta("k"); v != "" {
		t.Errorf("second :memory: store sees %q", v)
	}
}

func TestSourceState(t *testing.T) {
	s := newStore(t)

	st, err := s.SourceState("rss:railway:x")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(st, core.SourceState{Key: "rss:railway:x"}) {
		t.Errorf("unknown source = %+v, want zero state with key", st)
	}

	full := core.SourceState{
		Key:          "rss:railway:x",
		BaselineAt:   time.Date(2026, 10, 1, 8, 0, 0, 1, time.UTC),
		Cursor:       "2026-11-04T10:00:00Z",
		ETag:         `"abc"`,
		LastModified: "Tue, 04 Nov 2026 10:00:00 GMT",
		LastSuccess:  time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC),
		LastError:    "timeout",
		FailingSince: time.Date(2026, 11, 3, 9, 0, 0, 999, time.UTC),
		Failures:     3,
		SkipUntil:    time.Date(2026, 11, 4, 11, 0, 0, 0, time.UTC),
		Newest:       time.Date(2026, 3, 3, 9, 30, 0, 0, time.UTC),
	}
	if err := s.SaveSourceState(full); err != nil {
		t.Fatal(err)
	}
	got, err := s.SourceState(full.Key)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, full) {
		t.Errorf("round trip:\n got %+v\nwant %+v", got, full)
	}

	// Saving again replaces the row, zero times included.
	cleared := core.SourceState{Key: full.Key, LastSuccess: full.LastSuccess}
	if err := s.SaveSourceState(cleared); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.SourceState(full.Key); !reflect.DeepEqual(got, cleared) {
		t.Errorf("after replace = %+v, want %+v", got, cleared)
	}

	// Times in other zones come back as the same instant in UTC.
	berlin := time.FixedZone("CET", 3600)
	local := core.SourceState{Key: "kev", BaselineAt: time.Date(2026, 11, 4, 12, 0, 0, 0, berlin)}
	if err := s.SaveSourceState(local); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.SourceState("kev"); !got.BaselineAt.Equal(local.BaselineAt) {
		t.Errorf("BaselineAt = %v, want %v", got.BaselineAt, local.BaselineAt)
	}

	all, err := s.SourceStates()
	if err != nil {
		t.Fatal(err)
	}
	var keys []string
	for _, st := range all {
		keys = append(keys, st.Key)
	}
	if want := []string{"kev", "rss:railway:x"}; !reflect.DeepEqual(keys, want) {
		t.Errorf("SourceStates keys = %v, want %v", keys, want)
	}
}

func TestSeen(t *testing.T) {
	s := newStore(t)
	if err := s.MarkSeen("a", posts("1", "2", "2")...); err != nil {
		t.Fatal(err)
	}
	if err := s.MarkSeen("a", posts("2", "3")...); err != nil { // already seen "2" is ignored
		t.Fatal(err)
	}
	if err := s.MarkSeen("a"); err != nil { // nothing to record
		t.Fatal(err)
	}
	tests := []struct {
		source, guid string
		want         bool
	}{
		{"a", "1", true},
		{"a", "2", true},
		{"a", "3", true},
		{"a", "4", false},
		{"b", "1", false}, // seen is per source
	}
	for _, tt := range tests {
		got, err := s.Seen(tt.source, tt.guid)
		if err != nil {
			t.Fatal(err)
		}
		if got != tt.want {
			t.Errorf("Seen(%q, %q) = %v, want %v", tt.source, tt.guid, got, tt.want)
		}
	}
}

// posts returns an entry with each GUID.
func posts(guids ...string) []core.Entry {
	var out []core.Entry
	for _, g := range guids {
		out = append(out, core.Entry{GUID: g})
	}
	return out
}

func TestSeenPost(t *testing.T) {
	s := newStore(t)
	err := s.MarkSeen("a",
		core.Entry{GUID: "1", URL: "https://acme.example/p/1", Title: "Data breach"},
		core.Entry{GUID: "2", URL: "https://acme.example/status", Title: "Maintenance"},
		core.Entry{GUID: "3", Title: "No link"})
	if err != nil {
		t.Fatal(err)
	}
	// A post's link and title follow edits.
	if err := s.MarkSeen("a", core.Entry{GUID: "1", URL: "https://acme.example/p/1", Title: "Data breach (updated)"}); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		source, guid, url, title string
		want                     bool
	}{
		{"a", "new", "https://acme.example/p/1", "Data breach (updated)", true},
		{"a", "new", "https://acme.example/p/1", "Data breach", false},          // the old title
		{"a", "1", "https://acme.example/p/1", "Data breach (updated)", false},  // the post itself
		{"a", "new", "https://acme.example/status", "Security incident", false}, // another post, same link
		{"a", "new", "", "No link", false},
		{"b", "new", "https://acme.example/status", "Maintenance", false}, // per source
	}
	for _, tt := range tests {
		if got, err := s.SeenPost(tt.source, tt.guid, tt.url, tt.title); err != nil || got != tt.want {
			t.Errorf("SeenPost(%q, %q, %q, %q) = %v, %v; want %v", tt.source, tt.guid, tt.url, tt.title, got, err, tt.want)
		}
	}
}

// schema1 is the schema of user_version 1, before sources.newest,
// items.versions, seen.url and seen.title.
const schema1 = `
CREATE TABLE sources (key TEXT PRIMARY KEY, baseline_at TEXT NOT NULL DEFAULT '', cursor TEXT NOT NULL DEFAULT '',
	etag TEXT NOT NULL DEFAULT '', last_modified TEXT NOT NULL DEFAULT '', last_success TEXT NOT NULL DEFAULT '',
	last_error TEXT NOT NULL DEFAULT '', failing_since TEXT NOT NULL DEFAULT '', failures INTEGER NOT NULL DEFAULT 0,
	skip_until TEXT NOT NULL DEFAULT '');
CREATE TABLE seen (source TEXT NOT NULL, guid TEXT NOT NULL, PRIMARY KEY (source, guid));
CREATE TABLE items (id INTEGER PRIMARY KEY, source_key TEXT NOT NULL, tech_id TEXT NOT NULL,
	tech_name TEXT NOT NULL DEFAULT '', guid TEXT NOT NULL, title TEXT NOT NULL DEFAULT '', url TEXT NOT NULL DEFAULT '',
	text TEXT NOT NULL DEFAULT '', published TEXT NOT NULL DEFAULT '', keys TEXT NOT NULL DEFAULT '[]',
	severity TEXT NOT NULL DEFAULT '', kev INTEGER NOT NULL DEFAULT 0, malicious INTEGER NOT NULL DEFAULT 0,
	vendor TEXT NOT NULL DEFAULT '', product TEXT NOT NULL DEFAULT '', source_level TEXT NOT NULL DEFAULT '',
	level TEXT NOT NULL DEFAULT '', seen_at TEXT NOT NULL, notified_level TEXT NOT NULL DEFAULT '',
	alert_at TEXT NOT NULL DEFAULT '', verdict TEXT NOT NULL DEFAULT '', reason TEXT NOT NULL DEFAULT '',
	also TEXT NOT NULL DEFAULT '[]', UNIQUE (source_key, guid, tech_id));
INSERT INTO sources (key, failures) VALUES ('rss:acme:x', 2);
INSERT INTO seen (source, guid) VALUES ('rss:acme:x', 'p1'), ('rss:acme:x', 'p2');
INSERT INTO items (source_key, tech_id, guid, title, url, level, seen_at)
	VALUES ('rss:acme:x', 'acme', 'p1', 'Data breach', 'https://acme.example/p1', 'alert', '2026-11-01T08:00:00.000000000Z');
PRAGMA user_version = 1;
`

// A database of schema 1 gets the new columns, and keeps its data. One made
// by a build that had added some of them already opens too.
func TestMigrateFromSchema1(t *testing.T) {
	for _, extra := range []string{"", "ALTER TABLE sources ADD COLUMN newest TEXT NOT NULL DEFAULT '';"} {
		path := filepath.Join(t.TempDir(), "foghorn.db")
		old, err := sql.Open("sqlite", path)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := old.Exec(schema1 + extra); err != nil {
			t.Fatal(err)
		}
		old.Close()

		s, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		if st, err := s.SourceState("rss:acme:x"); err != nil || st.Failures != 2 || !st.Newest.IsZero() {
			t.Errorf("SourceState = %+v, %v", st, err)
		}
		if items, err := s.Items(ItemFilter{}); err != nil || len(items) != 1 || items[0].Extra != nil {
			t.Errorf("Items = %+v, %v", items, err)
		}
		// The flood guard knows the links of stored posts.
		if dup, err := s.SeenPost("rss:acme:x", "moved-p1", "https://acme.example/p1", "Data breach"); err != nil || !dup {
			t.Errorf("SeenPost = %v, %v; want the stored post's link and title", dup, err)
		}
		var version int
		if err := s.pool.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion {
			t.Errorf("user_version = %d, %v", version, err)
		}
	}
}

// A database of schema 2 keeps its items: an alert that was sent counts as
// sent at its AlertAt, and one that was not stays in the queue.
func TestMigrateFromSchema2(t *testing.T) {
	path := filepath.Join(t.TempDir(), "foghorn.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(schema1 + `
ALTER TABLE sources ADD COLUMN newest TEXT NOT NULL DEFAULT '';
ALTER TABLE items ADD COLUMN versions TEXT NOT NULL DEFAULT '';
ALTER TABLE seen ADD COLUMN url TEXT NOT NULL DEFAULT '';
ALTER TABLE seen ADD COLUMN title TEXT NOT NULL DEFAULT '';
UPDATE items SET alert_at = seen_at, source_level = 'alert';
INSERT INTO items (source_key, tech_id, guid, title, level, seen_at, alert_at, notified_level)
	VALUES ('rss:acme:x', 'acme', 'p2', 'Security incident', 'alert', '2026-11-02T08:00:00.000000000Z',
		'2026-11-02T09:00:00.000000000Z', 'alert');
PRAGMA user_version = 2;`); err != nil {
		t.Fatal(err)
	}
	old.Close()

	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	items, err := s.Items(ItemFilter{})
	if err != nil || len(items) != 2 {
		t.Fatalf("Items = %+v, %v", items, err)
	}
	if sent, unsent := items[0], items[1]; sent.GUID != "p2" || !sent.SentAt.Equal(sent.AlertAt) || unsent.GUID != "p1" || !unsent.SentAt.IsZero() {
		t.Errorf("sent %s at %s (alert at %s), unsent %s at %s", sent.GUID, sent.SentAt, sent.AlertAt, unsent.GUID, unsent.SentAt)
	}
	if queue, err := s.UnsentAlerts(time.Time{}); err != nil || len(queue) != 1 || queue[0].GUID != "p1" {
		t.Errorf("UnsentAlerts = %+v, %v", queue, err)
	}
	// The same columns as a new database.
	columns := func(s *Store) (names string) {
		t.Helper()
		if err := s.pool.QueryRow("SELECT group_concat(name, ' ') FROM (SELECT name FROM pragma_table_info('items') ORDER BY name)").Scan(&names); err != nil {
			t.Fatal(err)
		}
		return names
	}
	if got, want := columns(s), columns(newStore(t)); got != want {
		t.Errorf("items columns:\n got %s\nwant %s", got, want)
	}
	var version int
	if err := s.pool.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version != schemaVersion {
		t.Errorf("user_version = %d, %v", version, err)
	}
}

// A database of schema 3, written by v0.1.0, keeps its security columns as
// extra fields, without the empty ones.
func TestMigrateFromSchema3(t *testing.T) {
	dump, err := os.ReadFile("../../testdata/v0.1.0.sql")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "foghorn.db")
	old, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := old.Exec(string(dump) + `;
DELETE FROM items;
INSERT INTO items (source_key, tech_id, guid, level, seen_at, severity, kev, malicious, vendor, product, versions) VALUES
	('s', 'a', 'full', 'alert', '2026-11-02T08:00:00.000000000Z', 'HI"GH', 1, 1, 'V', 'P', 'fixed in 1.2'),
	('s', 'a', 'none', 'alert', '2026-11-01T08:00:00.000000000Z', '', 0, 0, '', '', '');
UPDATE items SET verdict = 'relevant' WHERE guid = 'full';`); err != nil {
		t.Fatal(err)
	}
	old.Close()
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	items, err := s.Items(ItemFilter{})
	if err != nil || len(items) != 2 {
		t.Fatalf("Items = %+v, %v", items, err)
	}
	want := `{"severity":"HI\"GH","kev":true,"malicious":true,"vendor":"V","product":"P","versions":"fixed in 1.2"}`
	if string(items[0].Extra) != want || items[1].Extra != nil {
		t.Errorf("extra = %s and %s, want %s and none", items[0].Extra, items[1].Extra, want)
	}
	// The verdict of a marked item survives the move to its own table (4 to 5).
	if items[0].Verdict != core.VerdictRelevant || items[1].Verdict != "" {
		t.Errorf("verdicts = %q and %q, want relevant and none", items[0].Verdict, items[1].Verdict)
	}
}

// Tx stores everything or nothing, and the methods called on its Store
// join its transaction.
func TestTx(t *testing.T) {
	s := newStore(t)
	boom := errors.New("boom")
	err := s.Tx(func(tx *Store) error {
		it := core.Item{SourceKey: "src", SubjectID: "x", Entry: core.Entry{GUID: "a", Keys: []string{"CVE-2026-1"}}, Level: core.LevelAlert, SeenAt: t0}
		if err := tx.InsertItem(&it); err != nil {
			return err
		}
		if err := tx.MarkSeen("src", it.Entry); err != nil {
			return err
		}
		if seen, err := tx.Seen("src", "a"); err != nil || !seen {
			t.Errorf("in the transaction: seen %v, %v", seen, err)
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("Tx = %v, want fn's error", err)
	}
	items, _ := s.Items(ItemFilter{MinLevel: core.LevelDrop})
	if seen, _ := s.Seen("src", "a"); seen || len(items) != 0 {
		t.Errorf("after a rollback: seen %v, %d items", seen, len(items))
	}
	if err := s.Tx(func(tx *Store) error { return tx.SaveSourceState(core.SourceState{Key: "src", Failures: 1}) }); err != nil {
		t.Fatal(err)
	}
	if st, err := s.SourceState("src"); err != nil || st.Failures != 1 {
		t.Errorf("after a commit: %+v, %v", st, err)
	}
}

func TestPruneSources(t *testing.T) {
	s := newStore(t)
	for _, key := range []string{"kev", "rss:a:x", "rss:b:y"} {
		if err := s.SaveSourceState(core.SourceState{Key: key, Failures: 1}); err != nil {
			t.Fatal(err)
		}
		if err := s.MarkSeen(key, core.Entry{GUID: "g"}); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want ...string) {
		t.Helper()
		var have []string
		for _, key := range []string{"kev", "rss:a:x", "rss:b:y"} {
			st, _ := s.SourceState(key)
			seen, _ := s.Seen(key, "g")
			if seen != (st.Failures == 1) {
				t.Errorf("%s: state and seen rows disagree", key)
			}
			if seen {
				have = append(have, key)
			}
		}
		if !reflect.DeepEqual(have, want) {
			t.Errorf("kept %v, want %v", have, want)
		}
	}
	if err := s.PruneSources([]string{"kev", "rss:a:x", "osv:npm"}); err != nil {
		t.Fatal(err)
	}
	check("kev", "rss:a:x")
	if err := s.PruneSources(nil); err != nil {
		t.Fatal(err)
	}
	check()
}

func TestLock(t *testing.T) {
	s := newStore(t)
	lock := func(at time.Time) bool {
		t.Helper()
		ok, err := s.Lock("poll", at, at.Add(15*time.Minute))
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	if !lock(t0) {
		t.Fatal("free lease not taken")
	}
	if lock(t0.Add(15 * time.Minute)) {
		t.Error("lease taken while held")
	}
	if !lock(t0.Add(16 * time.Minute)) {
		t.Error("expired lease not taken")
	}
	// The first holder's late Unlock must not release the second holder's lease.
	if err := s.Unlock("poll", t0.Add(15*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if lock(t0.Add(17 * time.Minute)) {
		t.Error("stale Unlock released another holder's lease")
	}
	if err := s.Unlock("poll", t0.Add(31*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if !lock(t0.Add(17 * time.Minute)) {
		t.Error("released lease not taken")
	}
	if ok, _ := s.Lock("other", t0, t0.Add(time.Minute)); !ok {
		t.Error("leases with other names share one row")
	}
}

func TestMeta(t *testing.T) {
	s := newStore(t)
	if v, err := s.Meta("last_digest"); err != nil || v != "" {
		t.Errorf("unset Meta = %q, %v", v, err)
	}
	for _, want := range []string{"2026-11-04T08:00:00Z", "2026-11-05T08:00:00Z"} {
		if err := s.SetMeta("last_digest", want); err != nil {
			t.Fatal(err)
		}
		if v, err := s.Meta("last_digest"); err != nil || v != want {
			t.Errorf("Meta = %q, %v, want %q", v, err, want)
		}
	}
}
