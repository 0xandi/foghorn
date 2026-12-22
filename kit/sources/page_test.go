package sources

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/0xandi/foghorn/kit/core"
)

const listPage = `<!doctype html><html><head><title>Calls</title>
<script>var a = '<a href="/calls/fake">Fake</a>';</script></head><body>
<nav><a href="/">Home</a> <a href="/about/">About us</a> <a href="/calls/">Calls</a></nav>
<ul>
<li><a href="/calls/spring-gig">Spring <b>gig</b>
  at the   hall</a></li>
<li><a href="spring-gig#details">Details</a></li>
<li><a href="/calls/empty"><img src="x.png"></a></li>
<li><a href="https://other.example/calls/away">Elsewhere</a></li>
<li><a href="/calls/summer?id=2">Summer &amp; sun</a></li>
<li><a href="#top">Top</a></li>
<li><a href="mailto:x@y.example">Mail</a></li>
</ul></body></html>`

func TestParsePage(t *testing.T) {
	entries, err := parsePage([]byte(listPage), "https://org.example/calls/", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []core.Entry{
		{GUID: "https://org.example/calls/spring-gig", URL: "https://org.example/calls/spring-gig", Title: "Spring gig at the hall"},
		{GUID: "https://org.example/calls/summer?id=2", URL: "https://org.example/calls/summer?id=2", Title: "Summer & sun"},
	}
	if len(entries) != len(want) {
		t.Fatalf("got %d entries: %+v", len(entries), entries)
	}
	for i := range want {
		if entries[i].GUID != want[i].GUID || entries[i].URL != want[i].URL || entries[i].Title != want[i].Title {
			t.Errorf("entry %d = %+v, want %+v", i, entries[i], want[i])
		}
	}

	// Links sets the prefix; "/" takes every link of the host but the page.
	entries, _ = parsePage([]byte(listPage), "https://org.example/calls/", "/")
	var titles []string
	for _, en := range entries {
		titles = append(titles, en.Title)
	}
	if got := strings.Join(titles, "|"); got != "Home|About us|Spring gig at the hall|Summer & sun" {
		t.Errorf("links /: %s", got)
	}
}

func TestLinksOf(t *testing.T) {
	for in, want := range map[string]string{"": "/", "/": "/", "/calls/": "/calls/", "/calls/index.html": "/calls/", "/calls": "/", "/a/b/c": "/a/b/"} {
		if got := linksOf(in); got != want {
			t.Errorf("linksOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestParsePageCap(t *testing.T) {
	var b strings.Builder
	for i := range 300 {
		b.WriteString(`<a href="/x/` + strings.Repeat("a", i+1) + `">Item</a>`)
	}
	entries, _ := parsePage([]byte(b.String()), "https://org.example/x/", "")
	if len(entries) != maxPageEntries {
		t.Errorf("got %d entries, want %d", len(entries), maxPageEntries)
	}
}

func TestFetchPage(t *testing.T) {
	disallow := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/robots.txt":
			if disallow {
				w.Write([]byte("User-agent: *\nDisallow: /calls/\n"))
			} else {
				w.Write([]byte("User-agent: *\nDisallow: /private/\n"))
			}
		case "/moved/":
			http.Redirect(w, r, "/private/", http.StatusFound)
		case "/private/":
			w.Write([]byte(`<a href="/private/secret">Secret</a>`))
		case "/calls/":
			if r.Header.Get("If-None-Match") == `"v1"` {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			w.Header().Set("ETag", `"v1"`)
			w.Write([]byte(`<a href="/calls/one">One</a>`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	clearRobots()
	c := NewClient(testApp)
	src := core.Source{Type: "page", URL: srv.URL + "/calls/"}
	res, err := c.FetchPage(context.Background(), src, "", "")
	if err != nil || len(res.Entries) != 1 || res.Entries[0].Title != "One" || res.ETag != `"v1"` {
		t.Fatalf("FetchPage = %+v, %v", res, err)
	}
	res, err = c.FetchPage(context.Background(), src, `"v1"`, "")
	if err != nil || !res.NotModified {
		t.Errorf("conditional FetchPage = %+v, %v", res, err)
	}
	// An allowed page that redirects to a disallowed one is not read.
	moved := core.Source{Type: "page", URL: srv.URL + "/moved/"}
	if res, err := c.FetchPage(context.Background(), moved, "", ""); !errors.Is(err, ErrRobots) {
		t.Errorf("redirect to a disallowed page: %+v, %v, want ErrRobots", res, err)
	}
	disallow = true
	clearRobots()
	if _, err := c.FetchPage(context.Background(), src, "", ""); !errors.Is(err, ErrRobots) {
		t.Errorf("disallowed page: %v, want ErrRobots", err)
	}
}

func clearRobots() {
	robotsCache.Lock()
	clear(robotsCache.m)
	robotsCache.Unlock()
}
