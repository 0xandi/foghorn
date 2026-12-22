package security

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/store"
)

// t0 is the fixed start time of every test.
var t0 = time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)

// sent is one successful Alert call.
type sent struct {
	item   core.Item
	update bool
}

// fakeNotifier records sends. With fail set, every call fails.
type fakeNotifier struct {
	alerts  []sent
	digests []core.Digest
	fail    bool
	failed  int // failed calls
}

func (f *fakeNotifier) Alert(ctx context.Context, it core.Item) error {
	if f.fail {
		f.failed++
		return errors.New("channel down")
	}
	f.alerts = append(f.alerts, sent{it, !it.SentAt.IsZero()})
	return nil
}

func (f *fakeNotifier) Digest(ctx context.Context, d core.Digest) error {
	if f.fail {
		f.failed++
		return errors.New("channel down")
	}
	f.digests = append(f.digests, d)
	return nil
}

// fakeWeb serves RSS feeds, the npm ecosystem of the OSV bucket and the KEV
// catalogue. Tests change it between polls through its methods.
type fakeWeb struct {
	mu         sync.Mutex
	feeds      map[string]string // path -> RSS body
	status     map[string]int    // path -> forced error status
	retryAfter string            // Retry-After sent with forced errors
	hits       map[string]int
	osv        []osvRec  // newest Modified first, like modified_id.csv
	kev        []kevVuln // starts with one unrelated entry, so the catalogue is valid
}

type kevVuln struct {
	CVEID     string `json:"cveID"`
	Vendor    string `json:"vendorProject"`
	Product   string `json:"product"`
	Name      string `json:"vulnerabilityName"`
	DateAdded string `json:"dateAdded"`
}

type osvRec struct {
	ID               string            `json:"id"`
	Summary          string            `json:"summary,omitempty"`
	Aliases          []string          `json:"aliases,omitempty"`
	Published        time.Time         `json:"published"`
	Modified         time.Time         `json:"modified"`
	Withdrawn        string            `json:"withdrawn,omitempty"`
	Affected         []osvAffected     `json:"affected"`
	DatabaseSpecific map[string]string `json:"database_specific,omitempty"`
}

type osvAffected struct {
	Package struct {
		Ecosystem string `json:"ecosystem"`
		Name      string `json:"name"`
	} `json:"package"`
	Ranges []osvRange `json:"ranges,omitempty"`
}

type osvRange struct {
	Type   string              `json:"type"`
	Events []map[string]string `json:"events"`
}

// npm lists affected npm packages for an osvRec.
func npm(names ...string) []osvAffected {
	var out []osvAffected
	for _, n := range names {
		var a osvAffected
		a.Package.Ecosystem, a.Package.Name = "npm", n
		out = append(out, a)
	}
	return out
}

// sev sets a GHSA severity for an osvRec.
func sev(s string) map[string]string { return map[string]string{"severity": s} }

func (w *fakeWeb) ServeHTTP(rw http.ResponseWriter, r *http.Request) {
	w.mu.Lock()
	defer w.mu.Unlock()
	path := r.URL.Path
	w.hits[path]++
	if code := w.status[path]; code != 0 {
		if w.retryAfter != "" {
			rw.Header().Set("Retry-After", w.retryAfter)
		}
		http.Error(rw, "forced", code)
		return
	}
	switch {
	case path == "/kev.json":
		json.NewEncoder(rw).Encode(map[string]any{"vulnerabilities": w.kev})
	case path == "/npm/modified_id.csv":
		for _, rec := range w.osv {
			fmt.Fprintf(rw, "%s,%s\n", rec.Modified.Format(time.RFC3339Nano), rec.ID)
		}
	case strings.HasPrefix(path, "/npm/"):
		id := strings.TrimSuffix(strings.TrimPrefix(path, "/npm/"), ".json")
		for _, rec := range w.osv {
			if rec.ID == id {
				json.NewEncoder(rw).Encode(rec)
				return
			}
		}
		http.NotFound(rw, r)
	default:
		body, ok := w.feeds[path]
		if !ok {
			http.NotFound(rw, r)
			return
		}
		rw.Write([]byte(body))
	}
}

func (w *fakeWeb) setFeed(path, body string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.feeds[path] = body
}

// setStatus forces an error status for path; 0 removes it.
func (w *fakeWeb) setStatus(path string, code int, retryAfter string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.status[path] = code
	w.retryAfter = retryAfter
}

// addOSV puts records on top of modified_id.csv; pass them newest first.
func (w *fakeWeb) addOSV(recs ...osvRec) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.osv = append(append([]osvRec{}, recs...), w.osv...)
}

func (w *fakeWeb) addKEV(vulns ...kevVuln) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.kev = append(vulns, w.kev...)
}

func (w *fakeWeb) hitCount(path string) int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.hits[path]
}

// env is an engine wired to a fake web, an in-memory store, a fake notifier
// and a clock the test sets.
type env struct {
	*engine.Engine
	client   *Client
	web      *fakeWeb
	notifier *fakeNotifier
	base     string // fake web URL
	techs    []Technology
	now      time.Time
}

func newEnv(t *testing.T) *env {
	t.Helper()
	web := &fakeWeb{
		feeds:  map[string]string{},
		status: map[string]int{},
		hits:   map[string]int{},
		kev:    []kevVuln{{CVEID: "CVE-2000-0001", Vendor: "Nobody", Product: "Nothing", DateAdded: "2000-01-01"}},
	}
	srv := httptest.NewServer(web)
	t.Cleanup(srv.Close)
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c := NewClient("test")
	c.OSVBase = srv.URL
	c.KEVURL = srv.URL + "/kev.json"
	ev := &env{client: c, web: web, notifier: &fakeNotifier{}, base: srv.URL, now: t0}
	ev.Engine = &engine.Engine{
		Store:   st,
		Client:  c.Client,
		Notify:  ev.notifier,
		Merge:   Merge,
		Load:    func() (engine.Plan, error) { return Plan(c, ev.techs), nil },
		Flavour: Flavour,
		Now:     func() time.Time { return ev.now },
	}
	return ev
}

// poll runs one Poll at the given time.
func (ev *env) poll(t *testing.T, at time.Time) {
	t.Helper()
	ev.now = at
	if err := ev.Poll(context.Background()); err != nil {
		t.Fatalf("poll at %s: %v", at.Format(time.TimeOnly), err)
	}
}

// items returns every stored item, drop included, newest first.
func (ev *env) items(t *testing.T) []core.Item {
	t.Helper()
	items, err := ev.Store.Items(store.ItemFilter{MinLevel: core.LevelDrop})
	if err != nil {
		t.Fatal(err)
	}
	return items
}

func (ev *env) state(t *testing.T, key string) core.SourceState {
	t.Helper()
	st, err := ev.Store.SourceState(key)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

// post is one RSS item.
type post struct {
	guid, title, text string
	published         time.Time
}

func rss(posts ...post) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><rss version="2.0"><channel><title>Blog</title>`)
	for _, p := range posts {
		fmt.Fprintf(&b, "<item><guid>%s</guid><title>%s</title><description>%s</description><pubDate>%s</pubDate></item>",
			p.guid, p.title, p.text, p.published.Format(time.RFC1123Z))
	}
	b.WriteString(`</channel></rss>`)
	return b.String()
}

// feedTech returns a technology with one rss source at path.
func (ev *env) feedTech(path string, match ...string) Technology {
	return Technology{ID: "acme", Name: "Acme", Sources: []core.Source{{Type: "rss", URL: ev.base + path, Match: match}}}
}

func TestFeedBaselineThenNew(t *testing.T) {
	ev := newEnv(t)
	tech := ev.feedTech("/blog.xml", "security")
	ev.techs = []Technology{tech}
	old := post{"1", "Security incident in March", "", t0.Add(-30 * 24 * time.Hour)}
	ev.web.setFeed("/blog.xml", rss(old))

	ev.poll(t, t0)
	if items := ev.items(t); len(items) != 0 {
		t.Fatalf("baseline stored %d items", len(items))
	}
	if len(ev.notifier.alerts) != 0 {
		t.Fatalf("baseline sent %d alerts", len(ev.notifier.alerts))
	}
	if st := ev.state(t, tech.Sources[0].Key("acme")); !st.BaselineAt.Equal(t0) || !st.LastSuccess.Equal(t0) {
		t.Fatalf("state after baseline = %+v", st)
	}

	ev.web.setFeed("/blog.xml", rss(post{"2", "Security incident on 21 Oct", "Tokens leaked.", t0.Add(10 * time.Minute)}, old))
	ev.poll(t, t0.Add(30*time.Minute))
	items := ev.items(t)
	if len(items) != 1 || items[0].GUID != "2" || items[0].Level != core.LevelAlert {
		t.Fatalf("items = %+v, want one alert with guid 2", items)
	}
	if len(ev.notifier.alerts) != 1 || ev.notifier.alerts[0].update {
		t.Fatalf("alerts = %+v, want one new alert", ev.notifier.alerts)
	}
	if !items[0].SentAt.Equal(t0.Add(30 * time.Minute)) {
		t.Errorf("SentAt = %s, want the poll's time", items[0].SentAt)
	}

	ev.poll(t, t0.Add(time.Hour))
	if len(ev.items(t)) != 1 || len(ev.notifier.alerts) != 1 {
		t.Errorf("seen entry processed again")
	}
}

func TestFeedLevelsAndNotify(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{ev.feedTech("/blog.xml", "security")}
	ev.web.setFeed("/blog.xml", rss())
	ev.poll(t, t0)

	at := t0.Add(5 * time.Minute)
	ev.web.setFeed("/blog.xml", rss(
		post{"pricing", "New pricing plans", "Cheaper builds.", at},
		post{"advisory", "Security advisory for the CLI", "Update now.", at},
		post{"breach", "Unauthorized access to customer data", "A security review found it.", at},
	))
	ev.poll(t, t0.Add(30*time.Minute))

	want := map[string]core.Level{"pricing": core.LevelDrop, "advisory": core.LevelDigest, "breach": core.LevelAlert}
	reasons := map[string]string{
		"pricing":  "none of the feed's match words",
		"advisory": `mentions "security"`,
		"breach":   `title says "unauthorized access"`,
	}
	items := ev.items(t)
	if len(items) != len(want) {
		t.Fatalf("stored %d items, want %d (drop items are stored too)", len(items), len(want))
	}
	for _, it := range items {
		if it.Level != want[it.GUID] {
			t.Errorf("%s: level %s, want %s", it.GUID, it.Level, want[it.GUID])
		}
		if it.Reason != reasons[it.GUID] {
			t.Errorf("%s: reason %q, want %q", it.GUID, it.Reason, reasons[it.GUID])
		}
		if wantSent := it.GUID == "breach"; it.SentAt.IsZero() == wantSent {
			t.Errorf("%s: SentAt %s", it.GUID, it.SentAt)
		}
	}
	if len(ev.notifier.alerts) != 1 || ev.notifier.alerts[0].item.GUID != "breach" {
		t.Errorf("alerts = %+v, want only the breach", ev.notifier.alerts)
	}
}

func TestSinceReplay(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{ev.feedTech("/blog.xml")}
	ev.Since = t0.Add(-48 * time.Hour)
	ev.web.setFeed("/blog.xml", rss(
		post{"after", "Security incident", "", t0.Add(-24 * time.Hour)},
		post{"at", "Weekly notes", "", ev.Since},
		post{"before", "Data breach long ago", "", t0.Add(-72 * time.Hour)},
	))

	ev.poll(t, t0)
	got := map[string]core.Level{}
	for _, it := range ev.items(t) {
		got[it.GUID] = it.Level
	}
	want := map[string]core.Level{"after": core.LevelAlert, "at": core.LevelDigest}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("items = %v, want %v", got, want)
	}
	if len(ev.notifier.alerts) != 1 || ev.notifier.alerts[0].item.GUID != "after" {
		t.Fatalf("alerts = %+v", ev.notifier.alerts)
	}

	ev.poll(t, t0.Add(30*time.Minute))
	if len(ev.items(t)) != 2 || len(ev.notifier.alerts) != 1 {
		t.Errorf("second poll processed old entries again")
	}
}

func TestFailingNotifierRetries(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{ev.feedTech("/blog.xml")}
	ev.web.setFeed("/blog.xml", rss())
	ev.poll(t, t0)

	ev.notifier.fail = true
	ev.web.setFeed("/blog.xml", rss(post{"1", "Data breach at Acme", "", t0.Add(time.Minute)}))
	ev.poll(t, t0.Add(30*time.Minute))
	if ev.notifier.failed != 1 {
		t.Fatalf("failed sends = %d, want 1", ev.notifier.failed)
	}
	if it := ev.items(t)[0]; !it.SentAt.IsZero() {
		t.Fatalf("SentAt = %s after a failed send", it.SentAt)
	}

	ev.notifier.fail = false
	ev.poll(t, t0.Add(time.Hour))
	if len(ev.notifier.alerts) != 1 || ev.notifier.alerts[0].update {
		t.Fatalf("alerts = %+v, want the retried alert", ev.notifier.alerts)
	}
	if it := ev.items(t)[0]; !it.SentAt.Equal(t0.Add(time.Hour)) {
		t.Fatalf("SentAt = %s after the retry", it.SentAt)
	}

	ev.poll(t, t0.Add(90*time.Minute))
	if len(ev.notifier.alerts) != 1 {
		t.Errorf("alert sent %d times", len(ev.notifier.alerts))
	}
}

func TestRetryLater(t *testing.T) {
	ev := newEnv(t)
	tech := Technology{ID: "acme", Name: "Acme", Sources: []core.Source{
		{Type: "rss", URL: ev.base + "/down.xml"},
		{Type: "rss", URL: ev.base + "/up.xml"},
	}}
	down, up := tech.Sources[0].Key("acme"), tech.Sources[1].Key("acme")
	ev.techs = []Technology{tech}
	ev.web.setFeed("/down.xml", rss())
	ev.web.setFeed("/up.xml", rss())
	ev.poll(t, t0)

	until := t0.Add(2 * time.Hour)
	ev.web.setStatus("/down.xml", http.StatusTooManyRequests, until.Format(http.TimeFormat))
	ev.web.setFeed("/up.xml", rss(post{"1", "Release notes", "", t0.Add(time.Minute)}))
	ev.poll(t, t0.Add(30*time.Minute))

	st := ev.state(t, down)
	if st.Failures != 1 || !st.SkipUntil.Equal(until) || !st.FailingSince.Equal(t0.Add(30*time.Minute)) || st.LastError == "" {
		t.Fatalf("failing state = %+v", st)
	}
	if !st.BaselineAt.Equal(t0) {
		t.Errorf("failure lost the baseline: %+v", st)
	}
	if len(ev.items(t)) != 1 || ev.state(t, up).Failures != 0 {
		t.Fatalf("one failing source stopped the other")
	}

	hits := ev.web.hitCount("/down.xml")
	ev.poll(t, t0.Add(time.Hour))
	if n := ev.web.hitCount("/down.xml"); n != hits {
		t.Fatalf("source fetched while SkipUntil is in the future")
	}

	ev.web.setStatus("/down.xml", 0, "")
	ev.poll(t, t0.Add(3*time.Hour))
	if n := ev.web.hitCount("/down.xml"); n != hits+1 {
		t.Fatalf("source not fetched after SkipUntil")
	}
	st = ev.state(t, down)
	if st.Failures != 0 || !st.SkipUntil.IsZero() || !st.FailingSince.IsZero() || st.LastError != "" || !st.LastSuccess.Equal(t0.Add(3*time.Hour)) {
		t.Errorf("state after recovery = %+v", st)
	}
}

func TestFailureLogHasNoSecret(t *testing.T) {
	ev := newEnv(t)
	var logs bytes.Buffer
	ev.Log = slog.New(slog.NewTextHandler(&logs, nil))
	ev.techs = []Technology{{ID: "acme", Name: "Acme", Sources: []core.Source{
		{Type: "rss", URL: ev.base + "/missing.xml?token=s3cret"},
	}}}
	ev.poll(t, t0)
	if !strings.Contains(logs.String(), "source failed") || !strings.Contains(logs.String(), "poll finished") {
		t.Fatalf("logs = %s", logs.String())
	}
	if strings.Contains(logs.String(), "s3cret") {
		t.Errorf("log leaks the feed URL: %s", logs.String())
	}
}

func TestKEVVendorMatch(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{{ID: "fortinet", Name: "Fortinet", KEV: []string{"Fortinet"}}}
	ev.web.addKEV(kevVuln{CVEID: "CVE-2026-0001", Vendor: "Fortinet", Product: "FortiOS", DateAdded: "2026-01-27"})
	ev.poll(t, t0)
	if len(ev.items(t)) != 0 {
		t.Fatalf("baseline created items")
	}

	ev.web.addKEV(
		kevVuln{CVEID: "CVE-2026-0002", Vendor: "Fortinet", Product: "FortiOS", Name: "Auth bypass", DateAdded: "2026-11-04"},
		kevVuln{CVEID: "CVE-2026-0003", Vendor: "Apple", Product: "Safari", DateAdded: "2026-11-04"},
	)
	ev.poll(t, t0.Add(30*time.Minute))
	items := ev.items(t)
	if len(items) != 1 || items[0].GUID != "CVE-2026-0002" || items[0].Level != core.LevelAlert || !FieldsOf(items[0].Entry).KEV || items[0].SubjectID != "fortinet" {
		t.Fatalf("items = %+v", items)
	}
	if len(ev.notifier.alerts) != 1 || ev.notifier.alerts[0].update {
		t.Errorf("alerts = %+v", ev.notifier.alerts)
	}
}

func TestKEVEscalatesOSVItem(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{{ID: "vm2", Name: "vm2", Packages: []string{"npm:vm2"}}}
	ev.web.addOSV(osvRec{ID: "GHSA-old", Published: t0.Add(-48 * time.Hour), Modified: t0.Add(-time.Hour), Affected: npm("vm2")})
	ev.poll(t, t0)

	ev.web.addOSV(osvRec{ID: "GHSA-esc", Aliases: []string{"CVE-2026-1111"}, Published: t0.Add(5 * time.Minute),
		Modified: t0.Add(10 * time.Minute), Affected: npm("vm2"), DatabaseSpecific: sev("HIGH")})
	ev.poll(t, t0.Add(30*time.Minute))
	items := ev.items(t)
	if len(items) != 1 || items[0].Level != core.LevelDigest || len(ev.notifier.alerts) != 0 {
		t.Fatalf("after OSV: items %+v, alerts %+v", items, ev.notifier.alerts)
	}

	ev.web.addKEV(kevVuln{CVEID: "CVE-2026-1111", Vendor: "vm2 project", Product: "vm2", DateAdded: "2026-11-04"})
	ev.poll(t, t0.Add(time.Hour))
	items = ev.items(t)
	if len(items) != 1 || items[0].Level != core.LevelAlert || !FieldsOf(items[0].Entry).KEV {
		t.Fatalf("after KEV: items %+v", items)
	}
	if items[0].Reason != "now actively exploited (CISA KEV)" || len(items[0].Also) != 1 || items[0].Also[0].Source != "kev" {
		t.Errorf("after KEV: reason %q, also %+v", items[0].Reason, items[0].Also)
	}
	// The digest item never went out as an alert, so this is its first.
	if len(ev.notifier.alerts) != 1 || ev.notifier.alerts[0].update || !FieldsOf(ev.notifier.alerts[0].item.Entry).KEV {
		t.Fatalf("alerts = %+v, want one first alert", ev.notifier.alerts)
	}

	ev.poll(t, t0.Add(90*time.Minute))
	if len(ev.notifier.alerts) != 1 {
		t.Errorf("escalation sent %d times", len(ev.notifier.alerts))
	}
}

func TestFailedEscalationOfOldItemIsRetried(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{{ID: "vm2", Name: "vm2", Packages: []string{"npm:vm2"}}}
	ev.web.addOSV(osvRec{ID: "GHSA-base", Published: t0.Add(-48 * time.Hour), Modified: t0.Add(-time.Hour), Affected: npm("vm2")})
	ev.poll(t, t0)
	ev.web.addOSV(osvRec{ID: "GHSA-old", Aliases: []string{"CVE-2026-2222"}, Published: t0.Add(5 * time.Minute),
		Modified: t0.Add(10 * time.Minute), Affected: npm("vm2"), DatabaseSpecific: sev("HIGH")})
	ev.poll(t, t0.Add(30*time.Minute))

	// Three days later the CVE lands in KEV, and the first send fails.
	later := t0.Add(72 * time.Hour)
	ev.web.addKEV(kevVuln{CVEID: "CVE-2026-2222", Vendor: "vm2 project", Product: "vm2", DateAdded: "2026-11-07"})
	ev.notifier.fail = true
	ev.poll(t, later)
	if ev.notifier.failed != 1 {
		t.Fatalf("failed sends = %d, want 1", ev.notifier.failed)
	}

	ev.notifier.fail = false
	ev.poll(t, later.Add(30*time.Minute))
	if len(ev.notifier.alerts) != 1 || ev.notifier.alerts[0].update || !FieldsOf(ev.notifier.alerts[0].item.Entry).KEV {
		t.Fatalf("alerts = %+v, want the escalation retried", ev.notifier.alerts)
	}
	ev.poll(t, later.Add(time.Hour))
	if len(ev.notifier.alerts) != 1 {
		t.Errorf("escalation sent %d times", len(ev.notifier.alerts))
	}
}

func TestFailedAlertGivenUpAfterRetryWindow(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{ev.feedTech("/blog.xml")}
	ev.web.setFeed("/blog.xml", rss())
	ev.poll(t, t0)

	ev.notifier.fail = true
	ev.web.setFeed("/blog.xml", rss(post{"1", "Data breach at Acme", "", t0.Add(time.Minute)}))
	ev.poll(t, t0.Add(30*time.Minute))
	ev.poll(t, t0.Add(12*time.Hour))
	if ev.notifier.failed != 2 {
		t.Fatalf("failed sends = %d, want 2 (first try and one retry)", ev.notifier.failed)
	}

	ev.notifier.fail = false
	ev.poll(t, t0.Add(25*time.Hour))
	if len(ev.notifier.alerts) != 0 {
		t.Errorf("alert sent after the retry window: %+v", ev.notifier.alerts)
	}
}

// An item whose entry is not recorded as seen (a database from before each
// source was one transaction) is not stored again, and its alert goes out
// once.
func TestItemOfUnseenEntryIsSentOnce(t *testing.T) {
	ev := newEnv(t)
	tech := ev.feedTech("/blog.xml")
	ev.techs = []Technology{tech}
	ev.web.setFeed("/blog.xml", rss())
	ev.poll(t, t0)

	killed := t0.Add(30 * time.Minute)
	it := core.Item{SourceKey: tech.Sources[0].Key("acme"), SubjectID: "acme", SubjectName: "Acme",
		Entry: core.Entry{GUID: "1", Title: "Data breach at Acme"}, Level: core.LevelAlert, SeenAt: killed, AlertAt: killed}
	if err := ev.Store.InsertItem(&it); err != nil {
		t.Fatal(err)
	}
	ev.web.setFeed("/blog.xml", rss(post{"1", "Data breach at Acme", "", t0.Add(time.Minute)}))
	ev.poll(t, t0.Add(time.Hour))
	if len(ev.notifier.alerts) != 1 || ev.notifier.alerts[0].update || len(ev.items(t)) != 1 {
		t.Fatalf("alerts = %+v, want the stored alert sent once, as new", ev.notifier.alerts)
	}
}

// A source watched again starts with a new baseline, but its items stay: a
// replay with --since finds them stored, and nothing is stored or sent twice.
func TestRewatchedSourceKeepsItsItems(t *testing.T) {
	ev := newEnv(t)
	blog := ev.feedTech("/blog.xml")
	ev.techs = []Technology{blog}
	ev.web.setFeed("/blog.xml", rss())
	ev.web.setFeed("/other.xml", rss())
	ev.poll(t, t0)
	ev.web.setFeed("/blog.xml", rss(post{"1", "Data breach at Acme", "", t0.Add(time.Minute)}))
	ev.poll(t, t0.Add(30*time.Minute))

	ev.techs = []Technology{ev.feedTech("/other.xml")}
	ev.poll(t, t0.Add(time.Hour)) // forgets the blog's state and seen posts
	ev.techs, ev.Since = []Technology{blog}, t0
	ev.poll(t, t0.Add(90*time.Minute))
	if n := len(ev.items(t)); n != 1 || len(ev.notifier.alerts) != 1 {
		t.Errorf("%d items, %d alerts; want the breach once", n, len(ev.notifier.alerts))
	}
}

func TestEditedEntryIsRaised(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{ev.feedTech("/history.atom", "security", "unauthorized")}
	ev.web.setFeed("/history.atom", rss())
	ev.poll(t, t0)
	edit := func(title, text string) {
		ev.web.setFeed("/history.atom", rss(post{"incident-1", title, text, t0.Add(time.Minute)}))
	}

	edit("Elevated API errors", "Investigating.")
	ev.poll(t, t0.Add(30*time.Minute))
	if it := ev.items(t)[0]; it.Level != core.LevelDrop {
		t.Fatalf("level = %s, want drop", it.Level)
	}
	ev.now = t0.Add(time.Hour)
	if err := ev.SendDigest(context.Background()); err != nil {
		t.Fatal(err)
	}

	// The update mentions security: digest, and the next digest has it.
	edit("Elevated API errors", "A security issue is being investigated.")
	ev.poll(t, t0.Add(2*time.Hour))
	ev.now = t0.Add(3 * time.Hour)
	if err := ev.SendDigest(context.Background()); err != nil {
		t.Fatal(err)
	}
	if d := ev.notifier.digests[1]; len(d.Items) != 1 || d.Items[0].Level != core.LevelDigest {
		t.Fatalf("next digest items = %+v, want the raised item", d.Items)
	}

	// Renamed to a security incident: alert, sent once.
	edit("Security incident: unauthorized access to API keys", "Keys were rotated.")
	ev.poll(t, t0.Add(4*time.Hour))
	ev.poll(t, t0.Add(5*time.Hour))
	items := ev.items(t)
	if len(items) != 1 || items[0].Level != core.LevelAlert || items[0].Title != "Security incident: unauthorized access to API keys" {
		t.Fatalf("items = %+v", items)
	}
	if len(ev.notifier.alerts) != 1 {
		t.Errorf("sent %d alerts, want 1", len(ev.notifier.alerts))
	}
}

// Newest follows the newest dated entry of each fetch, so a feed that only
// repeats old posts can be noticed. A fetch without dates keeps it.
func TestFeedNewest(t *testing.T) {
	ev := newEnv(t)
	tech := ev.feedTech("/blog.xml")
	ev.techs = []Technology{tech}
	key := tech.Sources[0].Key("acme")
	day := 24 * time.Hour
	check := func(step string, want time.Time) {
		t.Helper()
		if got := ev.state(t, key).Newest; !got.Equal(want) {
			t.Errorf("%s: Newest = %v, want %v", step, got, want)
		}
	}

	// The newest post need not come first.
	ev.web.setFeed("/blog.xml", rss(post{"1", "Old", "", t0.Add(-300 * day)}, post{"2", "Less old", "", t0.Add(-200 * day)}))
	ev.poll(t, t0)
	check("first poll", t0.Add(-200*day))

	ev.web.setFeed("/blog.xml", `<?xml version="1.0"?><rss version="2.0"><channel><title>Blog</title>`+
		`<item><guid>3</guid><title>Undated</title></item></channel></rss>`)
	ev.poll(t, t0.Add(time.Hour))
	check("no dated entry", t0.Add(-200*day))

	ev.web.setStatus("/blog.xml", http.StatusNotModified, "")
	ev.poll(t, t0.Add(2*time.Hour))
	if st := ev.state(t, key); !st.LastSuccess.Equal(t0.Add(2 * time.Hour)) {
		t.Fatalf("304 not counted as a success: %+v", st)
	}
	check("304", t0.Add(-200*day))

	ev.web.setStatus("/blog.xml", http.StatusInternalServerError, "")
	ev.poll(t, t0.Add(3*time.Hour))
	check("failed fetch", t0.Add(-200*day))

	ev.web.setStatus("/blog.xml", 0, "")
	ev.web.setFeed("/blog.xml", rss(post{"4", "New", "", t0.Add(4 * time.Hour)}))
	ev.poll(t, t0.Add(5*time.Hour))
	check("new post", t0.Add(4*time.Hour))
}

func TestUnwatchedSourceIsForgotten(t *testing.T) {
	ev := newEnv(t)
	acme := ev.feedTech("/blog.xml")
	fortinet := Technology{ID: "fortinet", Name: "Fortinet", KEV: []string{"Fortinet"}}
	ev.techs = []Technology{acme, fortinet}
	ev.web.setFeed("/blog.xml", rss())
	ev.poll(t, t0)
	ev.web.setStatus("/blog.xml", http.StatusNotFound, "")
	ev.poll(t, t0.Add(time.Hour))
	ev.poll(t, t0.Add(80*time.Hour))

	// Removed while failing: its state goes, so the digest does not list it.
	ev.techs = []Technology{fortinet}
	ev.poll(t, t0.Add(81*time.Hour))
	if st := ev.state(t, acme.Sources[0].Key("acme")); !st.BaselineAt.IsZero() || st.Failures != 0 {
		t.Fatalf("state kept after removal: %+v", st)
	}
	if err := ev.SendDigest(context.Background()); err != nil {
		t.Fatal(err)
	}
	if d := ev.notifier.digests[0]; len(d.Failing) != 0 {
		t.Errorf("digest lists a removed source: %+v", d.Failing)
	}

	// Watched again later: what was posted meanwhile is old news.
	ev.web.setStatus("/blog.xml", 0, "")
	ev.web.setFeed("/blog.xml", rss(post{"1", "Data breach at Acme", "", t0.Add(90 * time.Hour)}))
	ev.techs = []Technology{acme, fortinet}
	ev.poll(t, t0.Add(100*time.Hour))
	if len(ev.notifier.alerts) != 0 || len(ev.items(t)) != 0 {
		t.Errorf("re-added source sent old news: %+v", ev.notifier.alerts)
	}
}

func TestSourceKeys(t *testing.T) {
	techs := []Technology{
		{ID: "acme", Sources: []core.Source{{Type: "rss", URL: "https://acme.example/feed"}}, Packages: []string{"npm:next", "pypi:Django"}},
		{ID: "next", Packages: []string{"npm:next", "bad"}},
	}
	want := []string{"kev", "osv:PyPI", "osv:npm", "osv:npm:next", "osv:pypi:django", "rss:acme:https://acme.example/feed"}
	if got := engine.StateKeys(Pollers(nil, techs)); !slices.Equal(got, want) {
		t.Errorf("SourceKeys = %v, want %v", got, want)
	}
	if got := engine.StateKeys(Pollers(nil, nil)); got != nil {
		t.Errorf("engine.StateKeys(Pollers(nil, nil)) = %v", got)
	}
}

func TestPollLease(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{ev.feedTech("/blog.xml")}
	ev.web.setFeed("/blog.xml", rss())
	if ok, err := ev.Store.Lock("poll", t0, t0.Add(15*time.Minute)); !ok || err != nil {
		t.Fatalf("Lock = %v, %v", ok, err)
	}
	ev.now = t0.Add(time.Minute)
	if err := ev.Poll(context.Background()); !errors.Is(err, engine.ErrPollRunning) {
		t.Fatalf("Poll while another holds the lease = %v", err)
	}
	if n := ev.web.hitCount("/blog.xml"); n != 0 {
		t.Fatalf("polled %d times while the lease was held", n)
	}

	// The lease of a killed poll expires; a poll releases its own.
	ev.poll(t, t0.Add(15*time.Minute+time.Minute))
	if ok, err := ev.Store.Lock("poll", ev.now, ev.now.Add(15*time.Minute)); !ok || err != nil {
		t.Errorf("lease not released after Poll: %v, %v", ok, err)
	}
}

func TestKEVSkipsUnwatchedTechnology(t *testing.T) {
	ev := osvEnv(t)
	ev.web.addOSV(osvRec{ID: "GHSA-gone", Aliases: []string{"CVE-2026-8888"}, Published: t0.Add(5 * time.Minute),
		Modified: t0.Add(10 * time.Minute), Affected: npm("next"), DatabaseSpecific: sev("HIGH")})
	ev.poll(t, t0.Add(30*time.Minute))

	ev.techs = []Technology{{ID: "fortinet", Name: "Fortinet", KEV: []string{"Fortinet"}}}
	ev.web.addKEV(kevVuln{CVEID: "CVE-2026-8888", Vendor: "Vercel", Product: "Next.js", DateAdded: "2026-11-05"})
	ev.poll(t, t0.Add(time.Hour))
	if it := ev.items(t)[0]; it.Level != core.LevelDigest || FieldsOf(it.Entry).KEV || len(ev.notifier.alerts) != 0 {
		t.Errorf("unwatched item escalated: %+v, alerts %+v", it, ev.notifier.alerts)
	}
}

func TestAlertSentAgainWhenItsCVELandsInKEV(t *testing.T) {
	ev := osvEnv(t)
	ev.web.addOSV(osvRec{ID: "GHSA-crit", Aliases: []string{"CVE-2026-9999"}, Published: t0.Add(5 * time.Minute),
		Modified: t0.Add(10 * time.Minute), Affected: npm("next"), DatabaseSpecific: sev("CRITICAL")})
	ev.poll(t, t0.Add(30*time.Minute))
	if len(ev.notifier.alerts) != 1 || ev.notifier.alerts[0].update {
		t.Fatalf("alerts = %+v, want one new alert", ev.notifier.alerts)
	}

	ev.web.addKEV(kevVuln{CVEID: "CVE-2026-9999", Vendor: "Vercel", Product: "Next.js", DateAdded: "2026-11-07"})
	ev.poll(t, t0.Add(72*time.Hour))
	ev.poll(t, t0.Add(73*time.Hour))
	if len(ev.notifier.alerts) != 2 || !ev.notifier.alerts[1].update || !FieldsOf(ev.notifier.alerts[1].item.Entry).KEV {
		t.Errorf("alerts = %+v, want the alert sent once more as a KEV update", ev.notifier.alerts)
	}
}

func TestIncompleteWatchListForgetsNothing(t *testing.T) {
	ev := newEnv(t)
	acme := ev.feedTech("/blog.xml")
	ev.techs = []Technology{acme}
	ev.web.setFeed("/blog.xml", rss())
	ev.poll(t, t0)

	// acme is misspelt in foghorn.yaml for a while: Load resolves the rest.
	other := Technology{ID: "fortinet", Name: "Fortinet", KEV: []string{"Fortinet"}}
	ev.Load = func() (engine.Plan, error) {
		return Plan(ev.client, []Technology{other}), engine.ErrWatchListIncomplete
	}
	ev.poll(t, t0.Add(time.Hour))
	if st := ev.state(t, acme.Sources[0].Key("acme")); st.BaselineAt.IsZero() {
		t.Error("a typo cost acme its baseline")
	}
	if st := ev.state(t, "kev"); st.LastSuccess.IsZero() {
		t.Error("the technologies that resolved were not polled")
	}
}

func TestMatchChangeDoesNotAlertOnOldPosts(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{ev.feedTech("/blog.xml", "foo")}
	ev.web.setFeed("/blog.xml", rss())
	ev.poll(t, t0)
	ev.web.setFeed("/blog.xml", rss(post{"1", "Data breach at Acme", "", t0.Add(time.Minute)}))
	ev.poll(t, t0.Add(time.Hour)) // stored as drop: "foo" does not match

	ev.techs = []Technology{ev.feedTech("/blog.xml", "foo", "breach")}
	ev.poll(t, t0.Add(40*24*time.Hour))
	if len(ev.notifier.alerts) != 0 {
		t.Errorf("widening match alerted on a 40-day-old post: %+v", ev.notifier.alerts)
	}
}

// An edit that does not raise a post is stored, so widening match later
// does not level the post again, also when it is recent.
func TestMatchChangeAfterEditDoesNotAlert(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{ev.feedTech("/blog.xml", "foo")}
	ev.web.setFeed("/blog.xml", rss())
	ev.poll(t, t0)
	ev.web.setFeed("/blog.xml", rss(post{"1", "Data breach at Acme", "", t0.Add(time.Minute)}))
	ev.poll(t, t0.Add(time.Hour))
	ev.web.setFeed("/blog.xml", rss(post{"1", "Data breach at Acme", "3 comments", t0.Add(time.Minute)}))
	ev.poll(t, t0.Add(2*time.Hour)) // an edit, still drop

	ev.techs = []Technology{ev.feedTech("/blog.xml", "foo", "breach")}
	ev.poll(t, t0.Add(3*time.Hour))
	if len(ev.notifier.alerts) != 0 {
		t.Errorf("widening match alerted on an edited post: %+v", ev.notifier.alerts)
	}
	if items := ev.items(t); len(items) != 1 || items[0].Text != "3 comments" || items[0].Level != core.LevelDrop {
		t.Errorf("items = %+v, want the edit stored as drop", items)
	}
}

// An updated OSV record updates its item: the new summary is its title, and
// the record does not show up as a report from another source.
func TestOSVRecordUpdate(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{{ID: "next", Name: "Next.js", Packages: []string{"npm:next"}}}
	ev.web.addOSV(osvRec{ID: "GHSA-old", Published: t0.Add(-48 * time.Hour), Modified: t0.Add(-time.Hour), Affected: npm("next")})
	ev.poll(t, t0)
	ev.web.addOSV(osvRec{ID: "GHSA-1", Summary: "Bug in next", Published: t0.Add(5 * time.Minute), Modified: t0.Add(10 * time.Minute), Affected: npm("next")})
	ev.poll(t, t0.Add(30*time.Minute))
	ev.web.addOSV(osvRec{ID: "GHSA-1", Summary: "SSRF in next image optimizer", Published: t0.Add(5 * time.Minute), Modified: t0.Add(40 * time.Minute), Affected: npm("next")})
	ev.poll(t, t0.Add(time.Hour))
	if items := ev.items(t); len(items) != 1 || items[0].Title != "SSRF in next image optimizer" || items[0].Also != nil {
		t.Errorf("items = %+v, want one item with the new title and no reports", items)
	}
}

// A technology watching both the package and the KEV vendor gets one item
// for the CVE, which lists the KEV report once.
func TestMergedReportsAreListedOnce(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{{ID: "vm2", Name: "vm2", Packages: []string{"npm:vm2"}, KEV: []string{"vm2 project"}}}
	ev.web.addOSV(osvRec{ID: "GHSA-old", Published: t0.Add(-48 * time.Hour), Modified: t0.Add(-time.Hour), Affected: npm("vm2")})
	ev.poll(t, t0)

	ev.web.addOSV(osvRec{ID: "GHSA-esc", Aliases: []string{"CVE-2026-1111"}, Published: t0.Add(5 * time.Minute),
		Modified: t0.Add(10 * time.Minute), Affected: npm("vm2"), DatabaseSpecific: sev("HIGH")})
	ev.poll(t, t0.Add(30*time.Minute))
	if items := ev.items(t); len(items) != 1 || items[0].Reason != "severity HIGH" || items[0].Also != nil {
		t.Fatalf("after OSV: %+v", items)
	}

	ev.web.addKEV(kevVuln{CVEID: "CVE-2026-1111", Vendor: "vm2 project", Product: "vm2", DateAdded: "2026-11-04"})
	ev.poll(t, t0.Add(time.Hour))
	items := ev.items(t)
	if len(items) != 1 {
		t.Fatalf("got %d items, want the OSV item with the KEV report merged in", len(items))
	}
	if items[0].Level != core.LevelAlert || len(items[0].Also) != 1 || items[0].Also[0].Source != "kev" {
		t.Errorf("level %s, also %+v", items[0].Level, items[0].Also)
	}
}

// Separating an item keeps what CISA KEV said about it on every part, and
// merging it again brings back one item with one KEV report.
func TestSplitKeepsKEV(t *testing.T) {
	ev := newEnv(t)
	files := []string{filepath.Join(t.TempDir(), "a.json"), filepath.Join(t.TempDir(), "b.json")}
	var srcs []core.Source
	for _, file := range files {
		writeEntries(t, file)
		srcs = append(srcs, core.Source{Type: "exec", Command: []string{"cat", file}})
	}
	ev.techs = []Technology{{ID: "acme", Name: "Acme", Sources: srcs}}
	ev.poll(t, t0)
	for _, file := range files {
		writeEntries(t, file, core.Entry{GUID: file, Title: "Advisory of " + filepath.Base(file), Keys: []string{"CVE-2026-5555"}, Published: t0})
	}
	ev.poll(t, t0.Add(time.Hour))
	ev.web.addKEV(kevVuln{CVEID: "CVE-2026-5555", Vendor: "Acme", Product: "Gateway", Name: "Acme Gateway RCE", DateAdded: "2026-11-04"})
	ev.poll(t, t0.Add(2*time.Hour))
	kevReports := func(it core.Item) (n int) {
		for _, rep := range it.Also {
			if rep.Source == kevKey {
				n++
			}
		}
		return n
	}
	items := ev.items(t)
	if len(items) != 1 || len(items[0].Also) != 2 || kevReports(items[0]) != 1 || !FieldsOf(items[0].Entry).KEV {
		t.Fatalf("before the split: %+v", items)
	}
	check := func(want int) {
		t.Helper()
		items := ev.items(t)
		if len(items) != want {
			t.Fatalf("%d items, want %d", len(items), want)
		}
		for _, it := range items {
			if !FieldsOf(it.Entry).KEV || kevReports(it) != 1 || it.Level != core.LevelAlert {
				t.Errorf("item %d: level %s, %s, also %+v", it.ID, it.Level, it.Extra, it.Also)
			}
		}
	}
	alerts := len(ev.notifier.alerts)
	if _, err := engine.Split(ev.Store, Flavour, items[0].ID, ev.now); err != nil {
		t.Fatal(err)
	}
	check(2)
	ev.poll(t, t0.Add(3*time.Hour))
	check(2)
	if _, err := engine.Unsplit(ev.Store, Flavour, items[0].ID, ev.now); err != nil {
		t.Fatal(err)
	}
	ev.poll(t, t0.Add(4*time.Hour))
	check(1)
	if n := len(ev.notifier.alerts); n != alerts {
		t.Errorf("%d alerts sent by separating and merging", n-alerts)
	}
}
