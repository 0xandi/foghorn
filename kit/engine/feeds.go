package engine

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/0xandi/foghorn/kit/config"
	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/sources"
	"github.com/0xandi/foghorn/kit/store"
)

// LevelFunc decides the level of an entry from src and says why. Nil rates
// every entry alert, so only the searches decide what is told, and how.
type LevelFunc func(en core.Entry, src core.Source, now time.Time) (core.Level, string)

func (f LevelFunc) rate(en core.Entry, src core.Source, now time.Time) (core.Level, string) {
	if f == nil {
		return core.LevelAlert, ""
	}
	return f(en, src, now)
}

// Feeds polls the rss, page and exec sources of its subjects, each under the
// state key Source.Key(subject id). A page source is read like a feed: its
// list of links are its entries (sources.Client.FetchPage).
//
// A source is skipped while SkipUntil is in the future. Its entries are
// handled in one pass, oldest first, in one transaction with the source's
// state, so a poll that stops halfway stores nothing of the source. An entry
// with a stored record (same source, GUID and subject) is a post seen before:
// posts get edited, so when its title, text, link or facts changed its record
// follows, and it is levelled once, like a new post (so an old post stays
// capped); if that ranks higher the item takes the new level and SeenAt now
// so the next digest has it. Where the poller's rating decides
// (core.Search.AsRated), only a changed title or text is levelled. Any other entry is new unless its GUID was seen, or it is the
// source's first poll (BaselineAt zero) and Since is unset or after its
// Published, or, after the first poll, the source recorded a post with its
// link and title under another GUID (Store.SeenPost: a feed that changed its
// post ids). A new entry is levelled with Level, then capped (MaxAge),
// grouped (GroupWithin) or stored as an item, drop items too. Every entry is
// then recorded as seen, with its latest link and title.
//
// An entry that states no kind gets its source's (Source.Kind), and one of an
// organisation-scope source its organisation (Run.OwnOrg).
type Feeds struct {
	Subjects []core.Subject
	// Parse, if set, reads more out of an entry before anything else looks at
	// it: facts, organisations or keys that stand in its title or text.
	Parse func(src core.Source, en *core.Entry)
	Level LevelFunc
	// MaxAge caps an entry at digest, after the source's first poll, when it
	// was published longer ago: a feed that changes its post ids makes every
	// post look new. A level set by the source itself is not capped. 0 = no cap.
	MaxAge time.Duration
	// GroupWithin attaches an alert-level entry without keys to the newest
	// alert item of the same source and subject seen less than this ago, if
	// there is one: it becomes a report in that item's Also, and the item is
	// alerted again, and it gets no record. One incident brings several posts
	// in a few days. 0 = off. It goes by Level's rating, before any search:
	// set it only where a search AsRated covers the subject, or posts that no
	// search wants are attached to items that one does.
	GroupWithin time.Duration
}

// Keys implements Poller.
func (f *Feeds) Keys() (polled, others []string) {
	for _, sub := range f.Subjects {
		for _, src := range sub.Sources {
			polled = append(polled, src.Key(sub.ID))
		}
	}
	return polled, nil
}

// Poll implements Poller.
func (f *Feeds) Poll(ctx context.Context, r *Run) error {
	for _, sub := range f.Subjects {
		for _, src := range sub.Sources {
			if err := f.source(ctx, r, sub, src); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f *Feeds) source(ctx context.Context, r *Run, sub core.Subject, src core.Source) error {
	key := src.Key(sub.ID)
	st, ok, err := r.State(key)
	if err != nil || !ok {
		return err
	}
	res, err := fetch(ctx, r.Client, src, st.ETag, st.LastModified)
	if err != nil {
		return r.Fail(ctx, st, err)
	}
	first := st.BaselineAt.IsZero()
	return r.Store.Tx(func(tx *store.Store) error {
		for _, en := range slices.Backward(res.Entries) {
			if f.Parse != nil {
				f.Parse(src, &en)
			}
			r.complete(src, &en)
			if err := f.entry(tx, r, key, sub, src, en, first); err != nil {
				return err
			}
			// The flood guard compares a post with the latest link and title.
			if err := tx.MarkSeen(key, en); err != nil {
				return err
			}
		}
		st.ETag, st.LastModified = res.ETag, res.LastModified
		st.Newest = newest(res.Entries, st.Newest)
		r.Succeed(&st)
		return tx.SaveSourceState(st)
	})
}

// complete gives an entry what its source's settings say about it, when it
// does not say so itself: its kind and its organisation.
func (r *Run) complete(src core.Source, en *core.Entry) {
	en.Kind = cmp.Or(en.Kind, src.Kind)
	r.OwnOrg(src, en)
}

// entry handles one entry: one whose record is stored is saved again when the
// source changed it (title, text, link or facts), so its record, the item's
// facts and its matches follow; others are posts.
func (f *Feeds) entry(tx *store.Store, r *Run, key string, sub core.Subject, src core.Source, en core.Entry, first bool) error {
	rec, err := tx.Record(key, en.GUID, sub.ID)
	if errors.Is(err, store.ErrNotFound) {
		return f.post(tx, r, key, sub, src, en, first)
	}
	if err != nil {
		return err
	}
	if en.Title == rec.Title && en.Text == rec.Text && en.URL == rec.URL && bytes.Equal(en.Extra, rec.Extra) {
		return nil
	}
	level, reason := f.Level.rate(en, src, r.Now)
	if en.SourceLevel == "" {
		level, reason = capOld(en, level, reason, r.Now, f.MaxAge) // an edit does not lift the cap
	}
	return r.saveRecord(tx, key, sub, en, level, reason, rec)
}

// Describe implements Describer: one SourceInfo per source, named by its
// Name or its host.
func (f *Feeds) Describe() []core.SourceInfo {
	var out []core.SourceInfo
	for _, sub := range f.Subjects {
		for _, src := range sub.Sources {
			out = append(out, describe(src, sub.ID))
		}
	}
	return out
}

// describe is the SourceInfo of a source of the config file.
func describe(src core.Source, subjectID string) core.SourceInfo {
	info := core.SourceInfo{Key: src.Key(subjectID), Name: config.SourceName(src), Note: src.Note,
		Arrival: core.ArrivalOf(src), Access: core.AccessOf(src), Scope: cmp.Or(src.Scope, core.ScopePlatform), Config: true}
	if info.Scope == core.ScopeOrganisation {
		info.Org = cmp.Or(src.Org, src.Name)
	}
	return info
}

// post handles an entry that has no record: a new post is levelled, then
// grouped or stored.
func (f *Feeds) post(tx *store.Store, r *Run, key string, sub core.Subject, src core.Source, en core.Entry, first bool) error {
	isNew, err := r.IsNew(tx, key, first, en)
	if !isNew || err != nil {
		return err
	}
	if !first {
		// A feed that changed its post ids: the post is recorded already.
		if dup, err := tx.SeenPost(key, en.GUID, en.URL, en.Title); dup || err != nil {
			return err
		}
	}
	level, reason := f.Level.rate(en, src, r.Now)
	if !first && en.SourceLevel == "" {
		level, reason = capOld(en, level, reason, r.Now, f.MaxAge)
	}
	if level == core.LevelAlert && len(en.Keys) == 0 { // an entry with keys merges by key in Save
		if grouped, err := f.group(tx, r, key, sub, en); grouped || err != nil {
			return err
		}
	}
	return r.Save(tx, key, sub, en, level, reason)
}

// group attaches an alert-level post to the alert item that GroupWithin
// allows, and reports whether it did. The post goes into the item's Also as a
// report seen now; the item keeps its level and reason and gets AlertAt now,
// so it is sent once with every post attached since its last alert went out.
func (f *Feeds) group(tx *store.Store, r *Run, key string, sub core.Subject, en core.Entry) (bool, error) {
	if f.GroupWithin == 0 {
		return false, nil
	}
	it, err := tx.RecentAlert(key, sub.ID, r.Now.Add(-f.GroupWithin))
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	it.Also = append(it.Also, core.Report{Source: key, Title: en.Title, URL: en.URL, SeenAt: r.Now})
	it.AlertAt = r.Now
	return true, tx.UpdateItem(it)
}

// capOld caps a post published more than maxAge before now at digest and
// says so in the reason, with the date in now's location (local, like the
// other dates shown). Drop stays drop; a post without a date is not capped,
// and maxAge 0 caps nothing.
func capOld(en core.Entry, level core.Level, reason string, now time.Time, maxAge time.Duration) (core.Level, string) {
	if maxAge == 0 || level == core.LevelDrop || en.Published.IsZero() || !en.Published.Before(now.Add(-maxAge)) {
		return level, reason
	}
	return core.LevelDigest, fmt.Sprintf("old post, published %s (%s)", en.Published.In(now.Location()).Format("2 Jan 2006"), reason)
}

// checkEntries is how many entries Check reports per source.
const checkEntries = 10

// CheckResult is what one feed source produced right now.
type CheckResult struct {
	Source  core.Source
	Err     error
	Entries []core.Entry // newest first, at most 10
	Levels  []core.Level // the level of each entry
	Newest  time.Time    // Published of the newest entry, zero if none has a date
}

// Check fetches every rss and exec source of sub without touching the store
// and levels the entries.
func Check(ctx context.Context, c *sources.Client, sub core.Subject, level LevelFunc) []CheckResult {
	var results []CheckResult
	for _, src := range sub.Sources {
		res, err := fetch(ctx, c, src, "", "")
		r := CheckResult{Source: src, Err: err, Entries: res.Entries, Newest: newest(res.Entries, time.Time{})}
		slices.SortStableFunc(r.Entries, func(a, b core.Entry) int { return b.Published.Compare(a.Published) })
		r.Entries = r.Entries[:min(len(r.Entries), checkEntries)]
		for _, en := range r.Entries {
			l, _ := level.rate(en, src, time.Now())
			r.Levels = append(r.Levels, l)
		}
		results = append(results, r)
	}
	return results
}

// fetch runs one rss, page or exec source. exec sources have no
// validators.
func fetch(ctx context.Context, c *sources.Client, src core.Source, etag, lastModified string) (sources.Result, error) {
	switch src.Type {
	case "rss":
		return c.FetchFeed(ctx, src.URL, etag, lastModified)
	case "page":
		return c.FetchPage(ctx, src, etag, lastModified)
	case "exec":
		entries, err := sources.RunExec(ctx, src.Command, c.ExecExtra)
		return sources.Result{Entries: entries}, err
	}
	return sources.Result{}, fmt.Errorf("unknown source type %q", src.Type)
}

// newest returns the latest Published among entries, or old when none of
// them has a date (a 304 has no entries).
func newest(entries []core.Entry, old time.Time) time.Time {
	var t time.Time
	for _, en := range entries {
		if en.Published.After(t) {
			t = en.Published
		}
	}
	if t.IsZero() {
		return old
	}
	return t
}
