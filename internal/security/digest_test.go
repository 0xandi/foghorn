package security

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
)

func TestDigestDue(t *testing.T) {
	day := func(d, h, m int) time.Time { return time.Date(2026, 11, d, h, m, 0, 0, time.UTC) }
	tests := []struct {
		name     string
		last     time.Time // zero = never sent
		now      time.Time
		digestAt string
		want     bool
	}{
		{"never sent, too early", time.Time{}, day(4, 7, 59), "08:00", false},
		{"never sent, on time", time.Time{}, day(4, 8, 0), "08:00", true},
		{"sent today", day(4, 8, 1), day(4, 9, 0), "08:00", false},
		{"sent yesterday, too early today", day(3, 8, 1), day(4, 7, 0), "08:00", false},
		{"sent yesterday, due today", day(3, 8, 1), day(4, 8, 5), "08:00", true},
		{"sent late yesterday", day(3, 23, 0), day(4, 8, 0), "08:00", true},
		{"machine was off for days", day(1, 8, 0), day(4, 20, 0), "08:00", true},
		{"off", time.Time{}, day(4, 9, 0), "off", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := newEnv(t)
			ev.now = tt.now
			if !tt.last.IsZero() {
				if err := ev.Store.SetMeta("last_digest", tt.last.Format(time.RFC3339)); err != nil {
					t.Fatal(err)
				}
			}
			got, err := ev.DigestDue(tt.digestAt)
			if err != nil || got != tt.want {
				t.Errorf("DigestDue = %v, %v; want %v", got, err, tt.want)
			}
		})
	}

	if _, err := newEnv(t).DigestDue("8am"); err == nil {
		t.Errorf("DigestDue(8am): no error")
	}
}

func TestSendDigest(t *testing.T) {
	ev := newEnv(t)
	add := func(guid string, level core.Level, seen, alertAt, sentAt time.Time) {
		t.Helper()
		it := core.Item{SourceKey: "rss:acme:x", SubjectID: "acme", Entry: core.Entry{GUID: guid, Title: guid}, Level: level,
			SeenAt: seen, AlertAt: alertAt, SentAt: sentAt}
		if err := ev.Store.InsertItem(&it); err != nil {
			t.Fatal(err)
		}
	}
	never := time.Time{}
	add("too-old", core.LevelDigest, t0.Add(-30*time.Hour), never, never)
	add("digest", core.LevelDigest, t0.Add(-2*time.Hour), never, never)
	add("alert", core.LevelAlert, t0.Add(-time.Hour), t0.Add(-time.Hour), never)
	add("sent", core.LevelAlert, t0.Add(-3*time.Hour), t0.Add(-3*time.Hour), t0.Add(-3*time.Hour))
	add("given-up", core.LevelAlert, t0.Add(-40*time.Hour), t0.Add(-40*time.Hour), never)
	add("long-gone", core.LevelAlert, t0.Add(-50*time.Hour), t0.Add(-50*time.Hour), never)
	add("drop", core.LevelDrop, t0.Add(-time.Hour), never, never)
	add("old-drop", core.LevelDrop, t0.Add(-30*time.Hour), never, never)
	for _, st := range []core.SourceState{
		{Key: "rss:acme:down", Failures: 9, FailingSince: t0.Add(-80 * time.Hour)},
		{Key: "kev", Failures: 1, FailingSince: t0.Add(-time.Hour)},
		{Key: "osv:npm", LastSuccess: t0},
		{Key: "osv:npm:next", BaselineAt: t0.Add(-100 * time.Hour)}, // a package baseline, not a source
	} {
		if err := ev.Store.SaveSourceState(st); err != nil {
			t.Fatal(err)
		}
	}

	if err := ev.SendDigest(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(ev.notifier.digests) != 1 {
		t.Fatalf("sent %d digests", len(ev.notifier.digests))
	}
	d := ev.notifier.digests[0]
	if !d.Since.Equal(t0.Add(-24*time.Hour)) || !d.Until.Equal(t0) {
		t.Errorf("window = %v to %v, want the last 24 h", d.Since, d.Until)
	}
	if got := guids(d.Items); !slices.Equal(got, []string{"alert", "digest", "sent"}) {
		t.Errorf("items = %v, want alert, digest and sent", got)
	}
	if got := guids(d.Unsent); !slices.Equal(got, []string{"given-up", "alert"}) {
		t.Errorf("unsent = %v, want given-up (retry window ended in this period) and alert", got)
	}
	if d.Dropped != 1 || d.Sources != 3 {
		t.Errorf("dropped %d, sources %d; want 1 and 3", d.Dropped, d.Sources)
	}
	if len(d.Failing) != 2 || d.Failing[0].Key != "rss:acme:down" || d.Failing[1].Key != "kev" {
		t.Errorf("failing = %+v, want every failing source, longest first", d.Failing)
	}
	if last, _ := ev.Store.Meta("last_digest"); last != t0.Format(time.RFC3339Nano) {
		t.Errorf("last_digest = %q", last)
	}
	if due, _ := ev.DigestDue("12:00"); due {
		t.Errorf("due again right after sending")
	}

	// The next day's digest starts where this one ended.
	add("next", core.LevelDigest, t0.Add(time.Hour), never, never)
	ev.now = t0.Add(24 * time.Hour)
	if due, _ := ev.DigestDue("12:00"); !due {
		t.Errorf("not due the next day")
	}
	if err := ev.SendDigest(context.Background()); err != nil {
		t.Fatal(err)
	}
	d = ev.notifier.digests[1]
	if !d.Since.Equal(t0) || len(d.Items) != 1 || d.Items[0].GUID != "next" {
		t.Errorf("second digest = since %v, items %+v", d.Since, d.Items)
	}
	if got := guids(d.Unsent); !slices.Equal(got, []string{"alert"}) {
		t.Errorf("second digest unsent = %v, want only alert, still in its retry window at the start", got)
	}
}

func guids(items []core.Item) []string {
	var out []string
	for _, it := range items {
		out = append(out, it.GUID)
	}
	return out
}

func TestQuietDigestIsSent(t *testing.T) {
	ev := newEnv(t)
	if err := ev.SendDigest(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(ev.notifier.digests) != 1 {
		t.Fatalf("sent %d digests, want the heartbeat even with nothing new", len(ev.notifier.digests))
	}
}

func TestFailedDigestIsRetried(t *testing.T) {
	ev := newEnv(t)
	yesterday := t0.Add(-24 * time.Hour)
	if err := ev.Store.SetMeta("last_digest", yesterday.Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	ev.notifier.fail = true
	if err := ev.SendDigest(context.Background()); err == nil {
		t.Fatal("no error from a failed send")
	}
	if last, _ := ev.Store.Meta("last_digest"); last != yesterday.Format(time.RFC3339Nano) {
		t.Errorf("last_digest = %q after a failed send, want yesterday's", last)
	}

	ev.now = t0.Add(time.Hour)
	if due, _ := ev.DigestDue("08:00"); !due {
		t.Fatal("not due after a failed send")
	}
	ev.notifier.fail = false
	if err := ev.SendDigest(context.Background()); err != nil {
		t.Fatal(err)
	}
	if d := ev.notifier.digests[0]; !d.Since.Equal(yesterday) || !d.Until.Equal(ev.now) {
		t.Errorf("retried digest covers %v to %v, want everything since the last one that went out", d.Since, d.Until)
	}
	if due, _ := ev.DigestDue("08:00"); due {
		t.Errorf("due again after the retry went out")
	}
}

// A digest that failed late in the day is still tried after the polls past
// midnight, when DigestDue already waits for the next day's time.
func TestServeRetriesDigestPastMidnight(t *testing.T) {
	ev := newEnv(t)
	day1 := time.Date(2026, 11, 5, 23, 30, 0, 0, time.UTC)
	if err := ev.Store.SetMeta("last_digest", day1.Add(-24*time.Hour).Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	polls := 0
	// Load runs in Serve's goroutine at the start of every poll.
	ev.Load = func() (engine.Plan, error) {
		polls++
		switch polls {
		case 1:
			ev.now, ev.notifier.fail = day1, true
		case 2:
			ev.now, ev.notifier.fail = day1.Add(30*time.Minute), false
		case 3:
			cancel()
		}
		return engine.Plan{}, nil
	}
	if err := ev.Serve(ctx, 10*time.Millisecond, "23:30", ""); err != nil {
		t.Fatal(err)
	}
	if ev.notifier.failed != 1 || len(ev.notifier.digests) != 1 {
		t.Errorf("digest failed %d times and went out %d times, want it sent after the first poll past midnight",
			ev.notifier.failed, len(ev.notifier.digests))
	}
}

func TestFailing(t *testing.T) {
	now := t0
	states := []core.SourceState{
		{Key: "healthy", FailingSince: now.Add(-100 * time.Hour)},
		{Key: "recent", Failures: 1, FailingSince: now.Add(-time.Hour)},
		{Key: "long", Failures: 5, FailingSince: now.Add(-73 * time.Hour)},
		{Key: "exactly-72h", Failures: 5, FailingSince: now.Add(-72 * time.Hour)},
	}
	var got []string
	for _, st := range engine.Failing(states) {
		got = append(got, st.Key)
	}
	if want := []string{"long", "exactly-72h", "recent"}; !slices.Equal(got, want) {
		t.Errorf("Failing = %v, want %v", got, want)
	}
}

func TestServe(t *testing.T) {
	ev := newEnv(t)
	if err := ev.Serve(context.Background(), time.Minute, "8am", ""); err == nil {
		t.Errorf("bad digest time: no error")
	}

	ctx, cancel := context.WithCancel(context.Background())
	polls := 0
	ev.Load = func() (engine.Plan, error) {
		polls++
		cancel()
		return engine.Plan{}, nil
	}
	if err := ev.Serve(ctx, time.Hour, "08:00", ""); err != nil {
		t.Fatalf("Serve = %v, want nil after cancel", err)
	}
	if polls != 1 {
		t.Errorf("polled %d times, want 1 immediate poll", polls)
	}
}

func TestServeRetriesDigestAndPings(t *testing.T) {
	var pings atomic.Int32
	hc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { pings.Add(1) }))
	defer hc.Close()

	ev := newEnv(t)
	ev.notifier.fail = true
	ctx, cancel := context.WithCancel(context.Background())
	polls := 0
	// Load runs in Serve's goroutine at the start of every poll.
	ev.Load = func() (engine.Plan, error) {
		polls++
		switch polls {
		case 3:
			ev.notifier.fail = false // the digest channel is back
		case 4:
			cancel()
			return engine.Plan{}, errors.New("stop") // a failed poll does not ping
		}
		return engine.Plan{}, nil
	}
	// The digest is due at t0; the minute ticker never fires this fast.
	if err := ev.Serve(ctx, 10*time.Millisecond, "08:00", hc.URL+"/ping"); err != nil {
		t.Fatal(err)
	}
	if ev.notifier.failed != 2 || len(ev.notifier.digests) != 1 {
		t.Errorf("digest failed %d times and went out %d times, want it tried after each poll until it went out",
			ev.notifier.failed, len(ev.notifier.digests))
	}
	if n := pings.Load(); n != 3 {
		t.Errorf("pinged %d times, want once per poll that worked (3)", n)
	}
}

func TestPing(t *testing.T) {
	type hit struct{ method, path, userAgent string }
	var mu sync.Mutex
	var hits []hit
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits = append(hits, hit{r.Method, r.URL.Path, r.UserAgent()})
		mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/fail/") {
			w.WriteHeader(http.StatusInternalServerError)
		}
	}))
	defer srv.Close()
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	ev := newEnv(t)
	var logs bytes.Buffer
	ev.Log = slog.New(slog.NewTextHandler(&logs, nil))
	ctx := context.Background()

	ev.Ping(ctx, "")
	ev.Ping(ctx, srv.URL+"/ok/secret-check-1")
	mu.Lock()
	got := slices.Clone(hits)
	mu.Unlock()
	if len(got) != 1 || got[0] != (hit{http.MethodGet, "/ok/secret-check-1", ev.Client.UserAgent}) || logs.Len() != 0 {
		t.Fatalf("hits = %+v, logs %q; want one GET with Foghorn's User-Agent and no log", got, logs.String())
	}

	ev.Ping(ctx, srv.URL+"/fail/secret-check-2")
	ev.Ping(ctx, closed.URL+"/secret-check-3")
	log := logs.String()
	if strings.Count(log, "ping failed") != 2 || !strings.Contains(log, "500 Internal Server Error") {
		t.Errorf("logs = %q, want two failures, one with the status", log)
	}
	if strings.Contains(log, "secret-check") {
		t.Errorf("logs show the ping URL: %q", log)
	}
}

func TestCancelledDigestIsSentAfterRestart(t *testing.T) {
	ev := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := ev.SendDigest(ctx); err == nil {
		t.Fatal("want the cancellation error")
	}
	if v, err := ev.Store.Meta("last_digest"); err != nil || v != "" {
		t.Errorf("last_digest = %q, %v: a digest cut off by shutdown was recorded as sent", v, err)
	}
}
