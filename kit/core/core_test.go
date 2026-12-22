package core

import (
	"reflect"
	"testing"
	"time"
)

func TestParseSince(t *testing.T) {
	now := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	cases := map[string]time.Time{
		"7d":         now.AddDate(0, 0, -7),
		"24h":        now.Add(-24 * time.Hour),
		"2026-10-01": time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
	}
	for in, want := range cases {
		got, err := ParseSince(in, now)
		if err != nil || !got.Equal(want) {
			t.Errorf("%s: got %v %v, want %v", in, got, err, want)
		}
	}
	if _, err := ParseSince("soon", now); err == nil {
		t.Error("expected error")
	}
}

func TestLevel(t *testing.T) {
	if LevelAlert.Rank() <= LevelDigest.Rank() || LevelDigest.Rank() <= LevelDrop.Rank() {
		t.Error("Rank")
	}
	if _, err := ParseLevel("loud"); err == nil {
		t.Error("ParseLevel")
	}
}

func TestNeedsAttention(t *testing.T) {
	now := time.Date(2026, 11, 6, 8, 0, 0, 0, time.UTC)
	tests := []struct {
		name string
		st   SourceState
		want bool
	}{
		{"working", SourceState{FailingSince: now.Add(-100 * time.Hour)}, false},
		{"failing for an hour", SourceState{Failures: 2, FailingSince: now.Add(-time.Hour)}, false},
		{"failing for exactly 72 h", SourceState{Failures: 9, FailingSince: now.Add(-72 * time.Hour)}, false},
		{"failing for 73 h", SourceState{Failures: 9, FailingSince: now.Add(-73 * time.Hour)}, true},
	}
	for _, tt := range tests {
		if got := tt.st.NeedsAttention(now); got != tt.want {
			t.Errorf("%s: NeedsAttention = %v, want %v", tt.name, got, tt.want)
		}
	}
}

func TestSplitReports(t *testing.T) {
	post := Report{Source: "rss:acme:https://acme.example/feed", Title: "Follow-up"}
	kev := Report{Source: "kev", Title: "Acme flaw"}
	osv := Report{Source: "osv:npm:acme", Title: "Another record"}
	tests := []struct {
		name          string
		source        string
		posts, others []Report
	}{
		{"rss item", post.Source, []Report{post}, []Report{kev, osv}},
		{"exec item", "exec:acme:check", nil, []Report{post, kev, osv}},
		{"osv item: same source is the same issue", osv.Source, nil, []Report{post, kev, osv}},
	}
	for _, tt := range tests {
		it := Item{SourceKey: tt.source, Also: []Report{post, kev, osv}}
		posts, others := it.SplitReports()
		if !reflect.DeepEqual(posts, tt.posts) || !reflect.DeepEqual(others, tt.others) {
			t.Errorf("%s: posts %v, others %v; want %v, %v", tt.name, posts, others, tt.posts, tt.others)
		}
	}
	exec := Item{SourceKey: "exec:acme:check", Also: []Report{{Source: "exec:acme:check"}}}
	if posts, _ := exec.SplitReports(); len(posts) != 1 {
		t.Errorf("exec item: posts %v, want its own report", posts)
	}
}

func TestLooksFrozen(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		newest time.Time
		want   bool
	}{
		{time.Time{}, false}, // no dated entry yet
		{now.Add(-10 * 24 * time.Hour), false},
		{now.Add(-FrozenAfter), false},
		{now.Add(-FrozenAfter - time.Hour), true},
		{now.Add(time.Hour), false}, // dated in the future
	}
	for _, tt := range cases {
		if got := LooksFrozen(tt.newest, now); got != tt.want {
			t.Errorf("LooksFrozen(%v) = %v, want %v", tt.newest, got, tt.want)
		}
	}
}

func TestSourceLabel(t *testing.T) {
	tests := []struct{ key, want string }{
		{"rss:acme:https://acme.example/feed.xml?token=s3cret", "acme rss acme.example"},
		{"rss:acme:https://user:pass@acme.example/feed", "acme rss acme.example"},
		{"rss:acme:not a url?token=s3cret", "acme rss"},
		{"json:acme:https://user:pass@acme.example/feed?token=s3cret", "acme json acme.example"},
		{"exec:acme:/usr/local/bin/advisories --token s3cret", "acme exec /usr/local/bin/advisories"},
		{"page:acme:https://acme.example/calls/?token=s3cret", "acme page acme.example"},
		{"mail:acme:${ALERTS_USER}@mail.example.net/INBOX?from=alerts@board.example", "acme mail mail.example.net"},
		{"osv:npm", "osv:npm"},
		{"osv:npm:next", "osv:npm:next"},
		{"kev", "kev"},
	}
	for _, tt := range tests {
		if got := SourceLabel(tt.key); got != tt.want {
			t.Errorf("SourceLabel(%q) = %q, want %q", tt.key, got, tt.want)
		}
	}
}

func TestSourceLabelOfOwnPollers(t *testing.T) {
	for key, want := range map[string]string{
		"api:https://acme.example/v1?key=s3cret":       "api acme.example",
		"api:acme:https://acme.example/v1?key=s3cret":  "acme api acme.example",
		"api:v1:https://acme.example/x?key=s3cret":     "v1 api acme.example",
		"api:acme:eu:https://acme.example/?key=s3cret": "acme api",
		"api:acme:42": "api:acme:42",
	} {
		if got := SourceLabel(key); got != want {
			t.Errorf("SourceLabel(%q) = %q, want %q", key, got, want)
		}
	}
}

func TestUserAgent(t *testing.T) {
	for app, want := range map[App]string{
		{Command: "acme", Version: "1.2", URL: "https://acme.example"}: "acme/1.2 (+https://acme.example)",
		{Command: "acme"}: "acme/dev",
	} {
		if got := app.UserAgent(); got != want {
			t.Errorf("UserAgent = %q, want %q", got, want)
		}
	}
}
