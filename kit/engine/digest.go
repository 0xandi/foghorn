package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/store"
)

const (
	lastDigestKey = "last_digest"    // store meta key, RFC 3339
	pingTimeout   = 10 * time.Second // bounds the request to the ping URL
)

// DigestDue reports whether the daily digest should be sent now: digestAt is
// local "HH:MM" ("off" = never); due once per day after that time, tracked
// in store meta "last_digest" (RFC 3339).
func (e *Engine) DigestDue(digestAt string) (bool, error) {
	if digestAt == "off" {
		return false, nil
	}
	hm, err := time.Parse("15:04", digestAt)
	if err != nil {
		return false, fmt.Errorf("digest time %q: want HH:MM or off", digestAt)
	}
	now := e.clock()
	at := time.Date(now.Year(), now.Month(), now.Day(), hm.Hour(), hm.Minute(), 0, 0, now.Location())
	if now.Before(at) {
		return false, nil
	}
	last, err := e.lastDigest()
	if err != nil {
		return false, err
	}
	return last.Before(at), nil
}

// SendDigest sends the digest of everything since meta "last_digest" (or
// the last 24 h): items with level digest or alert, the number of dropped
// posts, every source failing now (Failing), and the alerts not delivered.
// Those are alert items not sent whose AlertAt is before now and at most
// retryWindow before the period: alerts still being retried and alerts
// given up during the period, not every alert ever given up.
//
// The digest is the app's heartbeat: it is sent even when nothing is new,
// so a missing digest means the app or its digest channel is down. The new
// "last_digest" is stored only after the digest reached at least one digest
// URL. A failed digest is therefore due again, and the next one covers
// everything since the last digest that went out. A cancelled context
// stores nothing either. The send error is returned for logging.
func (e *Engine) SendDigest(ctx context.Context) error {
	now := e.clock()
	since, err := e.lastDigest()
	if err != nil {
		return err
	}
	if since.IsZero() {
		since = now.Add(-24 * time.Hour)
	}
	items, err := e.Store.Items(store.ItemFilter{Since: since, Until: now, MinLevel: core.LevelDigest})
	if err != nil {
		return err
	}
	if err := fillOrgs(e.Store, items); err != nil {
		return err
	}
	dropped, err := e.Store.CountItems(core.LevelDrop, since, now)
	if err != nil {
		return err
	}
	unsent, err := e.Store.UnsentAlerts(since.Add(-retryWindow))
	if err != nil {
		return err
	}
	unsent = slices.DeleteFunc(unsent, func(it core.Item) bool { return !it.AlertAt.Before(now) })
	states, err := e.Store.SourceStates()
	if err != nil {
		return err
	}
	d := core.Digest{Since: since, Until: now, Items: items, Dropped: dropped,
		Sources: polledSources(states), Failing: Failing(states), Unsent: unsent}
	sendErr := e.Notify.Digest(ctx, d)
	if ctx.Err() != nil {
		return ctx.Err() // shutting down: send it after the restart instead
	}
	if sendErr != nil {
		return fmt.Errorf("send digest: %w", sendErr) // still due: tried again
	}
	return e.Store.SetMeta(lastDigestKey, now.Format(time.RFC3339Nano))
}

// lastDigest returns when the last digest was sent, zero if never.
func (e *Engine) lastDigest() (time.Time, error) {
	v, err := e.Store.Meta(lastDigestKey)
	if err != nil || v == "" {
		return time.Time{}, err
	}
	t, err := time.Parse(time.RFC3339Nano, v)
	if err != nil {
		return time.Time{}, fmt.Errorf("meta %s: %w", lastDigestKey, err)
	}
	return t, nil
}

// Serve polls immediately and then every interval, or sooner: every
// smallest interval of its own a source has (SourceState.Every), and at
// once when ReadNow asks for a source, without moving the next regular
// poll. A regular poll, the first one and each one at least interval after
// the last regular one, reads every source without an interval of its own;
// the polls between them leave those for their turn (Run.State). After every poll that returned no error it requests pingURL (see
// Ping). It checks DigestDue
// after every poll and every minute, but a digest that failed is tried
// again only after each poll, until it goes out, not every minute, and
// also after midnight, when DigestDue waits for the new day's time. Serve
// logs errors and keeps running until ctx is cancelled. A poll skipped
// because another one holds the database waits for the next interval.
func (e *Engine) Serve(ctx context.Context, interval time.Duration, digestAt, pingURL string) error {
	if interval <= 0 {
		return fmt.Errorf("poll interval must be positive, got %s", interval)
	}
	if _, err := e.DigestDue(digestAt); err != nil {
		return err
	}
	log := e.logger()
	var regular time.Time // the last regular poll
	retry := false        // the last digest failed: wait for the next poll
	unsent := false       // the last digest send failed: send it even when no longer due
	digest := func() {
		due, err := e.DigestDue(digestAt)
		if err == nil && (due || unsent) {
			err = e.SendDigest(ctx)
			unsent = err != nil
		}
		retry = err != nil
		if err != nil && ctx.Err() == nil {
			log.Error("digest failed", "error", err)
		}
	}
	poll := func() {
		e.extra = interval
		if now := e.clock(); regular.IsZero() || !now.Before(regular.Add(interval)) {
			regular, e.extra = now, 0
		}
		err := e.Poll(ctx)
		switch {
		case err == nil:
			e.Ping(ctx, pingURL)
		case errors.Is(err, ErrPollRunning):
			log.Info("poll skipped", "reason", err)
		case ctx.Err() == nil:
			log.Error("poll failed", "error", err)
		}
		digest()
	}
	defer func() { e.extra = 0 }()
	poll()
	polls := time.NewTimer(e.pollEvery(interval))
	defer polls.Stop()
	minutes := time.NewTicker(time.Minute)
	defer minutes.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-polls.C:
			poll()
			polls.Reset(e.pollEvery(interval))
		case <-e.wakeChan():
			// The timer keeps running: a poll for one source must not
			// put off the others' next read.
			poll()
		case <-minutes.C:
			if !retry {
				digest()
			}
		}
	}
}

// pollEvery is interval, or the smallest interval of its own that a source
// has, if that is shorter.
func (e *Engine) pollEvery(interval time.Duration) time.Duration {
	states, err := e.Store.SourceStates()
	if err != nil {
		return interval
	}
	for _, st := range states {
		if st.Every > 0 && st.Every < interval {
			interval = st.Every
		}
	}
	return interval
}

// Ping requests pingURL with a GET, for a dead man's switch such as
// healthchecks.io, which warns the user when the requests stop. An empty
// pingURL does nothing. The request has the app's User-Agent and gives up
// after 10 s. A failure, including a status other than 2xx, is logged
// without the URL, which may hold a token.
func (e *Engine) Ping(ctx context.Context, pingURL string) {
	if pingURL == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	if err := e.ping(ctx, pingURL); err != nil {
		e.logger().Warn("ping failed", "error", err)
	}
}

// ping does Ping's request. Errors leave out the URL.
func (e *Engine) ping(ctx context.Context, pingURL string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pingURL, nil)
	if err != nil {
		return errors.New("invalid ping URL")
	}
	req.Header.Set("User-Agent", e.Client.UserAgent)
	resp, err := e.Client.HTTP.Do(req)
	if err != nil {
		// *url.Error quotes the URL; keep only the cause.
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}
		return fmt.Errorf("request to %s: %w", req.URL.Host, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode/100 != 2 {
		return fmt.Errorf("%s answered %s", req.URL.Host, resp.Status)
	}
	return nil
}

// Failing returns the states with Failures > 0, longest failing first.
func Failing(states []core.SourceState) []core.SourceState {
	var failing []core.SourceState
	for _, st := range states {
		if st.Failures > 0 {
			failing = append(failing, st)
		}
	}
	slices.SortStableFunc(failing, func(a, b core.SourceState) int {
		return a.FailingSince.Compare(b.FailingSince)
	})
	return failing
}

// polledSources counts the states of sources that were polled. A state that
// neither succeeded nor failed yet only holds a poller's own bookkeeping.
func polledSources(states []core.SourceState) int {
	n := 0
	for _, st := range states {
		if st.Failures > 0 || !st.LastSuccess.IsZero() {
			n++
		}
	}
	return n
}
