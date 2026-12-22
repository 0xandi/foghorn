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

// EnsureEntity returns the entity of organisation o: the one that has any
// of its ids, else the one with its name (folded) and country, else the one
// with its name and no country, else a new one. An o without a country is the
// only entity of its name, if there is just one. It adds the country and the
// ids the entity lacks; an id that already belongs to another entity stays
// there: two entities are never merged automatically.
func (s *Store) EnsureEntity(o core.Org, now time.Time) (int64, error) {
	name := strings.TrimSpace(o.Name)
	if name == "" {
		return 0, errors.New("organisation without a name")
	}
	country := strings.ToUpper(strings.TrimSpace(o.Country))
	var id int64
	err := s.inTx(func(tx *sql.Tx) error {
		var keys []string
		for _, k := range o.IDs {
			if k = entityKey(k); k != "" && !slices.Contains(keys, k) {
				keys = append(keys, k)
			}
		}
		for _, k := range keys {
			err := tx.QueryRow("SELECT entity_id FROM entity_keys WHERE key = ?", k).Scan(&id)
			if err == nil {
				break
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if id == 0 {
			err := tx.QueryRow(`SELECT id FROM entities WHERE name_key = ?1 AND (country IN (?2, '')
				OR ?2 = '' AND (SELECT count(*) FROM entities WHERE name_key = ?1) = 1)
				ORDER BY country != ?2, id LIMIT 1`, fold(name), country).Scan(&id)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if id == 0 {
			res, err := tx.Exec("INSERT INTO entities (name, name_key, country, created_at) VALUES (?, ?, ?, ?)",
				name, fold(name), country, formatTime(now))
			if err != nil {
				return err
			}
			if id, err = res.LastInsertId(); err != nil {
				return err
			}
		} else if country != "" {
			if _, err := tx.Exec("UPDATE entities SET country = ? WHERE id = ? AND country = ''", country, id); err != nil {
				return err
			}
		}
		for _, k := range keys {
			if _, err := tx.Exec("INSERT OR IGNORE INTO entity_keys (key, entity_id) VALUES (?, ?)", k, id); err != nil {
				return err
			}
		}
		return nil
	})
	return id, err
}

// Entity returns the entity id or ErrNotFound.
func (s *Store) Entity(id int64) (*core.Entity, error) {
	list, err := s.queryEntities("SELECT id, name, country, names, created_at FROM entities WHERE id = ?", id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, fmt.Errorf("entity %d: %w", id, ErrNotFound)
	}
	return &list[0], nil
}

// EntityFilter selects entities: Query is a part of a name (any of its
// names), Role a role it has in some item; Limit 0 = no limit.
type EntityFilter struct {
	Query, Role string
	Limit       int
}

// Entities returns the entities f selects, by name. One that no item names any
// more is left out.
func (s *Store) Entities(f EntityFilter) ([]core.Entity, error) {
	q := "SELECT id, name, country, names, created_at FROM entities WHERE 1"
	var args []any
	if query := fold(f.Query); query != "" {
		q += " AND (instr(name_key, ?) > 0 OR instr(fold(names), ?) > 0)"
		args = append(args, query, query)
	}
	q += " AND EXISTS (SELECT 1 FROM item_entities ie WHERE ie.entity_id = entities.id AND (? = '' OR ie.role = ?))"
	args = append(args, f.Role, f.Role)
	limit := f.Limit
	if limit <= 0 {
		limit = -1
	}
	return s.queryEntities(q+" ORDER BY name_key, id LIMIT ?", append(args, limit)...)
}

func (s *Store) queryEntities(query string, args ...any) ([]core.Entity, error) {
	rows, err := s.db().Query(query, args...)
	if err != nil {
		return nil, err
	}
	var out []core.Entity
	for rows.Next() {
		var e core.Entity
		var names string
		if err := rows.Scan(&e.ID, &e.Name, &e.Country, &names, timeCol{&e.CreatedAt}); err != nil {
			rows.Close()
			return nil, err
		}
		if err := json.Unmarshal([]byte(names), &e.Names); err != nil {
			rows.Close()
			return nil, fmt.Errorf("entity %d names: %w", e.ID, err)
		}
		if len(e.Names) == 0 {
			e.Names = nil
		}
		out = append(out, e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		keys, err := s.db().Query("SELECT key FROM entity_keys WHERE entity_id = ? ORDER BY key", out[i].ID)
		if err != nil {
			return nil, err
		}
		for keys.Next() {
			var k string
			if err := keys.Scan(&k); err != nil {
				keys.Close()
				return nil, err
			}
			out[i].IDs = append(out[i].IDs, k)
		}
		keys.Close()
		if err := keys.Err(); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// AddEntityName adds another name to an entity, found by Query too.
func (s *Store) AddEntityName(id int64, name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("empty name")
	}
	return s.inTx(func(tx *sql.Tx) error {
		var main, raw string
		err := tx.QueryRow("SELECT name, names FROM entities WHERE id = ?", id).Scan(&main, &raw)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("entity %d: %w", id, ErrNotFound)
		}
		if err != nil {
			return err
		}
		var names []string
		if err := json.Unmarshal([]byte(raw), &names); err != nil {
			return err
		}
		if strings.EqualFold(main, name) || slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, name) }) {
			return nil
		}
		b, _ := json.Marshal(append(names, name))
		_, err = tx.Exec("UPDATE entities SET names = ? WHERE id = ?", string(b), id)
		return err
	})
}

// SetItemEntities replaces the organisation links of an item. Links keep
// their order.
func (s *Store) SetItemEntities(itemID int64, links []core.ItemEntity) error {
	return s.inTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec("DELETE FROM item_entities WHERE item_id = ?", itemID); err != nil {
			return err
		}
		for _, l := range links {
			if _, err := tx.Exec("INSERT OR IGNORE INTO item_entities (item_id, entity_id, role) VALUES (?, ?, ?)",
				itemID, l.EntityID, l.Role); err != nil {
				return err
			}
		}
		return nil
	})
}

// ItemEntities returns the organisation links of an item with the entities'
// names and countries, in the order they were set.
func (s *Store) ItemEntities(itemID int64) ([]core.ItemEntity, error) {
	m, err := s.ItemEntitiesOf([]int64{itemID})
	return m[itemID], err
}

// ItemEntitiesOf returns the organisation links of several items by item id.
func (s *Store) ItemEntitiesOf(ids []int64) (map[int64][]core.ItemEntity, error) {
	rows, err := s.db().Query(`SELECT ie.item_id, ie.entity_id, ie.role, e.name, e.country FROM item_entities ie
		JOIN entities e ON e.id = ie.entity_id
		WHERE ie.item_id IN (SELECT value FROM json_each(?)) ORDER BY ie.item_id, ie.rowid`, idList(ids))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]core.ItemEntity{}
	for rows.Next() {
		var l core.ItemEntity
		if err := rows.Scan(&l.ItemID, &l.EntityID, &l.Role, &l.Name, &l.Country); err != nil {
			return nil, err
		}
		out[l.ItemID] = append(out[l.ItemID], l)
	}
	return out, rows.Err()
}

// EntityItem is an item linked to an entity, in a role.
type EntityItem struct {
	Item core.Item
	Role string
}

// EntityItems returns the items linked to an entity, in role ("" = any),
// newest first; limit 0 = no limit.
func (s *Store) EntityItems(entityID int64, role string, limit int) ([]EntityItem, error) {
	if limit <= 0 {
		limit = -1
	}
	rows, err := s.db().Query(`SELECT ie.item_id, ie.role FROM item_entities ie JOIN items ON items.id = ie.item_id
		WHERE ie.entity_id = ? AND (? = '' OR ie.role = ?)
		ORDER BY items.seen_at DESC, items.id DESC LIMIT ?`, entityID, role, role, limit)
	if err != nil {
		return nil, err
	}
	type link struct {
		id   int64
		role string
	}
	var links []link
	for rows.Next() {
		var l link
		if err := rows.Scan(&l.id, &l.role); err != nil {
			rows.Close()
			return nil, err
		}
		links = append(links, l)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]EntityItem, 0, len(links))
	for _, l := range links {
		it, err := s.Item(l.id)
		if err != nil {
			return nil, err
		}
		out = append(out, EntityItem{Item: *it, Role: l.role})
	}
	return out, nil
}

// EntityRoles counts the items an entity has each role in.
func (s *Store) EntityRoles(entityID int64) (map[string]int, error) {
	rows, err := s.db().Query("SELECT role, count(*) FROM item_entities WHERE entity_id = ? GROUP BY role", entityID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var role string
		var n int
		if err := rows.Scan(&role, &n); err != nil {
			return nil, err
		}
		out[role] = n
	}
	return out, rows.Err()
}
