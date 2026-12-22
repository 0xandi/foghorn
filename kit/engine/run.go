package engine

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/sources"
	"github.com/0xandi/foghorn/kit/store"
)

// Run is one poll, as the pollers see it. A poller loads a source's state
// (State), fetches, and then in one transaction (Store.Tx) saves the entries
// and the state (Succeed, SaveSourceState), so a poll that stops halfway
// stores nothing of that source. A failed fetch goes to Fail. A poller may
// also go through stored items (Store.Items, Store.ItemsWithKey) and change
// their level with Raise or AlertAgain.
type Run struct {
	Store  *store.Store
	Client *sources.Client
	Now    time.Time // the time of this poll
	Since  time.Time // Engine.Since
	Log    *slog.Logger

	e                               *Engine
	f                               *core.Flavour // Engine.Flavour, never nil
	polled, failures, skipped, sent int
	created                         map[core.Level]int
	notes                           []any

	infos   map[string]core.SourceInfo // the pollers' sources by key
	readNow map[string]string          // keys read because of ReadNow, with the flag's value
}

// Note adds a value to the log line that ends the poll.
func (r *Run) Note(name string, value any) { r.notes = append(r.notes, name, value) }

// IsNew reports whether en is new to a source that records what it has seen
// (Store.MarkSeen) under key: its GUID was not seen, and on the source's first
// poll it was published at or after Since.
func (r *Run) IsNew(tx *store.Store, key string, first bool, en core.Entry) (bool, error) {
	seen, err := tx.Seen(key, en.GUID)
	if seen || err != nil {
		return false, err
	}
	return !first || !r.Since.IsZero() && !en.Published.Before(r.Since), nil
}

// State loads a source's state and counts it as polled. ok is false, and the
// source is to be skipped, while Retry-After holds it back, while the user
// paused it, or when it has its own interval (Every) and that has not passed
// since its last success. A source without one is skipped the same way only
// in a poll that Serve runs between two regular ones. A request to read it now (Engine.ReadNow) reads it
// also when it is paused or its interval has not passed; Retry-After is
// always honoured. The request is cleared when the read failed (Fail) or at
// the end of the poll.
func (r *Run) State(key string) (st core.SourceState, ok bool, err error) {
	st, err = r.Store.SourceState(key)
	if err != nil {
		return st, false, err
	}
	if r.Now.Before(st.SkipUntil) {
		r.skipped++
		return st, false, nil
	}
	flag, err := r.Store.Meta(readNowKey(key))
	if err != nil {
		return st, false, err
	}
	every := st.Every
	if every == 0 {
		every = r.e.extra
	}
	if flag != "" {
		if r.readNow == nil {
			r.readNow = map[string]string{}
		}
		r.readNow[key] = flag
	} else if st.Paused || every > 0 && !st.LastSuccess.IsZero() && r.Now.Before(st.LastSuccess.Add(every)) {
		r.skipped++
		return st, false, nil
	}
	r.polled++
	return st, true, nil
}

// clearReadNow clears the read-now flags of the sources this poll read,
// unless they were set again meanwhile.
func (r *Run) clearReadNow() error {
	for key, flag := range r.readNow {
		if err := r.Store.ClearMeta(readNowKey(key), flag); err != nil {
			return err
		}
		delete(r.readNow, key)
	}
	return nil
}

// Save stores en as a record of what sourceKey said, in an item of sub: a
// new one, or the one that already has its record or one of its keys (the
// same matter from another source, or a record that changed), through db:
// Store or a transaction of it. Engine.Merge folds the extra fields into an
// item that exists. level and reason are the poller's rating of en; the
// searches that match the item decide what level that gives it, and an item
// that exists only ever rises (saveRecord).
func (r *Run) Save(db *store.Store, sourceKey string, sub core.Subject, en core.Entry, level core.Level, reason string) error {
	return db.Tx(func(tx *store.Store) error { return r.saveRecord(tx, sourceKey, sub, en, level, reason, nil) })
}

// OwnOrg gives an entry of an organisation-scope source its organisation:
// Org{Role: src.Role or Flavour.OwnRole, Name: src.Org or src.Name}, when
// the entry names no organisation in that role. Other sources change nothing.
func (r *Run) OwnOrg(src core.Source, en *core.Entry) {
	if src.Scope != core.ScopeOrganisation {
		return
	}
	role := src.Role
	if role == "" {
		role = r.f.OwnRole
	}
	name := src.Org
	if name == "" {
		name = src.Name
	}
	if role == "" || name == "" || slices.ContainsFunc(en.Orgs, func(o core.Org) bool { return o.Role == role }) {
		return
	}
	en.Orgs = append(en.Orgs, core.Org{Role: role, Name: name})
}

// mergeKeys adds the keys of en that it lacks.
func mergeKeys(it *core.Item, en core.Entry) {
	for _, k := range en.Keys {
		if !slices.ContainsFunc(it.Keys, func(have string) bool { return strings.EqualFold(have, k) }) {
			it.Keys = append(it.Keys, k)
		}
	}
}

// AddReport records that another source reported the item's matter,
// once per source and title.
func AddReport(it *core.Item, sourceKey string, en core.Entry, now time.Time) {
	if slices.ContainsFunc(it.Also, func(r core.Report) bool { return r.Source == sourceKey && r.Title == en.Title }) {
		return
	}
	it.Also = append(it.Also, core.Report{Source: sourceKey, Title: en.Title, URL: en.URL, SeenAt: now})
}

// AlertAgain makes it an alert that is sent at the end of the poll, also when
// it was sent before: the card then says "Update: " and reason. Like Raise it
// only changes it; store it with UpdateItem.
func (r *Run) AlertAgain(it *core.Item, reason string) {
	it.AlertAgain(r.Now, reason)
}

// Raise lifts it to level, for reason, when that is higher. An item that
// becomes an alert gets AlertAt now, so it is sent at the end of the poll.
// The caller stores it with UpdateItem.
func (r *Run) Raise(it *core.Item, level core.Level, reason string) {
	if level.Rank() <= it.Level.Rank() {
		return
	}
	it.Level, it.Reason = level, reason
	if level == core.LevelAlert {
		it.AlertAt = r.Now
	}
}

// sendAlerts sends every alert not sent yet whose AlertAt is within
// retryWindow. One whose send fails is tried again by later polls.
func (r *Run) sendAlerts(ctx context.Context) error {
	items, err := r.Store.UnsentAlerts(r.Now.Add(-retryWindow))
	if err != nil {
		return err
	}
	if err := fillOrgs(r.Store, items); err != nil {
		return err
	}
	for _, it := range items {
		if err := r.e.Notify.Alert(ctx, it); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			r.Log.Warn("alert not sent", "item", it.ID, "retry_until", it.AlertAt.Add(retryWindow).Format(time.RFC3339), "error", err)
			continue
		}
		r.sent++
		// Only the time: the item may have changed while its alert was sent.
		if err := r.Store.SetSent(it.ID, r.Now); err != nil {
			return err
		}
	}
	return nil
}

// fillOrgs gives items their organisations, so that a card can name them.
func fillOrgs(st *store.Store, items []core.Item) error {
	ids := make([]int64, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	links, err := st.ItemEntitiesOf(ids)
	if err != nil {
		return err
	}
	for i := range items {
		items[i].Orgs = nil
		for _, l := range links[items[i].ID] {
			items[i].Orgs = append(items[i].Orgs, core.Org{Role: l.Role, Name: l.Name, Country: l.Country})
		}
	}
	return nil
}

// Succeed records a successful fetch (304 Not Modified included) in st: it
// ends any failure streak and sets the baseline on the first success. The
// caller saves st, in the transaction that stores the entries.
func (r *Run) Succeed(st *core.SourceState) {
	if st.BaselineAt.IsZero() {
		st.BaselineAt = r.Now
	}
	st.LastSuccess = r.Now
	st.LastError = ""
	st.ErrorKind = ""
	st.Failures = 0
	st.FailingSince = time.Time{}
	st.SkipUntil = time.Time{}
}

// Fail records a failed fetch in the source's state and saves it. A cancelled
// context is not the source's fault: it stops the poll instead.
func (r *Run) Fail(ctx context.Context, st core.SourceState, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if st.Failures == 0 {
		st.FailingSince = r.Now
	}
	st.Failures++
	st.LastError = err.Error()
	switch {
	case errors.Is(err, sources.ErrAuth):
		st.ErrorKind = "auth"
	case errors.Is(err, sources.ErrRobots):
		st.ErrorKind = "robots"
	default:
		st.ErrorKind = ""
	}
	if flag, ok := r.readNow[st.Key]; ok {
		if err := r.Store.ClearMeta(readNowKey(st.Key), flag); err != nil {
			return err
		}
		delete(r.readNow, st.Key)
	}
	if rl, ok := errors.AsType[*sources.RetryLaterError](err); ok {
		st.SkipUntil = rl.Until
	}
	r.failures++
	r.Log.Warn("source failed", "source", core.SourceLabel(st.Key), "failures", st.Failures, "error", err)
	return r.Store.SaveSourceState(st)
}
