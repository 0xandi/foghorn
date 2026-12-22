package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

const recordColumns = `id, item_id, subject_id, source_key, guid, title, url, text, lang, published, keys,
	facts, orgs, kind, form, stage, scope, level, reason, seen_at, updated_at`

func scanRecord(sc scanner) (core.Record, error) {
	var r core.Record
	var keys, facts, orgs, scope, level string
	err := sc.Scan(&r.ID, &r.ItemID, &r.SubjectID, &r.SourceKey, &r.GUID, &r.Title, &r.URL, &r.Text, &r.Lang,
		timeCol{&r.Published}, &keys, &facts, &orgs, &r.Kind, &r.Form, &r.Stage, &scope, &level, &r.Reason,
		timeCol{&r.SeenAt}, timeCol{&r.UpdatedAt})
	if err != nil {
		return r, err
	}
	r.Scope, r.Level = core.Scope(scope), core.Level(level)
	if facts != "{}" {
		r.Extra = json.RawMessage(facts)
	}
	if err := json.Unmarshal([]byte(keys), &r.Keys); err != nil {
		return r, fmt.Errorf("record %d keys: %w", r.ID, err)
	}
	if len(r.Keys) == 0 {
		r.Keys = nil
	}
	if err := json.Unmarshal([]byte(orgs), &r.Orgs); err != nil {
		return r, fmt.Errorf("record %d orgs: %w", r.ID, err)
	}
	if len(r.Orgs) == 0 {
		r.Orgs = nil
	}
	return r, nil
}

func encodeOrgs(orgs []core.Org) string {
	if len(orgs) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(orgs)
	return string(b)
}

// Record returns the record of (sourceKey, guid, subjectID) or ErrNotFound.
func (s *Store) Record(sourceKey, guid, subjectID string) (*core.Record, error) {
	r, err := scanRecord(s.db().QueryRow("SELECT "+recordColumns+" FROM records WHERE source_key = ? AND guid = ? AND subject_id = ?",
		sourceKey, guid, subjectID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// SaveRecord inserts r, or updates the record with the same (SourceKey,
// GUID, SubjectID). An insert needs ItemID and sets ID; a zero SeenAt or
// UpdatedAt is set to now. An update keeps the stored item, ID and SeenAt,
// and sets UpdatedAt to r.UpdatedAt only when the title, URL, text,
// published time, keys, facts, organisations, kind, form or stage changed;
// r gets the stored values back.
func (s *Store) SaveRecord(r *core.Record) error {
	now := time.Now()
	if r.SeenAt.IsZero() {
		r.SeenAt = now
	}
	if r.UpdatedAt.IsZero() {
		r.UpdatedAt = now
	}
	return s.inTx(func(tx *sql.Tx) error {
		old, err := scanRecord(tx.QueryRow("SELECT "+recordColumns+" FROM records WHERE source_key = ? AND guid = ? AND subject_id = ?",
			r.SourceKey, r.GUID, r.SubjectID))
		if errors.Is(err, sql.ErrNoRows) {
			if r.ItemID == 0 {
				return fmt.Errorf("record %s %s: no item", r.SourceKey, r.GUID)
			}
			res, err := tx.Exec(`INSERT INTO records (item_id, subject_id, source_key, guid, title, url, text, lang,
					published, keys, facts, orgs, kind, form, stage, scope, level, reason, seen_at, updated_at)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				r.ItemID, r.SubjectID, r.SourceKey, r.GUID, r.Title, r.URL, r.Text, r.Lang,
				formatTime(r.Published), encodeKeys(r.Keys), encodeExtra(r.Extra), encodeOrgs(r.Orgs),
				r.Kind, r.Form, r.Stage, string(r.Scope), string(r.Level), r.Reason, formatTime(r.SeenAt), formatTime(r.UpdatedAt))
			if err != nil {
				return err
			}
			r.ID, err = res.LastInsertId()
			return err
		}
		if err != nil {
			return err
		}
		changed := old.Title != r.Title || old.URL != r.URL || old.Text != r.Text || old.Lang != r.Lang ||
			!old.Published.Equal(r.Published) || encodeKeys(old.Keys) != encodeKeys(r.Keys) ||
			!sameJSON(encodeExtra(old.Extra), encodeExtra(r.Extra)) || encodeOrgs(old.Orgs) != encodeOrgs(r.Orgs) ||
			old.Kind != r.Kind || old.Form != r.Form || old.Stage != r.Stage
		updated := old.UpdatedAt
		if changed {
			updated = r.UpdatedAt
		}
		if _, err := tx.Exec(`UPDATE records SET title = ?, url = ?, text = ?, lang = ?, published = ?, keys = ?,
				facts = ?, orgs = ?, kind = ?, form = ?, stage = ?, scope = ?, level = ?, reason = ?, updated_at = ?
			WHERE id = ?`,
			r.Title, r.URL, r.Text, r.Lang, formatTime(r.Published), encodeKeys(r.Keys), encodeExtra(r.Extra),
			encodeOrgs(r.Orgs), r.Kind, r.Form, r.Stage, string(r.Scope), string(r.Level), r.Reason, formatTime(updated), old.ID); err != nil {
			return err
		}
		r.ID, r.ItemID, r.SeenAt, r.UpdatedAt = old.ID, old.ItemID, old.SeenAt, updated
		return nil
	})
}

// sameJSON compares two JSON texts by value.
func sameJSON(a, b string) bool {
	if a == b {
		return true
	}
	var x, y any
	if json.Unmarshal([]byte(a), &x) != nil || json.Unmarshal([]byte(b), &y) != nil {
		return false
	}
	ja, _ := json.Marshal(x)
	jb, _ := json.Marshal(y)
	return string(ja) == string(jb)
}

func (s *Store) queryRecords(query string, args ...any) ([]core.Record, error) {
	rows, err := s.db().Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []core.Record
	for rows.Next() {
		r, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Records returns the records of an item, in seen_at and id order.
func (s *Store) Records(itemID int64) ([]core.Record, error) {
	return s.queryRecords("SELECT "+recordColumns+" FROM records WHERE item_id = ? ORDER BY seen_at, id", itemID)
}

// idList encodes ids for json_each.
func idList(ids []int64) string {
	if len(ids) == 0 {
		return "[]"
	}
	b, _ := json.Marshal(ids)
	return string(b)
}

// RecordsOf returns the records of several items by item id, each in
// seen_at and id order.
func (s *Store) RecordsOf(itemIDs []int64) (map[int64][]core.Record, error) {
	recs, err := s.queryRecords("SELECT "+recordColumns+" FROM records WHERE item_id IN (SELECT value FROM json_each(?)) ORDER BY seen_at, id",
		idList(itemIDs))
	if err != nil {
		return nil, err
	}
	out := map[int64][]core.Record{}
	for _, r := range recs {
		out[r.ItemID] = append(out[r.ItemID], r)
	}
	return out, nil
}

// ItemSources returns the distinct source keys of the records of each item,
// in record order.
func (s *Store) ItemSources(itemIDs []int64) (map[int64][]string, error) {
	rows, err := s.db().Query(`SELECT item_id, source_key FROM records WHERE item_id IN (SELECT value FROM json_each(?))
		ORDER BY seen_at, id`, idList(itemIDs))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]string{}
	for rows.Next() {
		var id int64
		var key string
		if err := rows.Scan(&id, &key); err != nil {
			return nil, err
		}
		if !slices.Contains(out[id], key) {
			out[id] = append(out[id], key)
		}
	}
	return out, rows.Err()
}

// MoveRecords moves records to another item.
func (s *Store) MoveRecords(recordIDs []int64, itemID int64) error {
	_, err := s.db().Exec("UPDATE records SET item_id = ? WHERE id IN (SELECT value FROM json_each(?))", itemID, idList(recordIDs))
	return err
}

// AddSplit records that the records a and b are not the same item.
func (s *Store) AddSplit(a, b int64, at time.Time) error {
	if a == b {
		return fmt.Errorf("record %d split from itself", a)
	}
	_, err := s.db().Exec("INSERT OR IGNORE INTO splits (record_a, record_b, at) VALUES (?, ?, ?)", min(a, b), max(a, b), formatTime(at))
	return err
}

// SplitPartners returns the ids of the other items that hold records split
// from this item's records, in id order.
func (s *Store) SplitPartners(itemID int64) ([]int64, error) {
	rows, err := s.db().Query(`SELECT DISTINCT r2.item_id FROM splits sp
		JOIN records r1 ON r1.id IN (sp.record_a, sp.record_b)
		JOIN records r2 ON r2.id IN (sp.record_a, sp.record_b) AND r2.id != r1.id
		WHERE r1.item_id = ? AND r2.item_id != ? ORDER BY r2.item_id`, itemID, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SplitFrom reports whether any record of the item is split from any record
// of sourceKey.
func (s *Store) SplitFrom(itemID int64, sourceKey string) (bool, error) {
	var n int
	err := s.db().QueryRow(`SELECT count(*) FROM splits sp
		JOIN records r1 ON r1.id IN (sp.record_a, sp.record_b)
		JOIN records r2 ON r2.id IN (sp.record_a, sp.record_b) AND r2.id != r1.id
		WHERE r1.item_id = ? AND r2.source_key = ?`, itemID, sourceKey).Scan(&n)
	return n > 0, err
}

// RemoveSplits deletes the splits between records of the given items.
func (s *Store) RemoveSplits(itemIDs []int64) error {
	list := idList(itemIDs)
	_, err := s.db().Exec(`DELETE FROM splits
		WHERE record_a IN (SELECT id FROM records WHERE item_id IN (SELECT value FROM json_each(?)))
		AND record_b IN (SELECT id FROM records WHERE item_id IN (SELECT value FROM json_each(?)))`, list, list)
	return err
}

// ItemsByKeys returns every item of subjectID that shares any of keys
// (case-insensitive), oldest first.
func (s *Store) ItemsByKeys(subjectID string, keys []string) ([]core.Item, error) {
	upper := make([]string, 0, len(keys))
	for _, k := range keys {
		if k = normKey(k); k != "" {
			upper = append(upper, k)
		}
	}
	if len(upper) == 0 {
		return nil, nil
	}
	list, _ := json.Marshal(upper)
	return s.queryItems(`SELECT `+itemColumns+` FROM items
		WHERE tech_id = ? AND id IN (
			SELECT item_id FROM item_keys WHERE key IN (SELECT value FROM json_each(?)))
		ORDER BY seen_at, id`, subjectID, string(list))
}

// entityKey normalises an organisation id: upper case, no spaces.
func entityKey(id string) string {
	return strings.ToUpper(strings.Join(strings.Fields(id), ""))
}
