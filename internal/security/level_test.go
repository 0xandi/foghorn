package security

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
)

func TestFeedLevel(t *testing.T) {
	security := []string{"security"}
	tests := []struct {
		name  string
		entry core.Entry
		match []string
		want  core.Level
	}{
		{"no match list", core.Entry{Title: "New feature"}, nil, core.LevelDigest},
		{"match missed", core.Entry{Title: "New pricing"}, security, core.LevelDrop},
		{"match in text", core.Entry{Title: "Update", Text: "A security fix."}, security, core.LevelDigest},
		{"alert word in title", core.Entry{Title: "Security incident on 21 Oct"}, security, core.LevelAlert},
		{"alert word only in text", core.Entry{Title: "Security update", Text: "No breach."}, security, core.LevelDigest},
		{"breaches is not breach", core.Entry{Title: "Breaches elsewhere"}, nil, core.LevelDigest},
		{"compromised", core.Entry{Title: "Build server compromised"}, nil, core.LevelAlert},
		{"security disclosure", core.Entry{Title: "Security Disclosure: Wednesday October 21st"}, security, core.LevelAlert},
		{"source level wins", core.Entry{Title: "Weekly report", SourceLevel: core.LevelAlert}, nil, core.LevelAlert},
		{"source level drop", core.Entry{Title: "Data breach", SourceLevel: core.LevelDrop}, nil, core.LevelDrop},
		{"match beats source level", core.Entry{Title: "Weekly report", SourceLevel: core.LevelAlert}, security, core.LevelDrop},
		{"compromise is no alert word", core.Entry{Title: "No compromise on speed"}, nil, core.LevelDigest},
		{"CVE id counts as a match", core.Entry{Title: "Release 16.2", Text: "Fixes cve-2026-12345."}, security, core.LevelDigest},
		{"CVE id in the title", core.Entry{Title: "CVE-2026-1234 patched"}, security, core.LevelDigest},
		{"CVE id and alert word", core.Entry{Title: "Data breach", Text: "Tracked as CVE-2026-1234."}, security, core.LevelAlert},
		{"CVE id and source level", core.Entry{Title: "CVE-2026-1234", SourceLevel: core.LevelAlert}, security, core.LevelAlert},
		{"CVE id with 3 digits", core.Entry{Title: "Release", Text: "CVE-2026-123"}, security, core.LevelDrop},
		{"CVE id inside a word", core.Entry{Title: "Release", Text: "XCVE-2026-12345 and CVE-2026-12345x"}, security, core.LevelDrop},
	}
	for _, tt := range tests {
		if got, _ := FeedLevel(tt.entry, tt.match); got != tt.want {
			t.Errorf("%s: FeedLevel = %s, want %s", tt.name, got, tt.want)
		}
	}
}

func TestVulnLevel(t *testing.T) {
	tests := []struct {
		entry core.Entry
		want  core.Level
	}{
		{core.Entry{Extra: extra(Fields{KEV: true})}, core.LevelAlert},
		{core.Entry{Extra: extra(Fields{Malicious: true})}, core.LevelAlert},
		{core.Entry{Extra: extra(Fields{Severity: "CRITICAL"})}, core.LevelAlert},
		{core.Entry{Extra: extra(Fields{Severity: "HIGH"})}, core.LevelDigest},
		{core.Entry{}, core.LevelDigest},
	}
	for _, tt := range tests {
		if got, _ := VulnLevel(tt.entry); got != tt.want {
			t.Errorf("VulnLevel(%+v) = %s, want %s", tt.entry, got, tt.want)
		}
	}
}

func TestCheck(t *testing.T) {
	var posts []post
	for i := range 12 {
		title := fmt.Sprintf("Post %d", i)
		text := ""
		switch i {
		case 9:
			title = "Security incident"
		case 7:
			text = "Fixes CVE-2026-12345."
		}
		posts = append(posts, post{fmt.Sprint(i), title, text, t0.Add(time.Duration(i) * time.Hour)})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/blog.xml" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(rss(posts...)))
	}))
	defer srv.Close()
	tech := Technology{ID: "acme", Name: "Acme", Sources: []core.Source{
		{Type: "rss", URL: srv.URL + "/blog.xml", Match: []string{"security"}},
		{Type: "rss", URL: srv.URL + "/missing.xml"},
	}}

	results := engine.Check(context.Background(), NewClient("test").Client, tech.Subject(), Level)
	if len(results) != 2 {
		t.Fatalf("got %d results", len(results))
	}
	r := results[0]
	if r.Err != nil || len(r.Entries) != 10 || len(r.Levels) != 10 {
		t.Fatalf("result = err %v, %d entries, %d levels", r.Err, len(r.Entries), len(r.Levels))
	}
	for i, en := range r.Entries {
		if wantGUID := fmt.Sprint(11 - i); en.GUID != wantGUID {
			t.Errorf("entry %d = %s, want %s (newest first)", i, en.GUID, wantGUID)
		}
		want := core.LevelDrop
		switch en.GUID {
		case "9":
			want = core.LevelAlert
		case "7":
			want = core.LevelDigest
		}
		if r.Levels[i] != want {
			t.Errorf("entry %s level %s, want %s", en.GUID, r.Levels[i], want)
		}
	}
	if !r.Newest.Equal(t0.Add(11 * time.Hour)) {
		t.Errorf("Newest = %v, want the date of post 11", r.Newest)
	}
	if results[1].Err == nil || !results[1].Newest.IsZero() {
		t.Errorf("missing feed: err %v, Newest %v; want an error and no date", results[1].Err, results[1].Newest)
	}
}

func TestLevelReasons(t *testing.T) {
	feed := []struct {
		entry core.Entry
		match []string
		want  string
	}{
		{core.Entry{Title: "New pricing"}, []string{"security", "breach"}, "none of the feed's match words"},
		{core.Entry{Title: "Security advisory"}, []string{"breach", "security"}, `mentions "security"`},
		{core.Entry{Title: "Data breach at Acme"}, []string{"breach"}, `title says "data breach"`},
		{core.Entry{Title: "CVE fixed"}, nil, "security feed: every post counts"},
		{core.Entry{Title: "x", SourceLevel: core.LevelAlert}, nil, "the source rated it alert"},
		{core.Entry{Title: "Release", Text: "Fixes cve-2026-12345 and CVE-2026-23456."}, []string{"security"}, "names CVE-2026-12345"},
		{core.Entry{Title: "CVE-2026-0002 fixed", Text: "CVE-2026-0001"}, []string{"security"}, "names CVE-2026-0002"},
		{core.Entry{Title: "Security fix", Text: "CVE-2026-0001"}, []string{"security"}, `mentions "security"`},
	}
	for _, tt := range feed {
		if _, got := FeedLevel(tt.entry, tt.match); got != tt.want {
			t.Errorf("FeedLevel(%q, %q) reason = %q, want %q", tt.entry.Title, tt.match, got, tt.want)
		}
	}
	vuln := map[string]core.Entry{
		"actively exploited (CISA KEV)": {Extra: extra(Fields{KEV: true, Severity: "LOW"})},
		"malicious package":             {Extra: extra(Fields{Malicious: true})},
		"severity CRITICAL":             {Extra: extra(Fields{Severity: "critical"})},
		"severity HIGH":                 {Extra: extra(Fields{Severity: "HIGH"})},
		"advisory without a severity":   {},
	}
	for want, en := range vuln {
		if _, got := VulnLevel(en); got != want {
			t.Errorf("VulnLevel(%+v) reason = %q, want %q", en, got, want)
		}
	}
}
