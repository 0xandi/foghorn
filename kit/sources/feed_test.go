package sources

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

func TestFetchFeed(t *testing.T) {
	tests := []struct {
		file string
		want []core.Entry
	}{
		{"feed.rss", []core.Entry{
			{
				GUID:      "post-1",
				Title:     "Security incident on 21 Oct & follow-up",
				URL:       "https://example.com/blog/incident",
				Text:      "We detected unauthorized access.\nRotate your tokens.",
				Published: time.Date(2026, 10, 21, 18, 0, 0, 0, time.UTC),
			},
			{
				GUID:  "https://example.com/blog/dashboard",
				Title: "New dashboard",
				URL:   "https://example.com/blog/dashboard",
				Text:  "A nicer dashboard.",
			},
			{GUID: "Title only", Title: "Title only"},
		}},
		{"feed.atom", []core.Entry{
			{
				GUID:      "tag:example.com,2026:incident-7",
				Title:     "Breach notice",
				URL:       "https://status.example.com/incidents/7",
				Text:      "Update\nInvestigating.",
				Published: time.Date(2026, 10, 21, 12, 0, 0, 0, time.UTC),
			},
			{
				GUID:      "tag:example.com,2026:maint-1",
				Title:     "Maintenance",
				URL:       "https://status.example.com/maint/1",
				Text:      "Planned work.",
				Published: time.Date(2026, 10, 20, 6, 0, 0, 0, time.UTC), // from updated
			},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			srv := serveFile(t, tt.file)
			res, err := NewClient(testApp).FetchFeed(context.Background(), srv.URL, "", "")
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(res.Entries, tt.want) {
				t.Errorf("entries:\n got %+v\nwant %+v", res.Entries, tt.want)
			}
		})
	}
}

func TestFeedTitle(t *testing.T) {
	for in, want := range map[string]string{
		"Bug in Vec<T> parsing":        "Bug in Vec<T> parsing",
		"XSS in <svg> handling, a < b": "XSS in <svg> handling, a < b",
		"<em>New</em> release":         "New release",
		"Q&amp;A":                      "Q&A",
		"  two\n lines ":               "two lines",
	} {
		if got := feedTitle(in); got != want {
			t.Errorf("feedTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFetchFeedErrors(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{"not a feed", http.StatusOK, "<html><body>hello</body></html>", "parse feed"},
		{"server error", http.StatusInternalServerError, "", "500"},
		{"gone", http.StatusGone, "", "410"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				w.Write([]byte(tt.body))
			}))
			defer srv.Close()
			_, err := NewClient(testApp).FetchFeed(context.Background(), srv.URL, "", "")
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestFindFeed(t *testing.T) {
	rss, err := os.ReadFile("testdata/feed.rss")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/feed.xml", func(w http.ResponseWriter, _ *http.Request) { w.Write(rss) })
	mux.HandleFunc("/blog", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`<!doctype html><html><head><title>Blog</title>
<link rel="stylesheet" href="/style.css">
<link rel="alternate" type="application/rss+xml" title="Posts" href="feed.xml">
</head><body><a href="/other.xml">not this</a></body></html>`))
	})
	mux.HandleFunc("/plain", func(w http.ResponseWriter, _ *http.Request) {
		w.Write([]byte(`<html><head><title>No feed</title></head><body><link rel="alternate" type="application/rss+xml" href="/feed.xml"></body></html>`))
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	c := NewClient(testApp)

	for _, path := range []string{"/feed.xml", "/blog"} {
		got, n, err := c.FindFeed(context.Background(), srv.URL+path)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		if got != srv.URL+"/feed.xml" || n != 3 {
			t.Errorf("%s: FindFeed = %s, %d entries; want %s/feed.xml, 3", path, got, n, srv.URL)
		}
	}
	// A feed link outside <head> does not count.
	if _, _, err := c.FindFeed(context.Background(), srv.URL+"/plain"); err == nil {
		t.Error("/plain: expected an error")
	}
	if _, _, err := c.FindFeed(context.Background(), srv.URL+"/missing"); err == nil {
		t.Error("/missing: expected an error")
	}
}
