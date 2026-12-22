package engine

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/match"
	"github.com/0xandi/foghorn/kit/store"
)

// activeSearches returns the searches that are neither paused nor deleted,
// by id.
func activeSearches(db *store.Store) ([]core.Search, error) {
	all, err := db.Searches()
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(s core.Search) bool { return s.Paused }), nil
}

// scope is the scope of source key as its poller describes it; platform
// when it does not.
func (r *Run) scope(key string) core.Scope {
	if info, ok := r.infos[key]; ok && info.Scope != "" {
		return info.Scope
	}
	return core.ScopePlatform
}

// saveRecord is Save. post is nil, or, when a feed edited a post it gave
// before, that post's record as stored:
//  1. The entry's own record (sourceKey, GUID, subject), if there is one,
//     names the item. Else, with keys, the oldest item sharing one that
//     already holds a record of sourceKey, or else the oldest one none of
//     whose records was split from a record of sourceKey. Else a new item.
//     With Flavour.Keyed an entry with keys goes to the oldest item sharing
//     one that is not split from sourceKey, also when its own record sits in
//     another item: that record is updated where it is, and its item is left
//     alone.
//  2. The record is stored with level and reason, the poller's rating.
//  3. An existing item takes the entry's keys, Engine.Merge folds the entry
//     in, and the item takes its title, link and text (its own record) or a
//     report of it (another one).
//  4. The records resolve the item's facts (Flavour.Resolve), its language
//     and its organisations.
//  5. The active searches match it and decide the level (told). An expired
//     item stays drop. Levels only go up (Raise).
//
// An edited post of a Keyed app brings no keys and no Merge. One that was
// merged into another item changes only its record and what the item
// resolves from its records, never the level. One that raises its item is
// news: SeenAt becomes now, so the next digest has it.
func (r *Run) saveRecord(db *store.Store, sourceKey string, sub core.Subject, en core.Entry, level core.Level, reason string, post *core.Record) error {
	f := r.f
	var it *core.Item
	if f.Keyed && post == nil {
		var err error
		if it, err = oldestItem(db, sub.ID, sourceKey, en.Keys); err != nil {
			return err
		}
	}
	if it == nil {
		rec, err := db.Record(sourceKey, en.GUID, sub.ID)
		switch {
		case err == nil:
			if it, err = db.Item(rec.ItemID); err != nil {
				return err
			}
		case !errors.Is(err, store.ErrNotFound):
			return err
		default:
			if it, err = pickItem(db, sub.ID, sourceKey, en.Keys); err != nil {
				return err
			}
		}
	}
	isNew := it == nil
	if isNew {
		it = &core.Item{SourceKey: sourceKey, SubjectID: sub.ID, SubjectName: sub.Name, Entry: en, Level: core.LevelDrop, SeenAt: r.Now}
		if err := db.InsertItem(it); err != nil {
			return err
		}
	}
	nr := core.Record{ItemID: it.ID, SubjectID: sub.ID, SourceKey: sourceKey, Entry: en, Scope: r.scope(sourceKey),
		Level: level, Reason: reason, SeenAt: r.Now, UpdatedAt: r.Now}
	if err := db.SaveRecord(&nr); err != nil {
		return err
	}
	own := sourceKey == it.SourceKey && en.GUID == it.GUID
	again := ""
	if !isNew {
		if post == nil || !f.Keyed {
			mergeKeys(it, en)
		}
		if r.e.Merge != nil && (post == nil || !f.Keyed && own) {
			again = r.e.Merge(it, en)
		}
		if own {
			it.Title, it.URL, it.Text = en.Title, en.URL, en.Text // an updated record
		} else if post == nil {
			AddReport(it, sourceKey, en, r.Now)
		}
	}
	recs, links, err := refresh(db, f, it, r.Now)
	if err != nil {
		return err
	}
	// The searches are read in this transaction, not once per poll: a
	// search saved, changed or deleted while the poll runs (serve's web page
	// shares the store) counts from the next item on, and its Rematch, which
	// waits for this transaction, covers the items stored before.
	found, err := findItem(db, f, *it, recs, links, r.Now)
	if err != nil {
		return err
	}
	asRated := slices.ContainsFunc(found, func(m finding) bool { return m.search.AsRated })
	tell := own || post == nil
	if post != nil && asRated && en.Title == post.Title && en.Text == post.Text {
		// Only the link or the facts changed: that is no new rating.
		tell = false
		nr.Level, nr.Reason = post.Level, post.Reason
		if err := db.SaveRecord(&nr); err != nil {
			return err
		}
	}
	if tell {
		lvl, why := told(f, *it, recs, found, level, reason, post != nil)
		if f.Expired(*it, r.Now) {
			lvl = core.LevelDrop
		}
		if isNew && asRated {
			it.Reason = reason // why it stays drop, if it does
		}
		if post != nil && lvl.Rank() > it.Level.Rank() {
			it.SeenAt = r.Now
		}
		r.Raise(it, lvl, why)
	}
	if again != "" {
		r.AlertAgain(it, again)
	}
	if err := db.UpdateItem(it); err != nil {
		return err
	}
	if isNew {
		r.created[it.Level]++
	}
	return nil
}

// finding is a search that matches an item, and where.
type finding struct {
	search core.Search
	hit    core.Hit
}

// findItem runs the active searches over an item, stores its matches and
// returns them, by search id.
func findItem(db *store.Store, f *core.Flavour, it core.Item, recs []core.Record, links []core.ItemEntity, now time.Time) ([]finding, error) {
	searches, err := activeSearches(db)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, len(searches))
	hits := map[int64]core.Hit{}
	var found []finding
	doc := match.DocOf(f, it, sourcesOf(recs), links)
	for i, s := range searches {
		ids[i] = s.ID
		if h, ok := match.Match(f, s, doc, now); ok {
			hits[s.ID] = h
			found = append(found, finding{s, h})
		}
	}
	return found, db.SetItemMatches(it.ID, ids, hits, now)
}

// told is the level the searches that found an item give it, and why. A
// search AsRated gives exactly the entry's rating, level and reason. Any
// other search gives a level by its Notify: now is alert when the highest
// rating of the item's records and the entry is alert, else digest; summary
// is digest; never is drop. The highest level wins, and AsRated wins a tie.
func told(f *core.Flavour, it core.Item, recs []core.Record, found []finding, level core.Level, reason string, edited bool) (core.Level, string) {
	lvl, why := core.LevelDrop, ""
	rating := level
	for _, rc := range recs {
		if rc.Level.Rank() > rating.Rank() {
			rating = rc.Level
		}
	}
	for _, m := range found {
		if m.search.AsRated {
			lvl, why = level, reason
			if edited {
				why = "edited post: " + reason
			}
			break
		}
	}
	for _, m := range found {
		l := core.LevelDrop
		switch {
		case m.search.AsRated:
		case m.search.Notify == core.NotifyNow && rating == core.LevelAlert:
			l = core.LevelAlert
		case m.search.Notify == core.NotifyNow, m.search.Notify == core.NotifySummary:
			l = core.LevelDigest
		}
		if l.Rank() > lvl.Rank() {
			lvl, why = l, m.search.Name+": "+match.Phrase(f, m.search, it, m.hit)
		}
	}
	return lvl, why
}

// oldestItem returns the oldest item of subjectID that shares one of keys
// and none of whose records was split from a record of sourceKey, or nil.
func oldestItem(db *store.Store, subjectID, sourceKey string, keys []string) (*core.Item, error) {
	cands, err := db.ItemsByKeys(subjectID, keys)
	if err != nil {
		return nil, err
	}
	for i, c := range cands {
		split, err := db.SplitFrom(c.ID, sourceKey)
		if err != nil {
			return nil, err
		}
		if !split {
			return &cands[i], nil
		}
	}
	return nil, nil
}

// pickItem chooses the item an entry with keys joins (saveRecord step 1).
func pickItem(db *store.Store, subjectID, sourceKey string, keys []string) (*core.Item, error) {
	cands, err := db.ItemsByKeys(subjectID, keys)
	if err != nil || len(cands) == 0 {
		return nil, err
	}
	ids := make([]int64, len(cands))
	for i, c := range cands {
		ids[i] = c.ID
	}
	srcs, err := db.ItemSources(ids)
	if err != nil {
		return nil, err
	}
	for i, c := range cands {
		if slices.Contains(srcs[c.ID], sourceKey) {
			return &cands[i], nil
		}
	}
	return oldestItem(db, subjectID, sourceKey, keys)
}

// sourcesOf lists the distinct source keys of records, in their order.
func sourcesOf(recs []core.Record) []string {
	var out []string
	for _, r := range recs {
		if !slices.Contains(out, r.SourceKey) {
			out = append(out, r.SourceKey)
		}
	}
	return out
}

// refresh resolves an item from its records: its facts, kind, form and stage
// (Flavour.Resolve), its language (the first one stated, organisation
// scope first) and its organisation links. It changes it but does not store
// it; the links are stored. It returns the records and the stored links,
// with the entities' names.
func refresh(db *store.Store, f *core.Flavour, it *core.Item, now time.Time) ([]core.Record, []core.ItemEntity, error) {
	recs, err := db.Records(it.ID)
	if err != nil {
		return nil, nil, err
	}
	if len(recs) == 0 {
		// A post grouped before records, for example: what the item holds
		// is all there is.
		links, err := db.ItemEntities(it.ID)
		return nil, links, err
	}
	f.Resolve(it, recs, nil)
	it.Lang = ""
	for _, own := range []bool{true, false} {
		for _, rc := range recs {
			if it.Lang == "" && rc.Lang != "" && (rc.Scope == core.ScopeOrganisation) == own {
				it.Lang = rc.Lang
			}
		}
	}
	var links []core.ItemEntity
	for _, rc := range recs {
		for _, o := range rc.Orgs {
			if strings.TrimSpace(o.Name) == "" {
				continue
			}
			id, err := db.EnsureEntity(o, now)
			if err != nil {
				return nil, nil, err
			}
			if !slices.ContainsFunc(links, func(l core.ItemEntity) bool { return l.EntityID == id && l.Role == o.Role }) {
				links = append(links, core.ItemEntity{ItemID: it.ID, EntityID: id, Role: o.Role, Name: o.Name, Country: o.Country})
			}
		}
	}
	if err := db.SetItemEntities(it.ID, links); err != nil {
		return nil, nil, err
	}
	// Match with the stored entities' names, as Rematch and Preview do: an
	// entity found by id keeps the name it was stored under.
	if links, err = db.ItemEntities(it.ID); err != nil {
		return nil, nil, err
	}
	return recs, links, nil
}

// itemKeys is the union of the records' keys, in record order.
func itemKeys(recs []core.Record) []string {
	var keys []string
	for _, rc := range recs {
		for _, k := range rc.Keys {
			if !slices.ContainsFunc(keys, func(have string) bool { return strings.EqualFold(have, k) }) {
				keys = append(keys, k)
			}
		}
	}
	return keys
}

// Split separates an item whose records come from several sources into one
// item per source key. The records of the item's own source stay; each other
// source's records move to a new item that copies the level, alert and sent
// times (so nothing is sent again), the verdict and the favourite, the
// PolicyKeep facts its own record does not state, and the reports of sources
// without a record here: whose they are is not known. The records of different
// sources are marked as split, so later reads keep them apart. It returns the
// item ids, the original first.
func Split(db *store.Store, f *core.Flavour, itemID int64, now time.Time) ([]int64, error) {
	var out []int64
	err := db.Tx(func(tx *store.Store) error {
		it, err := tx.Item(itemID)
		if err != nil {
			return err
		}
		recs, err := tx.Records(itemID)
		if err != nil {
			return err
		}
		var order []string
		groups := map[string][]core.Record{}
		own := ""
		for _, rc := range recs {
			if _, ok := groups[rc.SourceKey]; !ok {
				order = append(order, rc.SourceKey)
			}
			groups[rc.SourceKey] = append(groups[rc.SourceKey], rc)
			if rc.SourceKey == it.SourceKey && rc.GUID == it.GUID {
				own = rc.SourceKey
			}
		}
		if len(order) < 2 {
			return errors.New("This item has only one source.")
		}
		if own == "" {
			own = order[0]
			if _, ok := groups[it.SourceKey]; ok {
				own = it.SourceKey
			}
		}
		out = []int64{it.ID}
		for _, key := range order {
			if key == own {
				continue
			}
			g := groups[key]
			first := g[0]
			seen := first.SeenAt
			for _, rc := range g {
				if rc.SeenAt.Before(seen) {
					seen = rc.SeenAt
				}
			}
			n := core.Item{SourceKey: key, SubjectID: it.SubjectID, SubjectName: it.SubjectName,
				Entry: core.Entry{GUID: first.GUID, Title: first.Title, URL: first.URL, Text: first.Text,
					Published: first.Published, Keys: itemKeys(g), Extra: first.Extra},
				Level: it.Level, Reason: it.Reason, SeenAt: seen, AlertAt: it.AlertAt, SentAt: it.SentAt}
			keepFacts(f, &n.Entry, it.Entry)
			for _, rep := range it.Also {
				if _, ok := groups[rep.Source]; rep.Source == key || !ok {
					n.Also = append(n.Also, rep)
				}
			}
			if err := tx.InsertItem(&n); err != nil {
				return err
			}
			// The verdict and favourite keep the times they were given.
			if err := tx.CopyMarks(it.ID, n.ID, true, true); err != nil {
				return err
			}
			var moved []int64
			for _, rc := range g {
				moved = append(moved, rc.ID)
			}
			if err := tx.MoveRecords(moved, n.ID); err != nil {
				return err
			}
			out = append(out, n.ID)
		}
		for i, a := range recs {
			for _, b := range recs[i+1:] {
				if a.SourceKey != b.SourceKey {
					if err := tx.AddSplit(a.ID, b.ID, now); err != nil {
						return err
					}
				}
			}
		}
		it.Also = slices.DeleteFunc(it.Also, func(rep core.Report) bool {
			_, ok := groups[rep.Source]
			return ok && rep.Source != own
		})
		for _, id := range out {
			cur := it
			if id != it.ID {
				if cur, err = tx.Item(id); err != nil {
					return err
				}
			}
			if err := rebuild(tx, f, cur, nil, now); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// keepFacts gives en the PolicyKeep facts it lacks from other: no record
// brings them back, since a poller may have set them on the item only.
func keepFacts(f *core.Flavour, en *core.Entry, other core.Entry) {
	for _, fa := range f.Facts {
		if fa.Policy != core.PolicyKeep {
			continue
		}
		if _, ok := core.FactOf[json.RawMessage](core.Item{Entry: *en}, fa.Key); ok {
			continue
		}
		if v, ok := core.FactOf[json.RawMessage](core.Item{Entry: other}, fa.Key); ok {
			core.SetFact(en, fa.Key, v)
		}
	}
}

// rebuild refreshes an item from its records, rebuilds its keys and its
// matches, and stores it. keep are keys it has besides those of its records.
func rebuild(db *store.Store, f *core.Flavour, it *core.Item, keep []string, now time.Time) error {
	recs, links, err := refresh(db, f, it, now)
	if err != nil {
		return err
	}
	it.Keys = keep
	mergeKeys(it, core.Entry{Keys: itemKeys(recs)})
	if _, err := findItem(db, f, *it, recs, links, now); err != nil {
		return err
	}
	return db.UpdateItem(it)
}

// Unsplit merges an item with every item it was split from, again and
// again, into the one with the lowest id, and returns that id. The merged
// item keeps its own verdict (else the first one by id), is a favourite if
// any was, and takes the highest level and the latest alert and sent times, so
// nothing is sent for it, except an alert that was still to be sent.
func Unsplit(db *store.Store, f *core.Flavour, itemID int64, now time.Time) (int64, error) {
	var target int64
	err := db.Tx(func(tx *store.Store) error {
		set := []int64{itemID}
		for i := 0; i < len(set); i++ {
			partners, err := tx.SplitPartners(set[i])
			if err != nil {
				return err
			}
			for _, p := range partners {
				if !slices.Contains(set, p) {
					set = append(set, p)
				}
			}
		}
		slices.Sort(set)
		target = set[0]
		items := make([]*core.Item, len(set))
		for i, id := range set {
			it, err := tx.Item(id)
			if err != nil {
				return err
			}
			items[i] = it
		}
		if err := tx.RemoveSplits(set); err != nil {
			return err
		}
		t := items[0]
		// The verdict and favourite are copied with the times they were
		// given, before the other items are deleted.
		verdictFrom, favFrom := int64(0), int64(0)
		for _, it := range items {
			if verdictFrom == 0 && it.Verdict != "" {
				verdictFrom = it.ID
			}
			if favFrom == 0 && it.Favourite {
				favFrom = it.ID
			}
		}
		if verdictFrom != 0 && verdictFrom != t.ID {
			if err := tx.CopyMarks(verdictFrom, t.ID, true, false); err != nil {
				return err
			}
		}
		if favFrom != 0 && favFrom != t.ID {
			if err := tx.CopyMarks(favFrom, t.ID, false, true); err != nil {
				return err
			}
		}
		var due *core.Item // the latest alert that is still to be sent
		for _, it := range items {
			if it.Level == core.LevelAlert && it.SentAt.Before(it.AlertAt) && !it.AlertAt.Before(now.Add(-retryWindow)) &&
				(due == nil || it.AlertAt.After(due.AlertAt)) {
				due = it
			}
		}
		var sent time.Time // the latest one; with an alert due, the latest before that
		for _, it := range items {
			if it.SentAt.After(sent) && (due == nil || it.SentAt.Before(due.AlertAt)) {
				sent = it.SentAt
			}
		}
		t.SentAt = sent
		if due != nil {
			t.Level, t.Reason, t.AlertAt = due.Level, due.Reason, due.AlertAt
		}
		for _, it := range items {
			if it.Level.Rank() > t.Level.Rank() {
				t.Level, t.Reason = it.Level, it.Reason
			}
			if due == nil && it.AlertAt.After(t.AlertAt) {
				t.AlertAt = it.AlertAt
			}
			keepFacts(f, &t.Entry, it.Entry)
			for _, rep := range it.Also {
				if !slices.ContainsFunc(t.Also, func(have core.Report) bool { return have.Source == rep.Source && have.Title == rep.Title }) {
					t.Also = append(t.Also, rep)
				}
			}
			if it.ID == t.ID {
				continue
			}
			recs, err := tx.Records(it.ID)
			if err != nil {
				return err
			}
			var moved []int64
			for _, rc := range recs {
				moved = append(moved, rc.ID)
			}
			if err := tx.MoveRecords(moved, t.ID); err != nil {
				return err
			}
			if err := tx.DeleteItem(it.ID); err != nil {
				return err
			}
		}
		return rebuild(tx, f, t, nil, now)
	})
	return target, err
}

// batch is how many items Rematch reads records and links for at once.
const batch = 500

// eachDoc calls fn with every item f selects and its Doc.
func eachDoc(db *store.Store, f *core.Flavour, filter store.ItemFilter, fn func(it core.Item, d match.Doc)) error {
	filter.MinLevel, filter.Light = core.LevelDrop, true
	items, err := db.Items(filter)
	if err != nil {
		return err
	}
	for from := 0; from < len(items); from += batch {
		part := items[from:min(from+batch, len(items))]
		ids := make([]int64, len(part))
		for i, it := range part {
			ids[i] = it.ID
		}
		srcs, err := db.ItemSources(ids)
		if err != nil {
			return err
		}
		links, err := db.ItemEntitiesOf(ids)
		if err != nil {
			return err
		}
		for _, it := range part {
			fn(it, match.DocOf(f, it, srcs[it.ID], links[it.ID]))
		}
	}
	return nil
}

// Rematch rebuilds the matches of one search over every item, expired ones
// included, and returns how many it matched. It never changes a level and
// never notifies. A deleted search loses its matches. Of a search for one
// subject it reads only that subject's items.
func Rematch(db *store.Store, f *core.Flavour, searchID int64, now time.Time) (int, error) {
	s, err := db.Search(searchID)
	if err != nil {
		return 0, err
	}
	hits := map[int64]core.Hit{}
	if s.DeletedAt.IsZero() {
		filter := store.ItemFilter{}
		if len(s.Subjects) == 1 {
			filter.SubjectID = s.Subjects[0]
		}
		err = eachDoc(db, f, filter, func(it core.Item, d match.Doc) {
			if h, ok := match.Match(f, *s, d, now); ok {
				hits[it.ID] = h
			}
		})
		if err != nil {
			return 0, err
		}
	}
	return len(hits), db.SetMatches(searchID, hits, now)
}

// PreviewResult is what a search would find among the open items.
type PreviewResult struct {
	Open  int          // open (not expired) items considered
	Count int          // of those, the ones it finds
	Hits  []PreviewHit // newest first, at most the limit
}

// PreviewHit is an item a search would find, and why. Item holds only what
// matching reads (title, text, language, facts, kind, form, stage).
type PreviewHit struct {
	Item core.Item
	Hit  core.Hit
}

// Today is today's calendar date in loc at 00:00 UTC, as ItemFilter.Today
// and core.Date want it.
func Today(now time.Time, loc *time.Location) time.Time {
	y, m, d := now.In(loc).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

// Preview runs search s, saved or not, over the open items, and stores
// nothing.
func Preview(db *store.Store, f *core.Flavour, s core.Search, now time.Time, limit int) (PreviewResult, error) {
	var res PreviewResult
	filter := store.ItemFilter{}
	if f.Deadline != "" {
		filter = store.ItemFilter{DeadlineKey: f.Deadline, Open: true, Now: now, Today: Today(now, f.Loc())}
	}
	err := eachDoc(db, f, filter, func(it core.Item, d match.Doc) {
		res.Open++
		if h, ok := match.Match(f, s, d, now); ok {
			res.Count++
			if len(res.Hits) < limit {
				res.Hits = append(res.Hits, PreviewHit{Item: it, Hit: h})
			}
		}
	})
	return res, err
}

// Diffs returns what the records of an item disagree on, with each source
// named by name and each value formatted.
func Diffs(db *store.Store, f *core.Flavour, it core.Item, name func(string) string) ([]core.Diff, error) {
	recs, err := db.Records(it.ID)
	if err != nil {
		return nil, fmt.Errorf("records of item %d: %w", it.ID, err)
	}
	cp := it
	cp.Extra = append([]byte(nil), it.Extra...)
	return f.Resolve(&cp, recs, name), nil
}

// syncSearches brings the stored managed searches in line with want: it adds
// the missing, updates the changed and deletes those not in want (not when
// want is incomplete). A search it added or changed is rematched. It never
// touches the user's searches or an item's level, and sends nothing.
func syncSearches(db *store.Store, f *core.Flavour, want []core.Search, incomplete bool, now time.Time) error {
	all, err := db.Searches()
	if err != nil {
		return err
	}
	have := map[string]core.Search{}
	for _, s := range all {
		if s.Managed != "" {
			have[s.Managed] = s
		}
	}
	seen := map[string]bool{}
	for _, s := range want {
		if s.Managed == "" || seen[s.Managed] {
			return fmt.Errorf("search %q of the app: its Managed key %q is empty or used twice", s.Name, s.Managed)
		}
		seen[s.Managed] = true
		s.Clean()
		if err := match.Check(s); err != nil {
			return fmt.Errorf("search %q of the app: %w", s.Name, err)
		}
		old := have[s.Managed] // zero when missing
		s.ID, s.CreatedAt, s.UpdatedAt, s.DeletedAt = old.ID, old.CreatedAt, old.UpdatedAt, old.DeletedAt
		if s.ID != 0 && reflect.DeepEqual(s, old) {
			continue
		}
		err := db.Tx(func(tx *store.Store) error {
			if err := tx.SaveManaged(&s, now); err != nil {
				return err
			}
			_, err := Rematch(tx, f, s.ID, now)
			return err
		})
		if err != nil {
			return err
		}
	}
	if incomplete {
		return nil
	}
	for key, s := range have {
		if !seen[key] {
			if err := db.DeleteManaged(s.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

// upgradeKey is the meta key that holds the version of the last Upgrade.
// Databases of an engine before versions hold a time there: version 1.
const upgradeKey = "flavour-upgrade"

// upgraded reads the version of the last Upgrade, 0 for none.
func upgraded(db *store.Store) (int, error) {
	v, err := db.Meta(upgradeKey)
	if err != nil || v == "" {
		return 0, err
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 1, nil
	}
	return n, nil
}

// Upgrade runs f.Upgrade over every item when the database was last
// upgraded to a lower version than f.UpgradeVersion, and rebuilds the items
// it changed: facts, kind, stage, organisations and matches. An item keeps
// its keys, and its level, reason and times whatever the hook does. Without
// f.Upgrade it does nothing.
func Upgrade(db *store.Store, f *core.Flavour, now time.Time) error {
	if f == nil || f.Upgrade == nil {
		return nil
	}
	want := max(f.UpgradeVersion, 1)
	if have, err := upgraded(db); err != nil || have >= want {
		return err
	}
	return db.Tx(func(tx *store.Store) error {
		if have, err := upgraded(tx); err != nil || have >= want {
			return err // another process upgraded meanwhile
		}
		items, err := tx.Items(store.ItemFilter{MinLevel: core.LevelDrop})
		if err != nil {
			return err
		}
		for _, it := range items {
			recs, err := tx.Records(it.ID)
			if err != nil {
				return err
			}
			old := it
			if !f.Upgrade(&it, recs) {
				continue
			}
			it.Level, it.Reason, it.SeenAt, it.AlertAt, it.SentAt = old.Level, old.Reason, old.SeenAt, old.AlertAt, old.SentAt
			for i := range recs {
				if err := tx.SaveRecord(&recs[i]); err != nil {
					return err
				}
			}
			if err := rebuild(tx, f, &it, old.Keys, now); err != nil {
				return err
			}
		}
		return tx.SetMeta(upgradeKey, strconv.Itoa(want))
	})
}
