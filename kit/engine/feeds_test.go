package engine

import (
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

const day = 24 * time.Hour

var t0 = time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)

func TestCapOld(t *testing.T) {
	const reason = `mentions "security"`
	tests := []struct {
		name       string
		published  time.Time
		level      core.Level
		wantLevel  core.Level
		wantReason string
	}{
		{"old alert", t0.Add(-30 * day), core.LevelAlert, core.LevelDigest, `old post, published 5 Oct 2026 (mentions "security")`},
		{"old digest", t0.Add(-15 * day), core.LevelDigest, core.LevelDigest, `old post, published 20 Oct 2026 (mentions "security")`},
		{"old drop stays drop", t0.Add(-30 * day), core.LevelDrop, core.LevelDrop, reason},
		{"exactly 14 days", t0.Add(-14 * day), core.LevelAlert, core.LevelAlert, reason},
		{"recent", t0.Add(-time.Hour), core.LevelAlert, core.LevelAlert, reason},
		{"no date", time.Time{}, core.LevelAlert, core.LevelAlert, reason},
	}
	for _, tt := range tests {
		level, got := capOld(core.Entry{Published: tt.published}, tt.level, reason, t0, 14*day)
		if level != tt.wantLevel || got != tt.wantReason {
			t.Errorf("%s: capOld = %s, %q; want %s, %q", tt.name, level, got, tt.wantLevel, tt.wantReason)
		}
	}
}

func TestMatches(t *testing.T) {
	tests := []struct {
		terms       []string
		title, text string
		want        bool
	}{
		{nil, "Anything at all", "", true},
		{[]string{"breach"}, "Data Breach!", "", true},
		{[]string{"breach"}, "Breaches elsewhere", "", false},
		{[]string{"breach"}, "", "a post-breach review", true},
		{[]string{"incident"}, "Incidental news", "", false},
		{[]string{"ssl"}, "", "openssl 3.4 released", false},
		{[]string{"security incident"}, "Security   Incident at Acme", "", true},
		{[]string{"security incident"}, "", "a security\nincident happened", true},
		{[]string{"security incident"}, "Security", "incident", false},
		{[]string{"pricing", "security"}, "Our security posture", "", true},
		{[]string{"cve"}, "", "Fixes CVE-2026-1.", true},
	}
	for _, tt := range tests {
		if got := Matches(tt.terms, tt.title, tt.text); got != tt.want {
			t.Errorf("Matches(%q, %q, %q) = %v, want %v", tt.terms, tt.title, tt.text, got, tt.want)
		}
	}
}
