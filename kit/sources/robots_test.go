package sources

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestParseRobots(t *testing.T) {
	const txt = `# comment
User-agent: *
Disallow: /private/
Allow: /private/open$

User-agent: otherbot
User-agent: TestApp
Disallow: /
Allow: /calls/
Disallow: /calls/*.pdf$
Disallow: /calls/draft
`
	tests := []struct {
		token, path string
		want        bool
	}{
		{"testapp", "/", false},
		{"testapp", "/calls/", true},
		{"testapp", "/calls/one", true},
		{"testapp", "/calls/one.pdf", false},
		{"testapp", "/calls/one.pdf?x=1", true},
		{"testapp", "/calls/drafts", false},
		{"testapp", "/private/", false}, // its own group, "/" disallowed
		{"somebot", "/", true},
		{"somebot", "/private/x", false},
		{"somebot", "/private/open", true},
		{"somebot", "/private/open/x", false},
	}
	for _, tt := range tests {
		if got := allowedBy(parseRobots([]byte(txt), tt.token), tt.path); got != tt.want {
			t.Errorf("%s %s: allowed = %v, want %v", tt.token, tt.path, got, tt.want)
		}
	}
	// An own group without rules allows everything, whatever "*" says.
	if !allowedBy(parseRobots([]byte("User-agent: *\nDisallow: /\n\nUser-agent: testapp\nDisallow:\n"), "testapp"), "/x") {
		t.Error("an empty Disallow in the app's own group must allow")
	}
}

func TestAllowed(t *testing.T) {
	var robots atomic.Int32
	code := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/robots.txt" {
			robots.Add(1)
			if got := r.Header.Get("User-Agent"); got != "testapp/dev" {
				t.Errorf("User-Agent = %q", got)
			}
			w.WriteHeader(code)
			w.Write([]byte("User-agent: testapp\nDisallow: /no/\n"))
			return
		}
	}))
	defer srv.Close()
	c := NewClient(testApp)
	ctx := context.Background()
	if ok, err := c.Allowed(ctx, srv.URL+"/yes/page"); !ok || err != nil {
		t.Errorf("allowed page: %v, %v", ok, err)
	}
	if ok, err := c.Allowed(ctx, srv.URL+"/no/page"); ok || err != nil {
		t.Errorf("disallowed page: %v, %v", ok, err)
	}
	if n := robots.Load(); n != 1 {
		t.Errorf("robots.txt read %d times, want once (cached)", n)
	}

	// 404: everything allowed; 5xx: nothing this time, as ErrRobots.
	for _, tc := range []struct {
		code int
		ok   bool
		err  bool
	}{{http.StatusNotFound, true, false}, {http.StatusServiceUnavailable, false, true}} {
		code = tc.code
		robotsCache.Lock()
		clear(robotsCache.m)
		robotsCache.Unlock()
		ok, err := c.Allowed(ctx, srv.URL+"/no/page")
		if ok != tc.ok || (err != nil) != tc.err || err != nil && !errors.Is(err, ErrRobots) {
			t.Errorf("robots.txt %d: %v, %v", tc.code, ok, err)
		}
	}
}
