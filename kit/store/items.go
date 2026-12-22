package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

// itemColumns are the columns scanItem reads. The verdict and the favourite
// are the user's, in their own tables.
const itemColumns = `items.id, items.source_key, items.tech_id, items.tech_name, items.guid, items.title,
	items.url, items.text, items.published, items.keys, items.extra, items.level, items.seen_at,
	items.alert_at, items.sent_at,
	coalesce((SELECT verdict FROM verdicts WHERE verdicts.item_id = items.id), ''),
	EXISTS (SELECT 1 FROM favourites WHERE favourites.item_id = items.id),
	items.reason, items.also, items.kind, items.form, items.stage, items.lang`

// lightColumns are what matching needs (ItemFilter.Light); the other
// columns read as empty.
const lightColumns = `items.id, items.source_key, items.tech_id, '', items.guid, items.title,
	'', items.text, '', '[]', items.extra, items.level, items.seen_at, '', '', '', 0, '', items.also,
	items.kind, items.form, items.stage, items.lang`

// InsertItem stores a new item and its keys and sets it.ID.
// (SourceKey, GUID, SubjectID) is unique: inserting a duplicate fails. A zero
// SeenAt is set to the current time. A Verdict or Favourite is stored too,
// at SeenAt.
func (s *Store) InsertItem(it *core.Item) error {
	if it.SeenAt.IsZero() {
		it.SeenAt = time.Now()
	}
	if err := checkVerdict(it.Verdict); err != nil {
		return err
	}
	var id int64
	err := s.inTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`INSERT INTO items (source_key, tech_id, tech_name, guid, title, url, text,
				published, keys, extra, level, seen_at, alert_at, sent_at, reason, also, kind, form, stage, lang)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			it.SourceKey, it.SubjectID, it.SubjectName, it.GUID, it.Title, it.URL, it.Text,
			formatTime(it.Published), encodeKeys(it.Keys), encodeExtra(it.Extra), string(it.Level),
			formatTime(it.SeenAt), formatTime(it.AlertAt), formatTime(it.SentAt), it.Reason, encodeReports(it.Also),
			it.Kind, it.Form, it.Stage, it.Lang)
		if err != nil {
			return fmt.Errorf("item %s %s for %s: %w", it.SourceKey, it.GUID, it.SubjectID, err)
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		if it.Verdict != "" {
			if _, err := tx.Exec("INSERT INTO verdicts (item_id, verdict, at) VALUES (?, ?, ?)", id, it.Verdict, formatTime(it.SeenAt)); err != nil {
				return err
			}
		}
		if it.Favourite {
			if _, err := tx.Exec("INSERT INTO favourites (item_id, at) VALUES (?, ?)", id, formatTime(it.SeenAt)); err != nil {
				return err
			}
		}
		return insertKeys(tx, id, it.Keys)
	})
	if err != nil {
		return err
	}
	it.ID = id
	return nil
}

// UpdateItem rewrites the fields the engine changes on an existing item
// (title, url, text, published, keys, extra, level, seen_at, alert_at,
// sent_at, reason, also, kind, form, stage, lang) and replaces its keys. It
// never writes the verdict or the favourite, which only SetVerdict and
// SetFavourite change. Returns ErrNotFound for unknown ids. Read
// and update an item in one transaction (Tx or Change), or a change made in
// between is lost.
func (s *Store) UpdateItem(it *core.Item) error {
	return s.inTx(func(tx *sql.Tx) error {
		res, err := tx.Exec(`UPDATE items SET title = ?, url = ?, text = ?, published = ?, keys = ?,
				extra = ?, level = ?, seen_at = ?, alert_at = ?, sent_at = ?, reason = ?, also = ?,
				kind = ?, form = ?, stage = ?, lang = ?
			WHERE id = ?`,
			it.Title, it.URL, it.Text, formatTime(it.Published), encodeKeys(it.Keys),
			encodeExtra(it.Extra), string(it.Level), formatTime(it.SeenAt), formatTime(it.AlertAt),
			formatTime(it.SentAt), it.Reason, encodeReports(it.Also), it.Kind, it.Form, it.Stage, it.Lang, it.ID)
		if err != nil {
			return err
		}
		if err := checkFound(res, it.ID); err != nil {
			return err
		}
		if _, err := tx.Exec("DELETE FROM item_keys WHERE item_id = ?", it.ID); err != nil {
			return err
		}
		return insertKeys(tx, it.ID, it.Keys)
	})
}

// Change lets fn change the item with the given id as it is stored now, and
// stores the result, in one transaction: nothing that another writer changed
// is lost. Use it for work done outside a poll. The fields are those of
// UpdateItem. It returns ErrNotFound for unknown ids.
func (s *Store) Change(id int64, fn func(it *core.Item) error) error {
	return s.Tx(func(tx *Store) error {
		it, err := tx.Item(id)
		if err != nil {
			return err
		}
		if err := fn(it); err != nil {
			return err
		}
		return tx.UpdateItem(it)
	})
}

// SetSent records when the last alert of an item went out, and changes
// nothing else. Returns ErrNotFound for unknown ids.
func (s *Store) SetSent(id int64, at time.Time) error {
	res, err := s.db().Exec("UPDATE items SET sent_at = ? WHERE id = ?", formatTime(at), id)
	if err != nil {
		return err
	}
	return checkFound(res, id)
}

// Item returns the item with the given id or ErrNotFound.
func (s *Store) Item(id int64) (*core.Item, error) {
	it, err := s.getItem("SELECT "+itemColumns+" FROM items WHERE items.id = ?", id)
	if err != nil {
		return nil, fmt.Errorf("item %d: %w", id, err)
	}
	return it, nil
}

// ItemByGUID returns the item for (source, guid, tech) or ErrNotFound.
func (s *Store) ItemByGUID(source, guid, techID string) (*core.Item, error) {
	return s.getItem("SELECT "+itemColumns+" FROM items WHERE source_key = ? AND guid = ? AND tech_id = ?",
		source, guid, techID)
}

// RecentAlert returns the alert item of techID from source with the newest
// SeenAt after since, or ErrNotFound. Used to group a feed's posts about one
// incident.
func (s *Store) RecentAlert(source, techID string, since time.Time) (*core.Item, error) {
	return s.getItem(`SELECT `+itemColumns+` FROM items
		WHERE source_key = ? AND tech_id = ? AND level = 'alert' AND seen_at > ?
		ORDER BY seen_at DESC, id DESC LIMIT 1`, source, techID, formatTime(since))
}

// ItemByKeys returns the oldest item of techID that shares any of keys
// (case-insensitive), or ErrNotFound. Used to merge the same matter reported
// by several sources.
func (s *Store) ItemByKeys(techID string, keys []string) (*core.Item, error) {
	upper := make([]string, len(keys))
	for i, k := range keys {
		upper[i] = normKey(k)
	}
	list, _ := json.Marshal(upper)
	return s.getItem(`SELECT `+itemColumns+` FROM items
		WHERE tech_id = ? AND id IN (
			SELECT item_id FROM item_keys WHERE key IN (SELECT value FROM json_each(?)))
		ORDER BY seen_at, id LIMIT 1`, techID, string(list))
}

// ItemsWithKey returns all items, of any subject, that have key
// (case-insensitive).
func (s *Store) ItemsWithKey(key string) ([]core.Item, error) {
	return s.queryItems(`SELECT `+itemColumns+` FROM items
		WHERE id IN (SELECT item_id FROM item_keys WHERE key = ?)
		ORDER BY id`, normKey(key))
}

// UnsentAlerts returns the alert items whose alert for AlertAt is not sent
// yet (SentAt before AlertAt) and whose AlertAt is at or after since, oldest
// first. The items table is the alert queue.
func (s *Store) UnsentAlerts(since time.Time) ([]core.Item, error) {
	return s.queryItems(`SELECT `+itemColumns+` FROM items
		WHERE level = 'alert' AND sent_at < alert_at AND alert_at >= ?
		ORDER BY alert_at, id`, formatTime(since))
}

// CountItems returns how many items have exactly level and SeenAt in
// [since, until).
func (s *Store) CountItems(level core.Level, since, until time.Time) (int, error) {
	var n int
	err := s.db().QueryRow("SELECT count(*) FROM items WHERE level = ? AND seen_at >= ? AND seen_at < ?",
		string(level), formatTime(since), formatTime(until)).Scan(&n)
	return n, err
}

// AnySearch as ItemFilter.SearchID selects items matched by any search that
// is not deleted.
const AnySearch int64 = -1

// ItemFilter selects items for listings.
type ItemFilter struct {
	Since     time.Time  // SeenAt >= Since; zero = no lower bound
	Until     time.Time  // SeenAt < Until; zero = no upper bound
	MinLevel  core.Level // "" means digest (drop items are excluded unless MinLevel is drop)
	Level     core.Level // only this level; "" = any level from MinLevel up
	SubjectID string     // "" = all subjects
	Limit     int        // 0 = no limit

	IDs        []int64 // only these items; nil = all
	Query      string  // case-insensitive part of the title or of a linked entity name
	SearchID   int64   // >0: found by this search; AnySearch: found by any search not deleted. Items at drop matched only as rated (Search.AsRated) are left out
	RatedDrops bool    // with SearchID > 0: also those left out
	Verdict    string  // "" any, "none" not judged, "relevant", "irrelevant"
	Favourite  bool    // only favourites
	Kind       string  // "" = any
	Form       string
	Stage      string

	DeadlineKey string    // the flavour's deadline fact; needed by Open, Closed and Order "closing"
	Open        bool      // leave out expired items (needs Now, Today)
	Closed      bool      // only expired items whose deadline is on or after ClosedFrom
	ClosedFrom  time.Time // compared with the deadline as core.DateLayout text
	// Now is the current instant; Today is today's calendar date in the
	// flavour location at 00:00 UTC (the core.Date convention). Both are
	// compared as core.DateLayout text: a timed deadline is expired before
	// Now, a date-only one before Today.
	Now, Today time.Time

	// Order: "" newest SeenAt first (then Published, then id, both newest
	// first); "closing" deadline first, items without one last, then id;
	// "latest" latest deadline first, items without one last, then id;
	// "amount" highest amount in AmountCurrency first, others last, then id.
	Order                     string
	AmountKey, AmountCurrency string
	WithMatches               bool // fill Item.Matches
	Light                     bool // read only what matching needs: id, source, subject, guid, title, text, extra, level, seen_at, also, kind, form, stage, lang
}

// levelRank mirrors core.Level.Rank in SQL.
const levelRank = "CASE level WHEN 'alert' THEN 2 WHEN 'digest' THEN 1 ELSE 0 END"

// factPath is the JSON path of a fact of extra, quoted for any key.
func factPath(key string) string { return `$."` + strings.ReplaceAll(key, `"`, `""`) + `"` }

// expiredSQL is true for items whose deadline fact (path d) is past: a
// timed one before now, a date-only one before today. Date.Time and
// Date.Open are left out of the JSON when false, so coalesce is needed.
const expiredSQL = `(json_extract(items.extra, ?) IS NOT NULL
	AND coalesce(json_extract(items.extra, ?), 0) = 0
	AND ((coalesce(json_extract(items.extra, ?), 0) = 1 AND json_extract(items.extra, ?) < ?)
		OR (coalesce(json_extract(items.extra, ?), 0) = 0 AND json_extract(items.extra, ?) < ?)))`

// expiredArgs are the arguments of expiredSQL.
func expiredArgs(deadlineKey string, now, today time.Time) []any {
	d := factPath(deadlineKey)
	at, open, timed := d+".at", d+".open", d+".time"
	return []any{at, open, timed, at, dateText(now), timed, at, dateText(today)}
}

// dateText formats t as core.DateLayout in UTC, the layout of Date.At.
func dateText(t time.Time) string { return t.UTC().Truncate(time.Second).Format(core.DateLayout) }

// where returns the WHERE clause of f and its arguments.
func (f ItemFilter) where() (string, []any, error) {
	minLevel := f.MinLevel
	switch {
	case f.Level != "":
		minLevel = core.LevelDrop // the exact level decides
	case minLevel == "":
		minLevel = core.LevelDigest
	}
	q := " WHERE " + levelRank + " >= ?"
	args := []any{minLevel.Rank()}
	add := func(cond string, a ...any) {
		q += " AND " + cond
		args = append(args, a...)
	}
	if !f.Since.IsZero() {
		add("seen_at >= ?", formatTime(f.Since))
	}
	if !f.Until.IsZero() {
		add("seen_at < ?", formatTime(f.Until))
	}
	if f.Level != "" {
		add("level = ?", string(f.Level))
	}
	if f.SubjectID != "" {
		add("tech_id = ?", f.SubjectID)
	}
	if f.IDs != nil {
		list, _ := json.Marshal(f.IDs)
		add("items.id IN (SELECT value FROM json_each(?))", string(list))
	}
	if query := fold(f.Query); query != "" {
		add(`(instr(fold(items.title), ?) > 0 OR EXISTS (SELECT 1 FROM item_entities ie
			JOIN entities e ON e.id = ie.entity_id WHERE ie.item_id = items.id AND instr(fold(e.name), ?) > 0))`, query, query)
	}
	switch {
	case f.SearchID == AnySearch:
		add(anyMatchSQL + " AND " + foundSQL)
	case f.SearchID > 0:
		shown := ""
		if !f.RatedDrops {
			add(foundSQL)
			shown = " AND " + shownMatchSQL
		}
		add("EXISTS (SELECT 1 FROM matches m JOIN searches s ON s.id = m.search_id WHERE m.item_id = items.id AND m.search_id = ?"+shown+")", f.SearchID)
	}
	switch f.Verdict {
	case "":
	case "none":
		add("NOT EXISTS (SELECT 1 FROM verdicts v WHERE v.item_id = items.id)")
	case core.VerdictRelevant, core.VerdictIrrelevant:
		add("EXISTS (SELECT 1 FROM verdicts v WHERE v.item_id = items.id AND v.verdict = ?)", f.Verdict)
	default:
		return "", nil, fmt.Errorf("unknown verdict filter %q", f.Verdict)
	}
	if f.Favourite {
		add("EXISTS (SELECT 1 FROM favourites fv WHERE fv.item_id = items.id)")
	}
	if f.Kind != "" {
		add("items.kind = ?", f.Kind)
	}
	if f.Form != "" {
		add("items.form = ?", f.Form)
	}
	if f.Stage != "" {
		add("items.stage = ?", f.Stage)
	}
	if (f.Open || f.Closed || f.Order == "closing" || f.Order == "latest") && f.DeadlineKey == "" {
		return "", nil, errors.New("item filter: Open, Closed and the deadline orders need DeadlineKey")
	}
	if f.Open {
		add("NOT "+expiredSQL, expiredArgs(f.DeadlineKey, f.Now, f.Today)...)
	}
	if f.Closed {
		add(expiredSQL, expiredArgs(f.DeadlineKey, f.Now, f.Today)...)
		add("json_extract(items.extra, ?) >= ?", factPath(f.DeadlineKey)+".at", dateText(f.ClosedFrom))
	}
	return q, args, nil
}

// orderBy returns the ORDER BY clause of f and its arguments.
func (f ItemFilter) orderBy() (string, []any, error) {
	switch f.Order {
	case "":
		return " ORDER BY seen_at DESC, published DESC, items.id DESC", nil, nil
	case "closing", "latest":
		dir := "ASC"
		if f.Order == "latest" {
			dir = "DESC"
		}
		at := factPath(f.DeadlineKey) + ".at"
		return " ORDER BY json_extract(items.extra, ?) IS NULL, json_extract(items.extra, ?) " + dir + ", items.id", []any{at, at}, nil
	case "amount":
		if f.AmountKey == "" {
			return "", nil, errors.New("item filter: order amount needs AmountKey")
		}
		a := factPath(f.AmountKey)
		return ` ORDER BY CASE WHEN upper(json_extract(items.extra, ?)) = upper(?) THEN json_extract(items.extra, ?) END DESC NULLS LAST, items.id`,
			[]any{a + ".currency", f.AmountCurrency, a + ".amount"}, nil
	}
	return "", nil, fmt.Errorf("unknown item order %q", f.Order)
}

// Items returns matching items, newest SeenAt first, then newest Published
// (a replay stores many items at one SeenAt), then newest ID, or in
// f.Order.
func (s *Store) Items(f ItemFilter) ([]core.Item, error) {
	where, args, err := f.where()
	if err != nil {
		return nil, err
	}
	order, oargs, err := f.orderBy()
	if err != nil {
		return nil, err
	}
	limit := f.Limit
	if limit <= 0 {
		limit = -1 // SQLite: a negative LIMIT means no limit
	}
	cols := itemColumns
	if f.Light {
		cols = lightColumns
	}
	items, err := s.queryItems("SELECT "+cols+" FROM items"+where+order+" LIMIT ?", append(append(args, oargs...), limit)...)
	if err != nil || !f.WithMatches || len(items) == 0 {
		return items, err
	}
	ids := make([]int64, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	matches, err := s.MatchesOf(ids)
	if err != nil {
		return nil, err
	}
	for i := range items {
		items[i].Matches = matches[items[i].ID]
	}
	return items, nil
}

// Subjects returns the subjects of the stored items, by name, each with the
// name its newest item gives it.
func (s *Store) Subjects() ([]core.Subject, error) {
	rows, err := s.db().Query(`SELECT tech_id, name FROM (SELECT tech_id, coalesce(nullif(tech_name, ''), tech_id) AS name, max(id) FROM items GROUP BY tech_id)
		ORDER BY fold(name), tech_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.Subject
	for rows.Next() {
		var sub core.Subject
		if err := rows.Scan(&sub.ID, &sub.Name); err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

// Count returns how many items f selects (its Limit and order do not count).
func (s *Store) Count(f ItemFilter) (int, error) {
	where, args, err := f.where()
	if err != nil {
		return 0, err
	}
	var n int
	err = s.db().QueryRow("SELECT count(*) FROM items"+where, args...).Scan(&n)
	return n, err
}

// checkVerdict accepts "", core.VerdictRelevant and core.VerdictIrrelevant.
func checkVerdict(verdict string) error {
	switch verdict {
	case "", core.VerdictRelevant, core.VerdictIrrelevant:
		return nil
	}
	return fmt.Errorf("unknown verdict %q (want %s or %s)", verdict, core.VerdictRelevant, core.VerdictIrrelevant)
}

// SetVerdict stores a user verdict ("", core.VerdictRelevant or
// core.VerdictIrrelevant) given now. Returns ErrNotFound for unknown ids.
func (s *Store) SetVerdict(id int64, verdict string) error {
	return s.SetVerdictAt(id, verdict, time.Now())
}

// SetVerdictAt stores a user verdict given at at; "" deletes it. Returns
// ErrNotFound for unknown ids.
func (s *Store) SetVerdictAt(id int64, verdict string, at time.Time) error {
	if err := checkVerdict(verdict); err != nil {
		return err
	}
	return s.inTx(func(tx *sql.Tx) error {
		if err := itemExists(tx, id); err != nil {
			return err
		}
		if verdict == "" {
			_, err := tx.Exec("DELETE FROM verdicts WHERE item_id = ?", id)
			return err
		}
		_, err := tx.Exec(`INSERT INTO verdicts (item_id, verdict, at) VALUES (?, ?, ?)
			ON CONFLICT (item_id) DO UPDATE SET verdict = excluded.verdict, at = excluded.at`, id, verdict, formatTime(at))
		return err
	})
}

// SetFavourite marks the item as a favourite at at, or unmarks it.
// Returns ErrNotFound for unknown ids.
func (s *Store) SetFavourite(id int64, on bool, at time.Time) error {
	return s.inTx(func(tx *sql.Tx) error {
		if err := itemExists(tx, id); err != nil {
			return err
		}
		if !on {
			_, err := tx.Exec("DELETE FROM favourites WHERE item_id = ?", id)
			return err
		}
		_, err := tx.Exec("INSERT OR IGNORE INTO favourites (item_id, at) VALUES (?, ?)", id, formatTime(at))
		return err
	})
}

// CopyMarks copies item from's verdict (when verdict is set) and favourite
// (when favourite is set) to item to, each with the time it was given, so a
// verdict without a time stays without one. What from lacks is left alone on
// to. Returns ErrNotFound for an unknown to.
func (s *Store) CopyMarks(from, to int64, verdict, favourite bool) error {
	return s.inTx(func(tx *sql.Tx) error {
		if err := itemExists(tx, to); err != nil {
			return err
		}
		if verdict {
			if _, err := tx.Exec(`INSERT INTO verdicts (item_id, verdict, at) SELECT ?, verdict, at FROM verdicts WHERE item_id = ?
				ON CONFLICT (item_id) DO UPDATE SET verdict = excluded.verdict, at = excluded.at`, to, from); err != nil {
				return err
			}
		}
		if favourite {
			if _, err := tx.Exec(`INSERT INTO favourites (item_id, at) SELECT ?, at FROM favourites WHERE item_id = ?
				ON CONFLICT (item_id) DO UPDATE SET at = excluded.at`, to, from); err != nil {
				return err
			}
		}
		return nil
	})
}

// DeleteItem deletes an item with its keys, records, verdict, favourite,
// matches and organisation links. Returns ErrNotFound for unknown ids.
func (s *Store) DeleteItem(id int64) error {
	res, err := s.db().Exec("DELETE FROM items WHERE id = ?", id)
	if err != nil {
		return err
	}
	return checkFound(res, id)
}

// itemExists returns ErrNotFound when there is no item id.
func itemExists(tx *sql.Tx, id int64) error {
	var n int
	if err := tx.QueryRow("SELECT count(*) FROM items WHERE id = ?", id).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("item %d: %w", id, ErrNotFound)
	}
	return nil
}

// getItem runs a query for one item and maps no row to ErrNotFound.
func (s *Store) getItem(query string, args ...any) (*core.Item, error) {
	it, err := scanItem(s.db().QueryRow(query, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &it, nil
}

func (s *Store) queryItems(query string, args ...any) ([]core.Item, error) {
	rows, err := s.db().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var items []core.Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		items = append(items, it)
	}
	return items, rows.Err()
}

func scanItem(sc scanner) (core.Item, error) {
	var it core.Item
	var keys, extra, also string
	err := sc.Scan(&it.ID, &it.SourceKey, &it.SubjectID, &it.SubjectName, &it.GUID, &it.Title, &it.URL,
		&it.Text, timeCol{&it.Published}, &keys, &extra, &it.Level,
		timeCol{&it.SeenAt}, timeCol{&it.AlertAt}, timeCol{&it.SentAt}, &it.Verdict, &it.Favourite, &it.Reason, &also,
		&it.Kind, &it.Form, &it.Stage, &it.Lang)
	if err != nil {
		return it, err
	}
	if extra != "{}" {
		it.Extra = json.RawMessage(extra)
	}
	if err := json.Unmarshal([]byte(also), &it.Also); err != nil {
		return it, fmt.Errorf("item %d also: %w", it.ID, err)
	}
	if len(it.Also) == 0 {
		it.Also = nil
	}
	if err := json.Unmarshal([]byte(keys), &it.Keys); err != nil {
		return it, fmt.Errorf("item %d keys: %w", it.ID, err)
	}
	if len(it.Keys) == 0 {
		it.Keys = nil
	}
	return it, nil
}

// insertKeys adds the lookup rows for an item's keys.
func insertKeys(tx *sql.Tx, id int64, keys []string) error {
	for _, k := range keys {
		if normKey(k) == "" {
			continue
		}
		if _, err := tx.Exec("INSERT OR IGNORE INTO item_keys (key, item_id) VALUES (?, ?)", normKey(k), id); err != nil {
			return err
		}
	}
	return nil
}

// checkFound returns ErrNotFound when an update changed no row.
func checkFound(res sql.Result, id int64) error {
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return fmt.Errorf("item %d: %w", id, ErrNotFound)
	}
	return nil
}

func normKey(k string) string { return strings.ToUpper(strings.TrimSpace(k)) }

// encodeReports returns reports as a JSON array.
func encodeReports(reports []core.Report) string {
	if len(reports) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(reports)
	return string(b)
}

func encodeExtra(extra json.RawMessage) string {
	if len(extra) == 0 {
		return "{}"
	}
	return string(extra)
}

func encodeKeys(keys []string) string {
	if len(keys) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(keys) // cannot fail for []string
	return string(b)
}
