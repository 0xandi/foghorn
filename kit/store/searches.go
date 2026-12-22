package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

// spec is the only encoding of the searches.spec column: a core.Search
// without its id, name, notify, paused, managed and times. It is copied field by
// field; core.Search's own JSON tags serve other readers.
type spec struct {
	Words     []string `json:"words,omitempty"`
	Not       []string `json:"not,omitempty"`
	Codes     []string `json:"codes,omitempty"`
	Kinds     []string `json:"kinds,omitempty"`
	Forms     []string `json:"forms,omitempty"`
	Stages    []string `json:"stages,omitempty"`
	Orgs      []string `json:"orgs,omitempty"`
	Places    []string `json:"places,omitempty"`
	MinAmount float64  `json:"min_amount,omitempty"`
	NoAmount  bool     `json:"no_amount"` // no omitempty on purpose: false is a choice, and a missing key must not read as true
	MinDays   int      `json:"min_days,omitempty"`
	Sources   []string `json:"sources,omitempty"`
	Subjects  []string `json:"subjects,omitempty"`
	AsRated   bool     `json:"as_rated,omitempty"` // read by foundSQL
}

func specOf(sr core.Search) spec {
	return spec{Words: sr.Words, Not: sr.Not, Codes: sr.Codes, Kinds: sr.Kinds, Forms: sr.Forms, Stages: sr.Stages,
		Orgs: sr.Orgs, Places: sr.Places, MinAmount: sr.MinAmount, NoAmount: sr.NoAmount, MinDays: sr.MinDays, Sources: sr.Sources,
		Subjects: sr.Subjects, AsRated: sr.AsRated}
}

func (sp spec) apply(sr *core.Search) {
	sr.Words, sr.Not, sr.Codes, sr.Kinds, sr.Forms, sr.Stages = sp.Words, sp.Not, sp.Codes, sp.Kinds, sp.Forms, sp.Stages
	sr.Orgs, sr.Places, sr.MinAmount, sr.NoAmount, sr.MinDays, sr.Sources = sp.Orgs, sp.Places, sp.MinAmount, sp.NoAmount, sp.MinDays, sp.Sources
	sr.Subjects, sr.AsRated = sp.Subjects, sp.AsRated
}

const searchColumns = "id, name, spec, notify, paused, created_at, updated_at, deleted_at, managed"

// foundSQL is true for items a search is shown to have found: those above
// drop, and those at drop that a search not deleted matched other than by
// the poller's rating (Search.AsRated), which matches whatever it covers.
const foundSQL = `(items.level != 'drop' OR EXISTS (SELECT 1 FROM matches fm JOIN searches fs ON fs.id = fm.search_id
	WHERE fm.item_id = items.id AND fs.deleted_at = '' AND json_extract(fs.spec, '$.as_rated') IS NULL))`

// shownMatchSQL is false for the match m of a search s that goes by the
// poller's rating (Search.AsRated) when that rating dropped the item and it
// was another search that found it: the first one did not find it.
const shownMatchSQL = `(json_extract(s.spec, '$.as_rated') IS NULL
	OR EXISTS (SELECT 1 FROM records sr WHERE sr.item_id = m.item_id AND sr.level != 'drop')
	OR NOT EXISTS (SELECT 1 FROM matches om JOIN searches os ON os.id = om.search_id
		WHERE om.item_id = m.item_id AND os.deleted_at = '' AND json_extract(os.spec, '$.as_rated') IS NULL))`

// anyMatchSQL is true for items matched by any search that is not deleted.
const anyMatchSQL = `EXISTS (SELECT 1 FROM matches m JOIN searches s ON s.id = m.search_id
	WHERE m.item_id = items.id AND s.deleted_at = '')`

// ErrManaged is returned for a change of a search the product manages
// (core.Search.Managed): it follows the app's own settings.
var ErrManaged = errors.New("this search is kept by the app itself: change it in the app's settings")

func scanSearch(sc scanner) (core.Search, error) {
	var sr core.Search
	var raw, notify string
	err := sc.Scan(&sr.ID, &sr.Name, &raw, &notify, &sr.Paused, timeCol{&sr.CreatedAt}, timeCol{&sr.UpdatedAt}, timeCol{&sr.DeletedAt}, &sr.Managed)
	if err != nil {
		return sr, err
	}
	sr.Notify = core.Notify(notify)
	var sp spec
	if err := json.Unmarshal([]byte(raw), &sp); err != nil {
		return sr, fmt.Errorf("search %d: %w", sr.ID, err)
	}
	sp.apply(&sr)
	return sr, nil
}

func (s *Store) querySearches(query string, args ...any) ([]core.Search, error) {
	rows, err := s.db().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.Search
	for rows.Next() {
		sr, err := scanSearch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sr)
	}
	return out, rows.Err()
}

// Searches returns the searches that are not deleted, by id.
func (s *Store) Searches() ([]core.Search, error) {
	return s.querySearches("SELECT " + searchColumns + " FROM searches WHERE deleted_at = '' ORDER BY id")
}

// Search returns the search id, also a deleted one, or ErrNotFound.
func (s *Store) Search(id int64) (*core.Search, error) {
	sr, err := scanSearch(s.db().QueryRow("SELECT "+searchColumns+" FROM searches WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("search %d: %w", id, ErrNotFound)
	}
	if err != nil {
		return nil, err
	}
	return &sr, nil
}

// SaveSearch inserts sr when its ID is 0, and sets ID, CreatedAt and
// UpdatedAt; else it updates the stored search's name, words and settings,
// paused included, and its UpdatedAt. An empty Notify is stored as summary.
// Callers Clean and check the search first. A managed search is refused with
// ErrManaged.
func (s *Store) SaveSearch(sr *core.Search, now time.Time) error {
	if sr.Managed != "" {
		return ErrManaged
	}
	return s.saveSearch(sr, now)
}

// SaveManaged is SaveSearch for a search the product manages (Managed set).
// Only the engine calls it, during a poll.
func (s *Store) SaveManaged(sr *core.Search, now time.Time) error {
	if sr.Managed == "" {
		return errors.New("a search of the product needs Managed")
	}
	return s.saveSearch(sr, now)
}

// DeleteManaged deletes a managed search for good, with its matches: a
// soft-deleted row would keep its Managed key from being used again. Only the
// engine calls it, during a poll.
func (s *Store) DeleteManaged(id int64) error {
	_, err := s.db().Exec("DELETE FROM searches WHERE id = ? AND managed != ''", id)
	return err
}

func (s *Store) saveSearch(sr *core.Search, now time.Time) error {
	if sr.Notify == "" {
		sr.Notify = core.NotifySummary
	}
	raw, err := json.Marshal(specOf(*sr))
	if err != nil {
		return err
	}
	if sr.ID == 0 {
		res, err := s.db().Exec(`INSERT INTO searches (name, spec, notify, paused, created_at, updated_at, managed)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, sr.Name, string(raw), string(sr.Notify), sr.Paused, formatTime(now), formatTime(now), sr.Managed)
		if err != nil {
			return err
		}
		if sr.ID, err = res.LastInsertId(); err != nil {
			return err
		}
		sr.CreatedAt, sr.UpdatedAt = now, now
		return nil
	}
	// The stored search decides whether it is managed, not what sr says.
	res, err := s.db().Exec("UPDATE searches SET name = ?, spec = ?, notify = ?, paused = ?, updated_at = ? WHERE id = ? AND managed = ?",
		sr.Name, string(raw), string(sr.Notify), sr.Paused, formatTime(now), sr.ID, sr.Managed)
	if err != nil {
		return err
	}
	if err := s.checkFoundSearch(res, sr.ID); err != nil {
		return err
	}
	sr.UpdatedAt = now
	return nil
}

// checkFoundSearch says why an update of the search id changed no row: the
// search is managed (ErrManaged) or there is none (ErrNotFound).
func (s *Store) checkFoundSearch(res sql.Result, id int64) error {
	n, err := res.RowsAffected()
	if err != nil || n > 0 {
		return err
	}
	if _, err := s.Search(id); err != nil {
		return err
	}
	return ErrManaged
}

// PauseSearch pauses or resumes a search. Its matches stay; the caller
// rebuilds them on resume. A managed search is refused with ErrManaged.
func (s *Store) PauseSearch(id int64, paused bool, now time.Time) error {
	res, err := s.db().Exec("UPDATE searches SET paused = ?, updated_at = ? WHERE id = ? AND managed = ''", paused, formatTime(now), id)
	if err != nil {
		return err
	}
	return s.checkFoundSearch(res, id)
}

// DeleteSearch deletes a search softly, so it can be restored, and deletes
// its matches at once. Items and verdicts stay. A managed search is refused
// with ErrManaged.
func (s *Store) DeleteSearch(id int64, now time.Time) error {
	return s.Tx(func(tx *Store) error {
		res, err := tx.db().Exec("UPDATE searches SET deleted_at = ? WHERE id = ? AND managed = ''", formatTime(now), id)
		if err != nil {
			return err
		}
		if err := tx.checkFoundSearch(res, id); err != nil {
			return err
		}
		_, err = tx.db().Exec("DELETE FROM matches WHERE search_id = ?", id)
		return err
	})
}

// RestoreSearch undoes DeleteSearch; the caller rebuilds its matches.
func (s *Store) RestoreSearch(id int64, now time.Time) error {
	res, err := s.db().Exec("UPDATE searches SET deleted_at = '', updated_at = ? WHERE id = ?", formatTime(now), id)
	if err != nil {
		return err
	}
	return s.checkFoundSearch(res, id)
}

// ReadSearches returns the searches of the database at path that are not
// deleted, for a dry run. It only reads: the database is neither created nor
// migrated. A missing file, or a database from before searches, gives none.
func ReadSearches(path string) ([]core.Search, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	u := url.URL{Scheme: "file", Path: abs, RawQuery: "mode=ro&_busy_timeout=5000"}
	db, err := sql.Open("sqlite", u.String())
	if err != nil {
		return nil, err
	}
	defer db.Close()
	var version, tables, managed int
	if err := db.QueryRow(`SELECT (SELECT user_version FROM pragma_user_version),
			(SELECT count(*) FROM pragma_table_info('searches')),
			(SELECT count(*) FROM pragma_table_info('searches') WHERE name = 'managed')`).Scan(&version, &tables, &managed); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	if version > schemaVersion {
		return nil, fmt.Errorf("read %s: database schema %d is newer than this program (%d)", path, version, schemaVersion)
	}
	if tables == 0 {
		return nil, nil
	}
	table := "searches"
	if managed == 0 { // schema 5
		table = "(SELECT *, '' AS managed FROM searches)"
	}
	out, err := (&Store{pool: db}).querySearches("SELECT " + searchColumns + " FROM " + table + " WHERE deleted_at = '' ORDER BY id")
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return out, nil
}

// PurgeSearches deletes for good the searches deleted before before.
func (s *Store) PurgeSearches(before time.Time) error {
	_, err := s.db().Exec("DELETE FROM searches WHERE deleted_at != '' AND deleted_at < ?", formatTime(before))
	return err
}

// SetMatches replaces all matches of one search with hits (by item id). A
// match that stays the same keeps its time; a new or changed one gets now.
func (s *Store) SetMatches(searchID int64, hits map[int64]core.Hit, now time.Time) error {
	return s.inTx(func(tx *sql.Tx) error {
		old, err := matchesBy(tx, "SELECT item_id, place, word FROM matches WHERE search_id = ?", searchID)
		if err != nil {
			return err
		}
		for id := range old {
			if _, ok := hits[id]; !ok {
				if _, err := tx.Exec("DELETE FROM matches WHERE search_id = ? AND item_id = ?", searchID, id); err != nil {
					return err
				}
			}
		}
		for id, h := range hits {
			if err := upsertMatch(tx, searchID, id, h, old, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// SetItemMatches replaces the matches of one item for the considered
// searches only: those in hits are stored, the others deleted.
func (s *Store) SetItemMatches(itemID int64, considered []int64, hits map[int64]core.Hit, now time.Time) error {
	return s.inTx(func(tx *sql.Tx) error {
		old, err := matchesBy(tx, "SELECT search_id, place, word FROM matches WHERE item_id = ?", itemID)
		if err != nil {
			return err
		}
		for _, sid := range considered {
			h, ok := hits[sid]
			if !ok {
				if _, err := tx.Exec("DELETE FROM matches WHERE search_id = ? AND item_id = ?", sid, itemID); err != nil {
					return err
				}
				continue
			}
			var prev map[int64]core.Hit
			if o, ok := old[sid]; ok {
				prev = map[int64]core.Hit{itemID: o}
			}
			if err := upsertMatch(tx, sid, itemID, h, prev, now); err != nil {
				return err
			}
		}
		return nil
	})
}

// matchesBy reads (id, place, word) rows keyed by their first column.
func matchesBy(tx *sql.Tx, query string, arg any) (map[int64]core.Hit, error) {
	rows, err := tx.Query(query, arg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]core.Hit{}
	for rows.Next() {
		var id int64
		var h core.Hit
		if err := rows.Scan(&id, &h.Where, &h.Word); err != nil {
			return nil, err
		}
		out[id] = h
	}
	return out, rows.Err()
}

// upsertMatch stores one match unless old (by item id) has the same hit.
func upsertMatch(tx *sql.Tx, searchID, itemID int64, h core.Hit, old map[int64]core.Hit, now time.Time) error {
	if o, ok := old[itemID]; ok && o == h {
		return nil
	}
	_, err := tx.Exec(`INSERT INTO matches (search_id, item_id, place, word, at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (search_id, item_id) DO UPDATE SET place = excluded.place, word = excluded.word, at = excluded.at`,
		searchID, itemID, h.Where, h.Word, formatTime(now))
	return err
}

// Matches returns the matches of an item by searches not deleted, by
// search id, without those shownMatchSQL leaves out.
func (s *Store) Matches(itemID int64) ([]core.Match, error) {
	m, err := s.MatchesOf([]int64{itemID})
	return m[itemID], err
}

// MatchesOf returns the matches of several items by item id.
func (s *Store) MatchesOf(ids []int64) (map[int64][]core.Match, error) {
	rows, err := s.db().Query(`SELECT m.item_id, m.search_id, s.name, m.place, m.word, m.at FROM matches m
		JOIN searches s ON s.id = m.search_id
		WHERE s.deleted_at = '' AND `+shownMatchSQL+` AND m.item_id IN (SELECT value FROM json_each(?))
		ORDER BY m.item_id, m.search_id`, idList(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]core.Match{}
	for rows.Next() {
		var id int64
		var m core.Match
		if err := rows.Scan(&id, &m.SearchID, &m.Search, &m.Where, &m.Word, timeCol{&m.At}); err != nil {
			return nil, err
		}
		out[id] = append(out[id], m)
	}
	return out, rows.Err()
}

// SearchCount are the numbers on a search's card.
type SearchCount struct{ New, Open, Month int }

// SearchCounts counts, per search not deleted, the items it found (as
// ItemFilter.SearchID selects them): New seen
// in the 24 h before now, Open not expired (deadline fact deadlineKey;
// openDay is today in the flavour location at 00:00 UTC, see
// ItemFilter.Today), Month seen in the 30 days before now. An empty
// deadlineKey counts every matched item as open.
func (s *Store) SearchCounts(deadlineKey string, now, openDay time.Time) (map[int64]SearchCount, error) {
	open, args := "1", []any{}
	if deadlineKey != "" {
		open = "NOT " + expiredSQL
		args = expiredArgs(deadlineKey, now, openDay)
	}
	rows, err := s.db().Query(`SELECT m.search_id,
			sum(items.seen_at >= ?), sum(`+open+`), sum(items.seen_at >= ?)
		FROM matches m JOIN searches s ON s.id = m.search_id JOIN items ON items.id = m.item_id
		WHERE s.deleted_at = '' AND `+foundSQL+` AND `+shownMatchSQL+` GROUP BY m.search_id`,
		append(append([]any{formatTime(now.Add(-24 * time.Hour))}, args...), formatTime(now.Add(-30*24*time.Hour)))...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]SearchCount{}
	for rows.Next() {
		var id int64
		var c SearchCount
		if err := rows.Scan(&id, &c.New, &c.Open, &c.Month); err != nil {
			return nil, err
		}
		out[id] = c
	}
	return out, rows.Err()
}

// SourceCount counts what a source delivered: distinct items with a record
// of it, and of those the ones a search (not deleted) found.
type SourceCount struct{ Delivered, Matched int }

// SourceCounts counts the items with a record seen since, by the source
// that sourceOf names for the record's key (core.Flavour.SourceKey).
func (s *Store) SourceCounts(since time.Time, sourceOf func(recordKey string) string) (map[string]SourceCount, error) {
	rows, err := s.db().Query(`SELECT DISTINCT r.source_key, items.id, `+anyMatchSQL+` AND `+foundSQL+`
		FROM records r JOIN items ON items.id = r.item_id WHERE r.seen_at >= ?`, formatTime(since))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type delivered struct {
		source string
		item   int64
	}
	counted := map[delivered]bool{}
	out := map[string]SourceCount{}
	for rows.Next() {
		var d delivered
		var found bool
		if err := rows.Scan(&d.source, &d.item, &found); err != nil {
			return nil, err
		}
		d.source = sourceOf(d.source)
		if counted[d] {
			continue
		}
		counted[d] = true
		c := out[d.source]
		c.Delivered++
		if found {
			c.Matched++
		}
		out[d.source] = c
	}
	return out, rows.Err()
}

// Totals are the numbers of the last days on the dashboard.
type Totals struct{ Delivered, Matched, AtOnce, Judged int }

// Totals counts since: Delivered, the distinct items with a record seen
// since; Matched, those of them a search (not deleted) found; AtOnce,
// items whose alert went out since; Judged, verdicts given since (verdicts
// of unknown time, from before schema 5, never count).
func (s *Store) Totals(since time.Time) (Totals, error) {
	var t Totals
	at := formatTime(since)
	err := s.db().QueryRow(`SELECT
		(SELECT count(DISTINCT item_id) FROM records WHERE seen_at >= ?),
		(SELECT count(DISTINCT items.id) FROM records r JOIN items ON items.id = r.item_id
			WHERE r.seen_at >= ? AND `+anyMatchSQL+` AND `+foundSQL+`),
		(SELECT count(*) FROM items WHERE sent_at != '' AND sent_at >= ?),
		(SELECT count(*) FROM verdicts WHERE at != '' AND at >= ?)`, at, at, at, at).Scan(&t.Delivered, &t.Matched, &t.AtOnce, &t.Judged)
	return t, err
}

// PlaceCounts returns the place codes most frequent in the place fact
// factKey of the items, most frequent first, ties by code; limit 0 = all.
// Codes that differ only in case count as one, given as stored.
func (s *Store) PlaceCounts(factKey string, limit int) ([]string, error) {
	if limit <= 0 {
		limit = -1
	}
	rows, err := s.db().Query(`SELECT min(j.value) AS code FROM items, json_each(items.extra, ?) AS j
		WHERE json_type(items.extra, ?) = 'array' AND j.type = 'text'
		GROUP BY upper(j.value) ORDER BY count(*) DESC, code LIMIT ?`, factPath(factKey), factPath(factKey), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var code string
		if err := rows.Scan(&code); err != nil {
			return nil, err
		}
		out = append(out, code)
	}
	return out, rows.Err()
}
