package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

const testUA = "Foghorn/test (+https://github.com/0xandi/foghorn)"

// payload is Payload as a webhook reads it.
type payload struct {
	Payload
	Alert  *AlertJSON  `json:"alert"`
	Alerts []AlertJSON `json:"alerts"`
}

// request is what a test webhook received.
type request struct {
	method, path, contentType, userAgent string
	payload                              payload
	jsonErr                              error // body was not a Payload
}

// hook is an httptest webhook that records requests and answers status.
type hook struct {
	*httptest.Server
	mu   sync.Mutex
	reqs []request
}

func newHook(t *testing.T, status int) *hook {
	t.Helper()
	h := &hook{}
	h.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var p payload
		err := json.Unmarshal(body, &p)
		h.mu.Lock()
		h.reqs = append(h.reqs, request{r.Method, r.URL.Path, r.Header.Get("Content-Type"), r.UserAgent(), p, err})
		h.mu.Unlock()
		w.WriteHeader(status)
	}))
	t.Cleanup(h.Close)
	return h
}

func (h *hook) requests() []request {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]request(nil), h.reqs...)
}

var testItem = core.Item{
	ID:          7,
	SourceKey:   "osv:npm",
	SubjectID:   "nextjs",
	SubjectName: "Next.js",
	Entry: core.Entry{
		Title:     "Next.js middleware bypass @room",
		Text:      "An attacker can bypass middleware. More text.",
		URL:       "https://osv.dev/vulnerability/GHSA-abcd-efgh-ijkl",
		Keys:      []string{"CVE-2026-1234", "GHSA-abcd-efgh-ijkl"},
		Published: time.Date(2026, 11, 3, 10, 0, 0, 0, time.UTC),
	},
	Level: core.LevelAlert,
}

func TestToJSONHidesFeedURL(t *testing.T) {
	it := testItem
	it.SourceKey = "rss:acme:https://acme.example/feed.xml?token=s3cret"
	if got := ToJSON(it).Source; got != "acme rss acme.example" {
		t.Errorf("Source = %q", got)
	}
}

func TestToJSON(t *testing.T) {
	got := ToJSON(testItem)
	if got.ID != 7 || got.Level != "alert" || got.Subject != "nextjs" || got.SubjectName != "Next.js" ||
		got.Title != "Next.js middleware bypass ＠room" || got.Summary != "An attacker can bypass middleware." ||
		got.URL != testItem.URL || len(got.Keys) != 2 || got.Extra != nil ||
		!got.Published.Equal(testItem.Published) || got.Source != "osv:npm" {
		t.Errorf("ToJSON = %+v", got)
	}
}

// Webhooks get the grouped posts an alert lists, not only its first post.
func TestToJSONPosts(t *testing.T) {
	at := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	it := testItem
	it.SourceKey = "rss:acme:https://acme.example/feed.xml"
	it.AlertAt, it.SentAt = at, at.Add(-time.Hour) // the earlier post went out with the last alert
	it.Also = []core.Report{
		{Source: it.SourceKey, Title: "Earlier post", URL: "https://acme.example/earlier", SeenAt: at.Add(-time.Hour)},
		{Source: it.SourceKey, Title: "Second post @everyone", URL: "https://acme.example/second", SeenAt: at},
		{Source: it.SourceKey, Title: "Third post", URL: "javascript:alert(1)", SeenAt: at},
		{Source: "kev", Title: "Acme flaw", URL: "https://www.cisa.gov/", SeenAt: at},
	}
	want := []PostJSON{{"Second post ＠everyone", "https://acme.example/second"}, {"Third post", ""}}
	if got := ToJSON(it).Posts; !reflect.DeepEqual(got, want) {
		t.Errorf("Posts = %+v, want %+v", got, want)
	}
	if got := ToJSON(testItem).Posts; got != nil {
		t.Errorf("Posts of an item without grouped posts = %+v", got)
	}
}

func TestNewSenderValidation(t *testing.T) {
	ok := [][2][]string{
		{{"https://hooks.example.org/foghorn", "logger://"}, nil},
		{{"matrix://user:token@matrix.example.org/?rooms=!room:example.org"}, {"generic://hooks.example.org/x?token=abcd1234"}},
		{nil, nil},
	}
	for _, urls := range ok {
		if _, err := NewSender(urls[0], urls[1], testUA, testFormat); err != nil {
			t.Errorf("NewSender(%q, %q): %v", urls[0], urls[1], err)
		}
	}

	bad := []struct {
		alert, digest []string
		want, secret  string
	}{
		{[]string{"nosuchservice://secret-token-1@host.example"}, nil, "alert channel 1 (nosuchservice): ", "secret-token-1"},
		{[]string{"logger://", "matrix://matrix.example.org/?rooms=secret-room-2"}, nil, "alert channel 2 (matrix): ", "secret-room-2"},
		{nil, []string{"https://ok.example/", "http:///secret-path-3"}, "digest channel 2 (http): missing host", "secret-path-3"},
		{[]string{"::secret-junk-4"}, nil, "alert channel 1: not a valid URL", "secret-junk-4"},
	}
	for _, tt := range bad {
		_, err := NewSender(tt.alert, tt.digest, testUA, testFormat)
		if err == nil {
			t.Errorf("NewSender(%q, %q): want error", tt.alert, tt.digest)
			continue
		}
		if !strings.HasPrefix(err.Error(), tt.want) || strings.Contains(err.Error(), tt.secret) {
			t.Errorf("error %q: want prefix %q and no %q", err, tt.want, tt.secret)
		}
	}
}

func TestSenderWebhook(t *testing.T) {
	h := newHook(t, http.StatusNoContent)
	s, err := NewSender([]string{h.URL + "/alert"}, []string{h.URL + "/digest"}, testUA, testFormat)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	if err := s.Alert(ctx, testItem); err != nil {
		t.Fatal(err)
	}
	update := testItem
	update.SentAt = time.Date(2026, 11, 4, 8, 0, 0, 0, time.UTC) // the first alert went out
	if err := s.Alert(ctx, update); err != nil {
		t.Fatal(err)
	}
	if err := s.Digest(ctx, core.Digest{}); err != nil {
		t.Fatal(err)
	}
	d := core.Digest{
		Until:   time.Date(2026, 11, 4, 8, 0, 0, 0, time.UTC),
		Items:   []core.Item{testItem},
		Failing: []core.SourceState{{Key: "kev", LastError: "timeout"}},
	}
	if err := s.Digest(ctx, d); err != nil {
		t.Fatal(err)
	}
	if err := s.Test(ctx); err != nil {
		t.Fatal(err)
	}

	reqs := h.requests()
	if len(reqs) != 6 {
		t.Fatalf("got %d requests, want 6 (an empty digest is the heartbeat and goes out too)", len(reqs))
	}
	for _, r := range reqs {
		if r.method != http.MethodPost || r.contentType != "application/json" || r.userAgent != testUA || r.jsonErr != nil {
			t.Errorf("request %s %s: content type %q, user agent %q, json error %v", r.method, r.path, r.contentType, r.userAgent, r.jsonErr)
		}
	}

	alert := reqs[0]
	if alert.path != "/alert" || alert.payload.Type != "alert" || alert.payload.Text != testFormat.Alert(testItem) {
		t.Errorf("alert request = %+v", alert)
	}
	if a := alert.payload.Alert; a == nil || a.ID != 7 || a.Title != "Next.js middleware bypass ＠room" {
		t.Errorf("alert payload = %+v", a)
	}
	if u := reqs[1].payload; u.Type != "alert_update" || u.Text != testFormat.Alert(update) || u.Alert == nil {
		t.Errorf("update payload = %+v", u)
	}
	if quiet := reqs[2].payload; reqs[2].path != "/digest" || quiet.Type != "digest" || quiet.Text != testFormat.Digest(core.Digest{}) {
		t.Errorf("empty digest request = %+v", reqs[2])
	}
	dg := reqs[3]
	if dg.path != "/digest" || dg.payload.Type != "digest" || dg.payload.Text != testFormat.Digest(d) ||
		len(dg.payload.Alerts) != 1 || dg.payload.Alerts[0].ID != 7 ||
		len(dg.payload.Failing) != 1 || dg.payload.Failing[0] != "kev" || dg.payload.Alert != nil {
		t.Errorf("digest request = %+v", dg)
	}
	if reqs[4].path != "/alert" || reqs[5].path != "/digest" || reqs[4].payload.Type != "test" || reqs[5].payload.Text == "" {
		t.Errorf("test requests = %+v, %+v", reqs[4], reqs[5])
	}
}

func TestSenderShoutrrr(t *testing.T) {
	s, err := NewSender([]string{"logger://"}, []string{"logger://"}, testUA, testFormat)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Alert(context.Background(), testItem); err != nil {
		t.Errorf("Alert via logger: %v", err)
	}
	if err := s.Test(context.Background()); err != nil {
		t.Errorf("Test via logger: %v", err)
	}
}

func TestSenderErrorsHideURLs(t *testing.T) {
	failing := newHook(t, http.StatusInternalServerError)
	good := newHook(t, http.StatusOK)
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()

	failingURL := failing.URL + "/hook?token=s3cr3t-webhook-token"
	closedURL := closed.URL + "/hook/secret-path-token?key=another-s3cr3t"
	// generic:// goes through Shoutrrr, which posts to the same failing hook.
	shoutrrrURL := "generic://" + strings.TrimPrefix(failing.URL, "http://") + "/hook?token=shoutrrr-s3cr3t&disabletls=yes"

	s, err := NewSender([]string{failingURL, good.URL, closedURL, shoutrrrURL}, nil, testUA, testFormat)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Alert(context.Background(), testItem)
	if err == nil {
		t.Fatal("want an error")
	}
	msg := err.Error()
	for _, want := range []string{"alert channel 1 (http): HTTP status 500", "alert channel 3 (http): ", "alert channel 4 (generic): "} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q lacks %q", msg, want)
		}
	}
	for _, secret := range []string{"s3cr3t", "secret-path-token", failing.URL, closed.URL, "alert channel 2"} {
		if strings.Contains(msg, secret) {
			t.Errorf("error %q contains %q", msg, secret)
		}
	}
	if n := len(good.requests()); n != 1 {
		t.Errorf("good channel got %d requests, want 1 (all URLs are tried)", n)
	}
	if n := len(failing.requests()); n != 2 {
		t.Errorf("failing hook got %d requests, want 2 (webhook and Shoutrrr generic)", n)
	}
}

func TestRedact(t *testing.T) {
	raw := "ntfy://alice-user:pa55word@ntfy.example.org/topic-s3cr3t/hook?auth=tok%2Fen1234#frag"
	msg := `Post "ntfy://alice-user:pa55word@ntfy.example.org/topic-s3cr3t/hook?auth=tok%2Fen1234#frag": ` +
		"login alice-user failed with pa55word for topic-s3cr3t on ntfy.example.org, token tok/en1234, webhook"
	got := redact(msg, raw)
	for _, secret := range []string{"alice-user", "pa55word", "topic-s3cr3t", "ntfy.example.org", "tok%2Fen1234", "tok/en1234"} {
		if strings.Contains(got, secret) {
			t.Errorf("redact left %q in %q", secret, got)
		}
	}
	for _, word := range []string{"login", "failed with", "webhook"} {
		if !strings.Contains(got, word) {
			t.Errorf("redact removed %q: %q", word, got)
		}
	}
}

func TestPrinter(t *testing.T) {
	var buf bytes.Buffer
	p := Printer{W: &buf, Format: testFormat}
	ctx := context.Background()

	if err := p.Alert(ctx, testItem); err != nil {
		t.Fatal(err)
	}
	if want := testFormat.Alert(testItem) + "\n\n"; buf.String() != want {
		t.Errorf("Alert printed %q, want %q", buf.String(), want)
	}

	buf.Reset()
	if err := p.Digest(ctx, core.Digest{}); err != nil || buf.String() != testFormat.Digest(core.Digest{})+"\n" {
		t.Errorf("empty digest printed %q, err %v; want the health summary", buf.String(), err)
	}
	buf.Reset()
	d := core.Digest{Items: []core.Item{testItem}}
	if err := p.Digest(ctx, d); err != nil {
		t.Fatal(err)
	}
	if want := testFormat.Digest(d) + "\n"; buf.String() != want {
		t.Errorf("Digest printed %q, want %q", buf.String(), want)
	}

	// A dry run prints every item: its database is gone afterwards.
	buf.Reset()
	if err := p.Digest(ctx, longDigest()); err != nil {
		t.Fatal(err)
	}
	if got := buf.String(); !strings.Contains(got, "Item 29 ") || strings.Contains(got, "more items") {
		t.Errorf("long digest printed %d bytes, want all 30 items and no cut:\n%s", len(got), got)
	}
}

// flaky is a webhook that fails while down is set.
type flaky struct {
	mu   sync.Mutex
	down bool
	got  []Payload
}

func (f *flaky) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var p Payload
	json.NewDecoder(r.Body).Decode(&p)
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	f.got = append(f.got, p)
}

func (f *flaky) setDown(down bool) { f.mu.Lock(); f.down = down; f.mu.Unlock() }
func (f *flaky) count() int        { f.mu.Lock(); defer f.mu.Unlock(); return len(f.got) }

func TestSenderAlertRetryGoesOnlyToFailedChannels(t *testing.T) {
	good, bad := &flaky{}, &flaky{down: true}
	gs, bs := httptest.NewServer(good), httptest.NewServer(bad)
	defer gs.Close()
	defer bs.Close()
	s, err := NewSender([]string{gs.URL, bs.URL}, nil, testUA, testFormat)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	if err := s.Alert(ctx, testItem); err == nil {
		t.Fatal("want an error from the failing channel")
	}
	if err := s.Alert(ctx, testItem); err == nil {
		t.Fatal("want an error while the channel is still down")
	}
	bad.setDown(false)
	if err := s.Alert(ctx, testItem); err != nil {
		t.Fatal(err)
	}
	if good.count() != 1 || bad.count() != 1 {
		t.Fatalf("alert reached good %d times and bad %d times, want 1 each", good.count(), bad.count())
	}
}

func TestSenderDigestNeedsOneURL(t *testing.T) {
	good, bad := newHook(t, http.StatusOK), newHook(t, http.StatusBadGateway)
	d := core.Digest{
		Since:   time.Date(2026, 11, 3, 8, 0, 0, 0, time.UTC),
		Until:   time.Date(2026, 11, 4, 8, 0, 0, 0, time.UTC),
		Items:   []core.Item{testItem},
		Failing: []core.SourceState{{Key: "kev", LastError: "timeout"}},
	}
	ctx := context.Background()

	s, err := NewSender(nil, []string{bad.URL, good.URL}, testUA, testFormat)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Digest(ctx, d); err != nil {
		t.Errorf("one URL accepted the digest: want nil, got %v", err)
	}
	g, b := good.requests(), bad.requests()
	if len(g) != 1 || len(b) != 1 || g[0].payload.Text != testFormat.Digest(d) || !reflect.DeepEqual(g[0].payload, b[0].payload) {
		t.Errorf("want the same whole digest on both URLs, got %+v and %+v", g, b)
	}

	s, err = NewSender(nil, []string{bad.URL, bad.URL + "/2"}, testUA, testFormat)
	if err != nil {
		t.Fatal(err)
	}
	err = s.Digest(ctx, d)
	for _, want := range []string{"digest channel 1 (http): HTTP status 502", "digest channel 2 (http): HTTP status 502"} {
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("no URL accepted the digest: error %v lacks %q", err, want)
		}
	}
}

func TestSenderUpdateReachesEveryChannel(t *testing.T) {
	a, b := &flaky{}, &flaky{down: true}
	as, bs := httptest.NewServer(a), httptest.NewServer(b)
	defer as.Close()
	defer bs.Close()
	s, err := NewSender([]string{as.URL, bs.URL}, nil, testUA, testFormat)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	it := testItem
	it.AlertAt = time.Date(2026, 11, 4, 8, 0, 0, 0, time.UTC)
	if err := s.Alert(ctx, it); err == nil {
		t.Fatal("want an error from the failing channel")
	}
	// Before b recovers, the item is alerted again.
	b.setDown(false)
	it.AlertAgain(it.AlertAt.Add(time.Hour), "now confirmed")
	if err := s.Alert(ctx, it); err != nil {
		t.Fatal(err)
	}
	if a.count() != 2 || b.count() != 1 {
		t.Fatalf("a got %d, b got %d; want a both alerts and b the update", a.count(), b.count())
	}
}

func TestSenderDigestNamesFailedChannels(t *testing.T) {
	alertOK, digestOK, digestDown := newHook(t, http.StatusOK), newHook(t, http.StatusOK), newHook(t, http.StatusBadGateway)
	down := &flaky{down: true}
	ds := httptest.NewServer(down)
	defer ds.Close()
	s, err := NewSender([]string{alertOK.URL, ds.URL + "/hook?token=s3cr3t-alert-token"},
		[]string{digestDown.URL + "/s3cr3t-digest-path", digestOK.URL}, testUA, testFormat)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	lastDigest := func() string {
		t.Helper()
		reqs := digestOK.requests()
		return reqs[len(reqs)-1].payload.Text
	}

	if err := s.Alert(ctx, testItem); err == nil {
		t.Fatal("want an error from the alert channel that is down")
	}
	if err := s.Digest(ctx, core.Digest{}); err != nil {
		t.Fatal(err)
	}
	text := lastDigest()
	if !strings.Contains(text, "\nChannels whose last send failed\n- alert channel 2 (http): HTTP status 502") ||
		strings.Contains(text, "digest channel") {
		t.Errorf("first digest should name alert channel 2 only:\n%s", text)
	}

	// Alert channel 2 recovers; digest channel 1 failed the last digest.
	down.setDown(false)
	if err := s.Alert(ctx, testItem); err != nil {
		t.Fatal(err)
	}
	if err := s.Digest(ctx, core.Digest{}); err != nil {
		t.Fatal(err)
	}
	text = lastDigest()
	if !strings.Contains(text, "- digest channel 1 (http): HTTP status 502") || strings.Contains(text, "alert channel") {
		t.Errorf("second digest should name digest channel 1 only:\n%s", text)
	}
	for _, r := range digestOK.requests() {
		if strings.Contains(r.payload.Text, "s3cr3t") || strings.Contains(r.payload.Text, ds.URL) {
			t.Errorf("digest shows a channel URL:\n%s", r.payload.Text)
		}
	}
}
