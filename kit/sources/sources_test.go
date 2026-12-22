package sources

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

var testApp = core.App{Name: "Testapp", Command: "testapp"}

// serveFile answers every request with a testdata file.
func serveFile(t *testing.T, name string) *httptest.Server {
	t.Helper()
	data, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(data)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestNewClient(t *testing.T) {
	c := NewClient(core.App{Command: "testapp", Version: "1.2.3", URL: "https://testapp.example"})
	if want := "testapp/1.2.3 (+https://testapp.example)"; c.UserAgent != want {
		t.Errorf("UserAgent = %q, want %q", c.UserAgent, want)
	}
	if c.HTTP.Timeout != 30*time.Second {
		t.Errorf("unexpected defaults: %+v", c)
	}
}

func TestConditionalGET(t *testing.T) {
	feed, err := os.ReadFile("testdata/feed.rss")
	if err != nil {
		t.Fatal(err)
	}
	const etag, lastMod = `"v1"`, "Wed, 04 Nov 2026 20:00:05 GMT"
	var agents []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		agents = append(agents, r.Header.Get("User-Agent"))
		if r.Header.Get("If-None-Match") == etag && r.Header.Get("If-Modified-Since") == lastMod {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		w.Header().Set("Last-Modified", lastMod)
		w.Write(feed)
	}))
	defer srv.Close()
	c := NewClient(testApp)

	first, err := c.FetchFeed(context.Background(), srv.URL, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if first.NotModified || len(first.Entries) == 0 || first.ETag != etag || first.LastModified != lastMod {
		t.Fatalf("first fetch = %+v", first)
	}

	second, err := c.FetchFeed(context.Background(), srv.URL, first.ETag, first.LastModified)
	if err != nil {
		t.Fatal(err)
	}
	if !second.NotModified || len(second.Entries) != 0 {
		t.Fatalf("second fetch = %+v, want NotModified without entries", second)
	}
	if second.ETag != etag || second.LastModified != lastMod {
		t.Errorf("304 lost validators: %+v", second)
	}
	for _, ua := range agents {
		if ua != c.UserAgent {
			t.Errorf("User-Agent = %q, want %q", ua, c.UserAgent)
		}
	}
}

func TestRetryLaterError(t *testing.T) {
	future := time.Now().Add(2 * time.Hour).UTC().Truncate(time.Second)
	tests := []struct {
		name       string
		status     int
		retryAfter string
		want       time.Duration // from now; ignored when wantUntil is set
		wantUntil  time.Time
	}{
		{"429 seconds", http.StatusTooManyRequests, "120", 2 * time.Minute, time.Time{}},
		{"503 http date", http.StatusServiceUnavailable, future.Format(http.TimeFormat), 0, future},
		{"429 no header", http.StatusTooManyRequests, "", time.Hour, time.Time{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tt.retryAfter != "" {
					w.Header().Set("Retry-After", tt.retryAfter)
				}
				w.WriteHeader(tt.status)
			}))
			defer srv.Close()
			start := time.Now()
			_, err := NewClient(testApp).FetchFeed(context.Background(), srv.URL, "", "")
			var rl *RetryLaterError
			if !errors.As(err, &rl) {
				t.Fatalf("err = %v, want *RetryLaterError", err)
			}
			if rl.Status != tt.status {
				t.Errorf("Status = %d, want %d", rl.Status, tt.status)
			}
			if !tt.wantUntil.IsZero() {
				if !rl.Until.Equal(tt.wantUntil) {
					t.Errorf("Until = %v, want %v", rl.Until, tt.wantUntil)
				}
				return
			}
			if lo, hi := start.Add(tt.want), time.Now().Add(tt.want); rl.Until.Before(lo) || rl.Until.After(hi) {
				t.Errorf("Until = %v, want between %v and %v", rl.Until, lo, hi)
			}
		})
	}
}

func TestRetryAfter(t *testing.T) {
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		in   string
		want time.Time
	}{
		{"30", now.Add(30 * time.Second)},
		{" 0 ", now},
		{"Wed, 04 Nov 2026 13:00:00 GMT", now.Add(time.Hour)},
		{"Wed, 04 Nov 2026 11:00:00 GMT", now.Add(-time.Hour)}, // past date: retry now
		{"", now.Add(time.Hour)},
		{"soon", now.Add(time.Hour)},
		{"-5", now.Add(time.Hour)},
		{"99999999999", now.Add(maxRetryAfter)},
		{"Fri, 01 Jan 2100 00:00:00 GMT", now.Add(maxRetryAfter)},
	}
	for _, tt := range tests {
		if got := retryAfter(tt.in, now); !got.Equal(tt.want) {
			t.Errorf("retryAfter(%q) = %v, want %v", tt.in, got, tt.want)
		}
	}
}

func TestErrorsHideSecrets(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	defer srv.Close()
	c := NewClient(testApp)
	secretURL := strings.Replace(srv.URL, "http://", "http://user:s3cret@", 1) + "/feed?token=s3cret"

	_, err := c.FetchFeed(context.Background(), secretURL, "", "")
	if err == nil || !strings.Contains(err.Error(), "404") {
		t.Fatalf("err = %v, want one naming status 404", err)
	}
	if strings.Contains(err.Error(), "s3cret") {
		t.Errorf("error leaks the secret: %v", err)
	}

	srv.Close() // now the connection is refused
	_, err = c.FetchFeed(context.Background(), secretURL, "", "")
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("err = %v, want an error without the secret", err)
	}
}

func TestBodyCap(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(bytes.Repeat([]byte(" "), maxFeedBytes+1))
	}))
	defer srv.Close()
	_, err := NewClient(testApp).FetchFeed(context.Background(), srv.URL, "", "")
	if err == nil || !strings.Contains(err.Error(), "larger than 10 MB") {
		t.Fatalf("err = %v, want size error", err)
	}
}

func TestRefuseLinkLocal(t *testing.T) {
	tests := []struct {
		address string
		refused bool
	}{
		{"169.254.169.254:80", true},
		{"169.254.0.1:443", true},
		{"169.254.255.255:80", true},
		{"[fe80::1]:80", true},
		{"[fe80::1%en0]:80", true},
		{"[febf:ffff::1]:80", true},
		{"[::ffff:169.254.169.254]:80", true},
		{"[fd00:ec2::254]:80", true},
		{"100.100.100.200:80", true},
		{"[::ffff:100.100.100.200]:80", true},
		{"100.100.100.201:80", false},
		{"127.0.0.1:8080", false},
		{"[::1]:80", false},
		{"10.0.0.5:80", false},
		{"172.16.0.1:80", false},
		{"192.168.1.10:80", false},
		{"[fd00::1]:80", false},
		{"[fd00:ec2::253]:80", false},
		{"169.253.255.255:80", false},
		{"[fec0::1]:80", false},
		{"93.184.215.14:443", false},
		{"[2606:4700::1]:443", false},
	}
	for _, tt := range tests {
		err := refuseLinkLocal("tcp", tt.address, nil)
		switch {
		case tt.refused && (err == nil || !strings.Contains(err.Error(), "refusing to connect to link-local address")):
			t.Errorf("%s: err = %v, want refused", tt.address, err)
		case !tt.refused && err != nil:
			t.Errorf("%s: err = %v, want allowed", tt.address, err)
		}
	}
	if err := refuseLinkLocal("tcp", "[::ffff:169.254.169.254]:80", nil); err == nil || !strings.HasSuffix(err.Error(), " 169.254.169.254") {
		t.Errorf("IPv4-mapped address not shown as IPv4: %v", err)
	}
}

// Cloud metadata services sit at link-local addresses; a feed URL, a
// redirect or a DNS name pointing there must not reach them.
func TestFetchRefusesLinkLocal(t *testing.T) {
	c := NewClient(testApp)
	c.HTTP.Transport.(*http.Transport).Proxy = nil // a proxy from the environment would connect instead
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	_, err := c.FetchFeed(ctx, "http://169.254.169.254/latest/meta-data/", "", "")
	if err == nil || !strings.Contains(err.Error(), "refusing to connect to link-local address 169.254.169.254") {
		t.Fatalf("err = %v, want link-local refusal", err)
	}
	if d := time.Since(start); d > time.Second {
		t.Errorf("refusal took %s, want it before connecting", d)
	}

	// A redirect from an allowed server is refused the same way.
	srv := httptest.NewServer(http.RedirectHandler("http://169.254.169.254/latest/meta-data/", http.StatusFound))
	defer srv.Close()
	_, err = c.FetchFeed(ctx, srv.URL, "", "")
	if err == nil || !strings.Contains(err.Error(), "refusing to connect to link-local address") {
		t.Errorf("redirect: err = %v, want link-local refusal", err)
	}
}

// The transport keeps http.DefaultTransport's settings, proxies included.
func TestNewClientTransport(t *testing.T) {
	tr, ok := NewClient(testApp).HTTP.Transport.(*http.Transport)
	if !ok || tr.Proxy == nil || tr.DialContext == nil || tr.TLSHandshakeTimeout != http.DefaultTransport.(*http.Transport).TLSHandshakeTimeout {
		t.Errorf("transport = %+v, want a clone of http.DefaultTransport with its own dialer", tr)
	}
}
