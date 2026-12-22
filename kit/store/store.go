// Package store keeps an app's state in one SQLite file: what each source
// has already produced, stored items and what each source said about them
// (records), the organisations they name, source health and small meta
// values, and the user's own state: verdicts, favourites, searches and
// source pauses. Settings of the app live in the config file.
package store

import (
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"modernc.org/sqlite" // registers driver "sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("not found")

// Store wraps the SQLite database. It is safe for concurrent use (one open
// connection, WAL mode, busy timeout), except a Store passed to the function
// of Tx, which belongs to that function.
type Store struct {
	pool *sql.DB
	tx   *sql.Tx // set for the Store of Tx: its reads and writes are one transaction
}

// conn is what the queries need from a *sql.DB or a *sql.Tx.
type conn interface {
	Exec(query string, args ...any) (sql.Result, error)
	Query(query string, args ...any) (*sql.Rows, error)
	QueryRow(query string, args ...any) *sql.Row
}

func (s *Store) db() conn {
	if s.tx != nil {
		return s.tx
	}
	return s.pool
}

// schemaVersion is stored in PRAGMA user_version. Bump it and add a
// migration step in migrate when the schema changes.
const schemaVersion = 6

// schema creates all tables. Times are stored as text in timeLayout (empty
// for the zero time), so they compare and sort correctly as strings.
const schema = `
CREATE TABLE IF NOT EXISTS sources (
	key           TEXT PRIMARY KEY,
	baseline_at   TEXT NOT NULL DEFAULT '',
	cursor        TEXT NOT NULL DEFAULT '',
	etag          TEXT NOT NULL DEFAULT '',
	last_modified TEXT NOT NULL DEFAULT '',
	last_success  TEXT NOT NULL DEFAULT '',
	last_error    TEXT NOT NULL DEFAULT '',
	failing_since TEXT NOT NULL DEFAULT '',
	failures      INTEGER NOT NULL DEFAULT 0,
	skip_until    TEXT NOT NULL DEFAULT '',
	newest        TEXT NOT NULL DEFAULT '',
	paused        INTEGER NOT NULL DEFAULT 0,
	every         TEXT NOT NULL DEFAULT '', -- Go duration; '' = the app's interval
	ask           TEXT NOT NULL DEFAULT '',
	error_kind    TEXT NOT NULL DEFAULT ''
);

-- url and title: the post's latest link and title, for the flood guard.
CREATE TABLE IF NOT EXISTS seen (
	source TEXT NOT NULL,
	guid   TEXT NOT NULL,
	url    TEXT NOT NULL DEFAULT '',
	title  TEXT NOT NULL DEFAULT '',
	PRIMARY KEY (source, guid)
);

CREATE TABLE IF NOT EXISTS items (
	id             INTEGER PRIMARY KEY,
	source_key     TEXT NOT NULL,
	tech_id        TEXT NOT NULL,
	tech_name      TEXT NOT NULL DEFAULT '',
	guid           TEXT NOT NULL,
	title          TEXT NOT NULL DEFAULT '',
	url            TEXT NOT NULL DEFAULT '',
	text           TEXT NOT NULL DEFAULT '',
	published      TEXT NOT NULL DEFAULT '',
	keys           TEXT NOT NULL DEFAULT '[]', -- JSON array, as given
	extra          TEXT NOT NULL DEFAULT '{}', -- JSON object: the app's own fields
	level          TEXT NOT NULL DEFAULT '',
	seen_at        TEXT NOT NULL,
	alert_at       TEXT NOT NULL DEFAULT '',
	sent_at        TEXT NOT NULL DEFAULT '',
	reason         TEXT NOT NULL DEFAULT '',
	also           TEXT NOT NULL DEFAULT '[]', -- JSON array of core.Report
	kind           TEXT NOT NULL DEFAULT '',
	form           TEXT NOT NULL DEFAULT '',
	stage          TEXT NOT NULL DEFAULT '',
	lang           TEXT NOT NULL DEFAULT '',
	UNIQUE (source_key, guid, tech_id)
);
CREATE INDEX IF NOT EXISTS items_seen_at ON items (seen_at);
CREATE INDEX IF NOT EXISTS items_alert_at ON items (alert_at);

-- One row per key of an item, upper case for lookups.
CREATE TABLE IF NOT EXISTS item_keys (
	key     TEXT NOT NULL,
	item_id INTEGER NOT NULL REFERENCES items (id) ON DELETE CASCADE,
	PRIMARY KEY (key, item_id)
);
CREATE INDEX IF NOT EXISTS item_keys_item ON item_keys (item_id);

CREATE TABLE IF NOT EXISTS meta (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);

-- What one source said about an item, as said. facts: JSON object.
CREATE TABLE IF NOT EXISTS records (
	id          INTEGER PRIMARY KEY,
	item_id     INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
	subject_id  TEXT NOT NULL,
	source_key  TEXT NOT NULL,
	guid        TEXT NOT NULL,
	title       TEXT NOT NULL DEFAULT '',
	url         TEXT NOT NULL DEFAULT '',
	text        TEXT NOT NULL DEFAULT '',
	lang        TEXT NOT NULL DEFAULT '',
	published   TEXT NOT NULL DEFAULT '',
	keys        TEXT NOT NULL DEFAULT '[]',
	facts       TEXT NOT NULL DEFAULT '{}',
	orgs        TEXT NOT NULL DEFAULT '[]',
	kind        TEXT NOT NULL DEFAULT '',
	form        TEXT NOT NULL DEFAULT '',
	stage       TEXT NOT NULL DEFAULT '',
	scope       TEXT NOT NULL DEFAULT '',
	level       TEXT NOT NULL DEFAULT '',
	reason      TEXT NOT NULL DEFAULT '',
	seen_at     TEXT NOT NULL,
	updated_at  TEXT NOT NULL,
	UNIQUE (source_key, guid, subject_id)
);
CREATE INDEX IF NOT EXISTS records_item ON records(item_id);
CREATE INDEX IF NOT EXISTS records_source_seen ON records(source_key, seen_at);

-- Records the user said are not the same item.
CREATE TABLE IF NOT EXISTS splits (
	record_a INTEGER NOT NULL REFERENCES records(id) ON DELETE CASCADE,
	record_b INTEGER NOT NULL REFERENCES records(id) ON DELETE CASCADE,
	at       TEXT NOT NULL,
	PRIMARY KEY (record_a, record_b),
	CHECK (record_a < record_b)
);

CREATE TABLE IF NOT EXISTS entities (
	id         INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	name_key   TEXT NOT NULL,            -- fold(name): Go lower case, whitespace collapsed
	country    TEXT NOT NULL DEFAULT '',
	names      TEXT NOT NULL DEFAULT '[]',
	created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS entities_name ON entities(name_key, country);

CREATE TABLE IF NOT EXISTS entity_keys (
	key       TEXT PRIMARY KEY,          -- upper case, no spaces, e.g. "ID:DEU:DE173526990"
	entity_id INTEGER NOT NULL REFERENCES entities(id) ON DELETE CASCADE
);
CREATE INDEX IF NOT EXISTS entity_keys_entity ON entity_keys(entity_id);

CREATE TABLE IF NOT EXISTS item_entities (
	item_id   INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
	entity_id INTEGER NOT NULL REFERENCES entities(id) ON DELETE CASCADE,
	role      TEXT NOT NULL,
	PRIMARY KEY (item_id, entity_id, role)
);
CREATE INDEX IF NOT EXISTS item_entities_entity ON item_entities(entity_id, role);

CREATE TABLE IF NOT EXISTS searches (
	id         INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	spec       TEXT NOT NULL DEFAULT '{}', -- JSON of core.Search without id, name, notify, paused and times
	notify     TEXT NOT NULL DEFAULT 'summary' CHECK (notify IN ('now','summary','never')),
	paused     INTEGER NOT NULL DEFAULT 0,
	created_at TEXT NOT NULL,
	updated_at TEXT NOT NULL,
	deleted_at TEXT NOT NULL DEFAULT '',
	managed    TEXT NOT NULL DEFAULT '' -- core.Search.Managed; the unique index is made by migrate, after the column
);

CREATE TABLE IF NOT EXISTS matches (
	search_id INTEGER NOT NULL REFERENCES searches(id) ON DELETE CASCADE,
	item_id   INTEGER NOT NULL REFERENCES items(id) ON DELETE CASCADE,
	place     TEXT NOT NULL,             -- Hit.Where: title, text, code, org, all
	word      TEXT NOT NULL DEFAULT '',  -- Hit.Word; the reason is rendered from place and word
	at        TEXT NOT NULL,
	PRIMARY KEY (search_id, item_id)
);
CREATE INDEX IF NOT EXISTS matches_item ON matches(item_id);

CREATE TABLE IF NOT EXISTS verdicts (
	item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
	verdict TEXT NOT NULL CHECK (verdict IN ('relevant','irrelevant')),
	at      TEXT NOT NULL
);

CREATE TABLE IF NOT EXISTS favourites (
	item_id INTEGER PRIMARY KEY REFERENCES items(id) ON DELETE CASCADE,
	at      TEXT NOT NULL
);
`

// fold is the SQL function fold(text): Go lower case with white space
// collapsed, so finding a name works beyond ASCII. Entities' name_key holds
// it too.
func fold(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

func init() {
	sqlite.MustRegisterDeterministicScalarFunction("fold", 1, func(_ *sqlite.FunctionContext, args []driver.Value) (driver.Value, error) {
		switch v := args[0].(type) {
		case string:
			return fold(v), nil
		case []byte:
			return fold(string(v)), nil
		case nil:
			return nil, nil
		}
		return fold(fmt.Sprint(args[0])), nil
	})
}

// Open opens or creates the database at path and applies the schema.
// ":memory:" gives a private in-memory database (used by --dry-run and tests).
// Uses modernc.org/sqlite (driver name "sqlite"), journal_mode WAL,
// busy_timeout 5000, foreign_keys on, and db.SetMaxOpenConns(1).
// A new database file is created with mode 0600, like the config file: source
// keys hold feed URLs and commands that may carry tokens. SQLite gives its
// -wal and -shm files the same mode.
func Open(path string) (*Store, error) {
	if path != ":memory:" {
		f, err := os.OpenFile(path, os.O_RDONLY|os.O_CREATE, 0o600)
		if err != nil {
			return nil, err
		}
		f.Close()
	}
	// Pragmas go in the DSN so they also apply if the pool reconnects. A
	// transaction takes the write lock when it starts: one that reads first
	// would fail, not wait, if another process wrote in between.
	db, err := sql.Open("sqlite", path+"?_busy_timeout=5000&_journal_mode=WAL&_foreign_keys=1&_txlock=immediate")
	if err != nil {
		return nil, err
	}
	// One connection: writes never race, and ":memory:" stays one database.
	db.SetMaxOpenConns(1)
	// When two processes create the database at once, both switch it to
	// WAL and SQLite fails the loser with SQLITE_BUSY without waiting, so
	// try again for up to 5 s, like busy_timeout.
	for range 50 {
		if err = migrate(db); !isBusy(err) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	return &Store{pool: db}, nil
}

// isBusy reports whether err is SQLite's "database is locked".
func isBusy(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_BUSY
}

// addedIn2 are the columns schema 2 added to schema 1's tables. A database
// made by a build between the two may have some of them already.
var addedIn2 = []struct{ table, column string }{
	{"sources", "newest"}, {"items", "versions"}, {"seen", "url"}, {"seen", "title"},
}

// migratedIn3 are the statements that bring schema 2 to 3: the sent state
// of an alert becomes a time, and items no longer store the level an exec
// source suggested (it was never read back).
var migratedIn3 = []string{
	"ALTER TABLE items ADD COLUMN sent_at TEXT NOT NULL DEFAULT ''",
	"UPDATE items SET sent_at = alert_at WHERE notified_level = 'alert'",
	"ALTER TABLE items DROP COLUMN notified_level",
	"ALTER TABLE items DROP COLUMN source_level",
}

// migratedIn4 are the statements that bring schema 3, the one of Foghorn
// v0.1.0, to 4: its six own columns become the JSON object extra, without the
// empty ones. Only Foghorn's databases can be that old, so only here does this
// package know their names.
var migratedIn4 = []string{
	"ALTER TABLE items ADD COLUMN extra TEXT NOT NULL DEFAULT '{}'",
	`UPDATE items SET extra = json_patch('{}', json_object(
		'severity', nullif(severity, ''),
		'kev', iif(kev, json('true'), NULL),
		'malicious', iif(malicious, json('true'), NULL),
		'vendor', nullif(vendor, ''),
		'product', nullif(product, ''),
		'versions', nullif(versions, '')))`,
	"ALTER TABLE items DROP COLUMN severity",
	"ALTER TABLE items DROP COLUMN kev",
	"ALTER TABLE items DROP COLUMN malicious",
	"ALTER TABLE items DROP COLUMN vendor",
	"ALTER TABLE items DROP COLUMN product",
	"ALTER TABLE items DROP COLUMN versions",
}

// migratedIn5 are the statements that bring schema 4, the one of v0.2.0,
// to 5: verdicts move to their own table (with no time: it is unknown),
// items get the flavour columns, sources the user's settings, and every item
// becomes one record of what its source said.
var migratedIn5 = []string{
	"ALTER TABLE items ADD COLUMN kind TEXT NOT NULL DEFAULT ''",
	"ALTER TABLE items ADD COLUMN form TEXT NOT NULL DEFAULT ''",
	"ALTER TABLE items ADD COLUMN stage TEXT NOT NULL DEFAULT ''",
	"ALTER TABLE items ADD COLUMN lang TEXT NOT NULL DEFAULT ''",
	`INSERT INTO verdicts (item_id, verdict, at)
		SELECT id, verdict, '' FROM items WHERE verdict IN ('relevant','irrelevant')`,
	"ALTER TABLE items DROP COLUMN verdict",
	"ALTER TABLE sources ADD COLUMN paused INTEGER NOT NULL DEFAULT 0",
	"ALTER TABLE sources ADD COLUMN every TEXT NOT NULL DEFAULT ''",
	"ALTER TABLE sources ADD COLUMN ask TEXT NOT NULL DEFAULT ''",
	"ALTER TABLE sources ADD COLUMN error_kind TEXT NOT NULL DEFAULT ''",
	`INSERT INTO records (item_id, subject_id, source_key, guid, title, url, text, published,
			keys, facts, level, reason, seen_at, updated_at)
		SELECT id, tech_id, source_key, guid, title, url, text, published,
			keys, extra, level, reason, seen_at, seen_at FROM items`,
}

// migratedIn6 are the statements that bring schema 5 to 6: searches the
// product manages, and records for what a build of schema 5 without a flavour
// stored: it wrote and edited items without their records.
var migratedIn6 = []string{
	"ALTER TABLE searches ADD COLUMN managed TEXT NOT NULL DEFAULT ''",
	`INSERT INTO records (item_id, subject_id, source_key, guid, title, url, text, published,
			keys, facts, kind, form, stage, lang, level, reason, seen_at, updated_at)
		SELECT id, tech_id, source_key, guid, title, url, text, published,
			keys, extra, kind, form, stage, lang, level, reason, seen_at, seen_at FROM items
		WHERE NOT EXISTS (SELECT 1 FROM records r
			WHERE r.source_key = items.source_key AND r.guid = items.guid AND r.subject_id = items.tech_id)`,
	`UPDATE records SET title = items.title, url = items.url, text = items.text FROM items
		WHERE records.source_key = items.source_key AND records.guid = items.guid AND records.subject_id = items.tech_id
			AND (records.title != items.title OR records.url != items.url OR records.text != items.text)`,
}

// managedIndex keeps one search per key a product manages. It needs the
// column that migratedIn6 adds, so it is not part of schema.
const managedIndex = "CREATE UNIQUE INDEX IF NOT EXISTS searches_managed ON searches (managed) WHERE managed != ''"

// migrate creates the tables of a new database, or brings one of an older
// schema up to date, in one transaction. The version is read in it, after it
// has the write lock: another process may just have brought it up to date.
func migrate(db *sql.DB) error {
	return (&Store{pool: db}).inTx(func(tx *sql.Tx) error {
		var version int
		if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
			return err
		}
		if version > schemaVersion {
			return fmt.Errorf("database schema %d is newer than this program (%d)", version, schemaVersion)
		}
		if version == schemaVersion {
			return nil
		}
		if _, err := tx.Exec(schema); err != nil {
			return err
		}
		if version == 1 {
			for _, c := range addedIn2 {
				var n int
				if err := tx.QueryRow("SELECT count(*) FROM pragma_table_info(?) WHERE name = ?", c.table, c.column).Scan(&n); err != nil {
					return err
				}
				if n > 0 {
					continue
				}
				if _, err := tx.Exec("ALTER TABLE " + c.table + " ADD COLUMN " + c.column + " TEXT NOT NULL DEFAULT ''"); err != nil {
					return err
				}
			}
			// The links and titles of posts stored as items, for the flood guard.
			if _, err := tx.Exec(`UPDATE seen SET url = items.url, title = items.title
				FROM items WHERE items.source_key = seen.source AND items.guid = seen.guid`); err != nil {
				return err
			}
		}
		var steps []string
		if version == 1 || version == 2 {
			steps = append(steps, migratedIn3...)
		}
		if version >= 1 && version <= 3 {
			steps = append(steps, migratedIn4...)
		}
		if version >= 1 && version <= 4 {
			steps = append(steps, migratedIn5...)
		}
		if version == 5 { // older ones got the new table from schema and a record per item from step 5
			steps = append(steps, migratedIn6...)
		}
		steps = append(steps, managedIndex)
		for _, q := range steps {
			if _, err := tx.Exec(q); err != nil {
				return err
			}
		}
		_, err := tx.Exec(fmt.Sprintf("PRAGMA user_version = %d", schemaVersion))
		return err
	})
}

// Close runs PRAGMA optimize and closes the database.
func (s *Store) Close() error {
	_, err := s.pool.Exec("PRAGMA optimize")
	return errors.Join(err, s.pool.Close())
}

// SourceState returns the state for key, or a zero state with Key set if the
// source was never seen.
func (s *Store) SourceState(key string) (core.SourceState, error) {
	row := s.db().QueryRow("SELECT "+sourceColumns+" FROM sources WHERE key = ?", key)
	st, err := scanSource(row)
	if errors.Is(err, sql.ErrNoRows) {
		return core.SourceState{Key: key}, nil
	}
	return st, err
}

// SaveSourceState inserts or updates the machine state of st.Key: every
// field except the user's settings Paused, Every and Ask, which only
// SetSourcePaused and SetSourceSettings write.
func (s *Store) SaveSourceState(st core.SourceState) error {
	_, err := s.db().Exec(`INSERT INTO sources (`+machineColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET baseline_at = excluded.baseline_at, cursor = excluded.cursor,
			etag = excluded.etag, last_modified = excluded.last_modified, last_success = excluded.last_success,
			last_error = excluded.last_error, failing_since = excluded.failing_since, failures = excluded.failures,
			skip_until = excluded.skip_until, newest = excluded.newest, error_kind = excluded.error_kind`,
		st.Key, formatTime(st.BaselineAt), st.Cursor, st.ETag, st.LastModified,
		formatTime(st.LastSuccess), st.LastError, formatTime(st.FailingSince), st.Failures,
		formatTime(st.SkipUntil), formatTime(st.Newest), st.ErrorKind)
	return err
}

// SetSourcePaused pauses or resumes the source key. It creates the row if
// missing, so callers check that key is a source of the app first.
func (s *Store) SetSourcePaused(key string, paused bool) error {
	_, err := s.db().Exec(`INSERT INTO sources (key, paused) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET paused = excluded.paused`, key, paused)
	return err
}

// SetSourceSettings sets how often the source key is read (0 = the app's
// interval) and what it is asked for ("", "searches" or "all"). Like
// SetSourcePaused it creates the row if missing.
func (s *Store) SetSourceSettings(key string, every time.Duration, ask string) error {
	if every < 0 {
		return fmt.Errorf("negative interval %s", every)
	}
	switch ask {
	case "", "searches", "all":
	default:
		return fmt.Errorf("unknown ask %q (want searches or all)", ask)
	}
	e := ""
	if every > 0 {
		e = every.String()
	}
	_, err := s.db().Exec(`INSERT INTO sources (key, every, ask) VALUES (?, ?, ?)
		ON CONFLICT (key) DO UPDATE SET every = excluded.every, ask = excluded.ask`, key, e, ask)
	return err
}

// PruneSources deletes the state and seen GUIDs of every source whose key is
// not in keep, so a source that is watched again starts with a new baseline.
func (s *Store) PruneSources(keep []string) error {
	list := encodeKeys(keep)
	return s.inTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM sources WHERE key NOT IN (SELECT value FROM json_each(?))", list); err != nil {
			return err
		}
		_, err := tx.Exec("DELETE FROM seen WHERE source NOT IN (SELECT value FROM json_each(?))", list)
		return err
	})
}

// SourceStates returns all source states ordered by key.
func (s *Store) SourceStates() ([]core.SourceState, error) {
	rows, err := s.db().Query("SELECT " + sourceColumns + " FROM sources ORDER BY key")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var states []core.SourceState
	for rows.Next() {
		st, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		states = append(states, st)
	}
	return states, rows.Err()
}

// machineColumns are the columns SaveSourceState writes.
const machineColumns = "key, baseline_at, cursor, etag, last_modified, last_success, last_error, failing_since, failures, skip_until, newest, error_kind"

const sourceColumns = machineColumns + ", paused, every, ask"

func scanSource(sc scanner) (core.SourceState, error) {
	var st core.SourceState
	var every string
	err := sc.Scan(&st.Key, timeCol{&st.BaselineAt}, &st.Cursor, &st.ETag, &st.LastModified,
		timeCol{&st.LastSuccess}, &st.LastError, timeCol{&st.FailingSince}, &st.Failures,
		timeCol{&st.SkipUntil}, timeCol{&st.Newest}, &st.ErrorKind, &st.Paused, &every, &st.Ask)
	if err == nil && every != "" {
		st.Every, err = time.ParseDuration(every)
	}
	return st, err
}

// Seen reports whether guid was already recorded for source.
func (s *Store) Seen(source, guid string) (bool, error) {
	var n int
	err := s.db().QueryRow("SELECT count(*) FROM seen WHERE source = ? AND guid = ?", source, guid).Scan(&n)
	return n > 0, err
}

// MarkSeen records the GUIDs of entries for source, with their link and
// title. An entry already recorded gets its link and title updated, so they
// follow edits.
func (s *Store) MarkSeen(source string, entries ...core.Entry) error {
	return s.inTx(func(tx *sql.Tx) error {
		for _, en := range entries {
			if _, err := tx.Exec(`INSERT INTO seen (source, guid, url, title) VALUES (?, ?, ?, ?)
				ON CONFLICT (source, guid) DO UPDATE SET url = excluded.url, title = excluded.title
				WHERE url != excluded.url OR title != excluded.title`, source, en.GUID, en.URL, en.Title); err != nil {
				return err
			}
		}
		return nil
	})
}

// SeenPost reports whether source has recorded a post under another GUID
// than guid with the same link and title: the same post under a new id. An
// empty url never matches.
func (s *Store) SeenPost(source, guid, url, title string) (bool, error) {
	if url == "" {
		return false, nil
	}
	var n int
	err := s.db().QueryRow("SELECT count(*) FROM seen WHERE source = ? AND guid != ? AND url = ? AND title = ?",
		source, guid, url, title).Scan(&n)
	return n > 0, err
}

// Meta returns a small stored value ("" if unset).
func (s *Store) Meta(key string) (string, error) {
	var v string
	err := s.db().QueryRow("SELECT value FROM meta WHERE key = ?", key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// SetMeta stores a small value.
func (s *Store) SetMeta(key, value string) error {
	_, err := s.db().Exec("REPLACE INTO meta (key, value) VALUES (?, ?)", key, value)
	return err
}

// ClearMeta deletes the value of key, only while it is value ("" = any
// value), so a value set again meanwhile stays.
func (s *Store) ClearMeta(key, value string) error {
	_, err := s.db().Exec("DELETE FROM meta WHERE key = ? AND (? = '' OR value = ?)", key, value, value)
	return err
}

// Lock takes the lease name until expires, unless another holder's lease is
// still valid at now. It reports whether the lease was taken. The check and
// the write are one statement, so two processes cannot both take it.
func (s *Store) Lock(name string, now, expires time.Time) (bool, error) {
	res, err := s.db().Exec(`INSERT INTO meta (key, value) VALUES (?, ?)
		ON CONFLICT (key) DO UPDATE SET value = excluded.value WHERE meta.value < ?`,
		"lock:"+name, formatTime(expires), formatTime(now))
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// Unlock releases the lease name taken with the given expires, and only that
// lease: if it expired and another process took it, theirs stays.
func (s *Store) Unlock(name string, expires time.Time) error {
	_, err := s.db().Exec("DELETE FROM meta WHERE key = ? AND value = ?", "lock:"+name, formatTime(expires))
	return err
}

// Tx runs fn with a Store whose reads and writes are one transaction, and
// commits it, or rolls it back if fn fails: fn's writes are stored together
// or not at all. fn must use only that Store: with one connection, s would
// wait forever.
func (s *Store) Tx(fn func(tx *Store) error) error {
	return s.inTx(func(tx *sql.Tx) error { return fn(&Store{pool: s.pool, tx: tx}) })
}

// inTx runs fn in a transaction and commits it, or rolls back if fn fails.
// In the Store of Tx, fn joins that transaction. fn must use tx only: with
// one connection, s.pool would wait forever.
func (s *Store) inTx(fn func(tx *sql.Tx) error) error {
	if s.tx != nil {
		return fn(s.tx)
	}
	tx, err := s.pool.Begin()
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// scanner is a *sql.Row or *sql.Rows.
type scanner interface {
	Scan(dest ...any) error
}

// timeLayout is fixed width, so stored times sort and compare as text.
const timeLayout = "2006-01-02T15:04:05.000000000Z"

// formatTime returns t in UTC as timeLayout text, or "" for the zero time.
func formatTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(timeLayout)
}

// timeCol scans a column written by formatTime into *t.
type timeCol struct{ t *time.Time }

func (c timeCol) Scan(v any) error {
	s, ok := v.(string)
	if !ok {
		return fmt.Errorf("time column: unexpected %T", v)
	}
	if s == "" {
		*c.t = time.Time{}
		return nil
	}
	t, err := time.Parse(timeLayout, s)
	*c.t = t
	return err
}
