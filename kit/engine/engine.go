// Package engine runs the poll cycle: it lets every poller fetch its sources,
// stores and merges what they find, sends alerts, and sends the daily digest.
// What is polled and how it is rated is up to the pollers.
package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/sources"
	"github.com/0xandi/foghorn/kit/store"
)

// retryWindow is how long an alert whose send failed is retried. After that
// it is given up; it is still stored and listed by the alerts command.
const retryWindow = 24 * time.Hour

// pollLease is how long a poll holds the database. A poll that is killed
// keeps others out for at most this long.
const pollLease = 15 * time.Minute

// ErrPollRunning is returned by Poll while another poll holds the database.
var ErrPollRunning = errors.New("another poll is running on this database")

// ErrWatchListIncomplete may be returned by Load together with the
// plan for what it could resolve (for example after a typo in the config
// file). Poll then polls that but forgets no source state and no managed
// search, so a typo never costs another subject its baseline.
var ErrWatchListIncomplete = errors.New("watch list has entries that could not be resolved")

// Notifier is implemented by notify.Sender and notify.Printer. An alert for
// an item whose SentAt is set is an update.
type Notifier interface {
	Alert(ctx context.Context, it core.Item) error
	Digest(ctx context.Context, d core.Digest) error
}

// Poller polls one source or a family of sources that belong together.
type Poller interface {
	// Keys lists the state keys the poller uses: those of the sources it
	// polls, as source lists show them, and any others it keeps state under.
	// State under a key that no poller lists is deleted.
	Keys() (sources, others []string)
	// Poll fetches the sources and stores what is new through r. A source
	// that fails is recorded with r.Fail and is no error; an error (the store
	// failed, ctx was cancelled) stops the whole poll.
	Poll(ctx context.Context, r *Run) error
}

// Plan is what an app watches: the pollers, in the order they run, and the
// searches the app itself keeps for them, each with Managed set. A poll
// brings the stored managed searches in line with it before the pollers run.
type Plan struct {
	Pollers  []Poller
	Searches []core.Search
}

// Engine holds what a poll cycle needs.
type Engine struct {
	Store  *store.Store
	Client *sources.Client
	Notify Notifier
	// Load returns the plan for the current watch list. It is called at the
	// start of every Poll so edits to the config file apply without a
	// restart. No pollers means nothing is watched. It may return a plan
	// together with ErrWatchListIncomplete.
	Load func() (Plan, error)
	// Merge folds a new entry into the item that already has one of its keys:
	// the extra fields, and any other field that should follow the newer entry,
	// such as URL. Keys, reports and level are merged already. A text it returns alerts the item again, whatever
	// its level was, with that text as the reason (see Run.AlertAgain); ""
	// alerts only if the entry's level is higher. Nil keeps the item's fields.
	Merge func(it *core.Item, en core.Entry) (again string)
	// Since changes the first poll of a source: entries published at or
	// after Since are processed as new instead of only being recorded.
	// Zero means the first poll records everything and sends nothing.
	Since time.Time
	Now   func() time.Time // nil = time.Now
	Log   *slog.Logger     // nil = discard

	// Flavour declares the facts, words and rules of the app's items; nil
	// means one without any.
	Flavour *core.Flavour

	wakeOnce sync.Once
	wake     chan struct{} // ReadNow wakes Serve
	// extra is Serve's interval while it polls between two regular polls
	// (for ReadNow, or a source with a shorter interval of its own), else 0:
	// the sources without an interval of their own then wait for their turn.
	extra time.Duration
}

// Describer is implemented by pollers that can describe their sources.
type Describer interface{ Describe() []core.SourceInfo }

// Describe lists the sources of pollers for people, in poller order:
// Describer's own infos, and for other pollers one per polled key, as an
// open API platform named name(key) (nil name: core.SourceLabel).
func Describe(pollers []Poller, name func(key string) string) []core.SourceInfo {
	if name == nil {
		name = core.SourceLabel
	}
	var out []core.SourceInfo
	for _, p := range pollers {
		if d, ok := p.(Describer); ok {
			out = append(out, d.Describe()...)
			continue
		}
		polled, _ := p.Keys()
		for _, key := range polled {
			out = append(out, core.SourceInfo{Key: key, Name: name(key), Arrival: core.ArrivalAPI, Access: core.AccessOpen, Scope: core.ScopePlatform})
		}
	}
	return out
}

// readNowKey is the store meta key that asks for source key to be read at
// the next poll, also when it is paused or its interval has not passed.
func readNowKey(key string) string { return "read-now:" + key }

// ReadNow asks for source key to be read at the next poll: it sets the meta
// flag "read-now:<key>", which works across processes, and wakes Serve when
// it runs in this process.
func (e *Engine) ReadNow(key string) error {
	if err := e.Store.SetMeta(readNowKey(key), e.clock().UTC().Format(time.RFC3339Nano)); err != nil {
		return err
	}
	select {
	case e.wakeChan() <- struct{}{}:
	default:
	}
	return nil
}

func (e *Engine) wakeChan() chan struct{} {
	e.wakeOnce.Do(func() { e.wake = make(chan struct{}, 1) })
	return e.wake
}

// Poll runs one cycle over all pollers. Per-source failures are recorded in
// that source's state (Failures, LastError, FailingSince, SkipUntil for
// RetryLaterError) and do not stop the cycle; Poll returns an error only for
// systemic problems (store failures, Load errors), or ErrPollRunning while
// another poll holds the database (a lease in store meta, released when Poll
// returns, expiring after 15 min).
//
// Rules:
//   - State of sources no longer watched (not in StateKeys) is deleted
//     first, so a subject watched again starts with a new baseline. A Load
//     error or an empty watch list stops the poll before that.
//   - The managed searches are brought in line with the plan. Only Poll does
//     that, while it holds the database: an item whose search another
//     process deleted meanwhile would be stored at drop for good.
//   - The pollers run one after the other, in the order Load returned them.
//   - Every entry is stored as a record of what its source said, and the
//     searches that match its item decide what is told (Run.Save).
//   - Notifying: the items table is the alert queue. An item that needs an
//     alert (it became one, a post was grouped into it, a poller alerted it
//     again) gets AlertAt now. At the end of the poll, every alert item with
//     SentAt before AlertAt and AlertAt in the last 24 h is sent, as an
//     update when an earlier alert for it went out (SentAt set), and gets
//     SentAt now once sent. A failed send is retried by later polls; after
//     24 h it is given up. Digest-level items are never sent instantly.
func (e *Engine) Poll(ctx context.Context) error {
	plan, err := e.Load()
	pollers := plan.Pollers
	incomplete := errors.Is(err, ErrWatchListIncomplete)
	if err != nil && !incomplete {
		return fmt.Errorf("load watch list: %w", err)
	}
	// An empty list forgets nothing: it may be a config file read mid-write.
	if len(pollers) == 0 {
		e.logger().Info("nothing watched, nothing to poll")
		return nil
	}
	f := e.Flavour
	if f == nil {
		f = &core.Flavour{}
	}
	r := &Run{Store: e.Store, Client: e.Client, Now: e.clock(), Since: e.Since, Log: e.logger(), e: e, f: f, created: map[core.Level]int{},
		infos: map[string]core.SourceInfo{}, readNow: map[string]string{}}
	for _, info := range Describe(pollers, nil) {
		r.infos[info.Key] = info
	}
	lease := r.Now.Add(pollLease)
	ok, err := e.Store.Lock("poll", r.Now, lease)
	if err != nil {
		return err
	}
	if !ok {
		return ErrPollRunning
	}
	defer e.Store.Unlock("poll", lease)
	if !incomplete {
		if err := e.Store.PruneSources(StateKeys(pollers)); err != nil {
			return err
		}
	}
	if err := e.Store.PurgeSearches(r.Now.Add(-24 * time.Hour)); err != nil {
		return err
	}
	if err := Upgrade(e.Store, f, r.Now); err != nil {
		return err
	}
	if err := syncSearches(e.Store, f, plan.Searches, incomplete, r.Now); err != nil {
		return err
	}
	if active, err := activeSearches(e.Store); err != nil {
		return err
	} else if len(active) == 0 {
		r.Log.Warn("no active search: without one nothing can be told")
	}
	for _, p := range pollers {
		if err := p.Poll(ctx, r); err != nil {
			return err
		}
	}
	if err := r.clearReadNow(); err != nil {
		return err
	}
	if err := r.sendAlerts(ctx); err != nil {
		return err
	}
	r.Log.Info("poll finished", slices.Concat([]any{"sources", r.polled, "failed", r.failures, "skipped", r.skipped}, r.notes,
		[]any{"new_alert", r.created[core.LevelAlert], "new_digest", r.created[core.LevelDigest],
			"new_drop", r.created[core.LevelDrop], "alerts_sent", r.sent})...)
	return nil
}

// StateKeys lists every state key of pollers, sorted.
func StateKeys(pollers []Poller) []string {
	var keys []string
	for _, p := range pollers {
		polled, others := p.Keys()
		keys = slices.Concat(keys, polled, others)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// PolledSources lists the state keys of the sources that pollers fetch,
// sorted.
func PolledSources(pollers []Poller) []string {
	var keys []string
	for _, p := range pollers {
		polled, _ := p.Keys()
		keys = append(keys, polled...)
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

func (e *Engine) clock() time.Time {
	if e.Now != nil {
		return e.Now()
	}
	return time.Now()
}

func (e *Engine) logger() *slog.Logger {
	if e.Log != nil {
		return e.Log
	}
	return slog.New(slog.DiscardHandler)
}
