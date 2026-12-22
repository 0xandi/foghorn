package security

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
)

// alertWords in an item title raise a matched feed item to alert.
var alertWords = []string{
	"security incident", "security disclosure", "data breach", "breach", "breached",
	"compromised", "unauthorized access", "unauthorised access",
}

// cveID finds a CVE id such as CVE-2026-12345 on word boundaries.
var cveID = regexp.MustCompile(`(?i)\bCVE-\d{4}-\d{4,}\b`)

// firstCVE returns the first CVE id in title, else in text, upper case, or
// "".
func firstCVE(title, text string) string {
	id := cveID.FindString(title)
	if id == "" {
		id = cveID.FindString(text)
	}
	return strings.ToUpper(id)
}

// FeedLevel decides the level of an rss/exec entry and says why: drop if
// match is set and engine.Matches(match, title, text) is false and title and text
// name no CVE id (CVE-YYYY-NNNN); otherwise SourceLevel if set; otherwise
// alert if the title contains one of alertWords; otherwise digest.
func FeedLevel(en core.Entry, match []string) (core.Level, string) {
	term, ok := engine.MatchTerm(match, en.Title, en.Text)
	cve := ""
	if !ok {
		cve = firstCVE(en.Title, en.Text)
		ok = cve != ""
	}
	switch {
	case !ok:
		return core.LevelDrop, "none of the feed's match words"
	case en.SourceLevel != "":
		return en.SourceLevel, "the source rated it " + string(en.SourceLevel)
	}
	if word, ok := engine.MatchTerm(alertWords, en.Title, ""); ok {
		return core.LevelAlert, fmt.Sprintf("title says %q", word)
	}
	if cve != "" {
		return core.LevelDigest, "names " + cve
	}
	if term == "" {
		return core.LevelDigest, "security feed: every post counts"
	}
	return core.LevelDigest, fmt.Sprintf("mentions %q", term)
}

// VulnLevel decides the level of an OSV or KEV entry and says why: alert if
// KEV, Malicious or Severity is CRITICAL; otherwise digest.
func VulnLevel(en core.Entry) (core.Level, string) {
	f := FieldsOf(en)
	switch {
	case f.KEV:
		return core.LevelAlert, "actively exploited (CISA KEV)"
	case f.Malicious:
		return core.LevelAlert, "malicious package"
	case strings.EqualFold(f.Severity, "CRITICAL"):
		return core.LevelAlert, "severity CRITICAL"
	case f.Severity != "":
		return core.LevelDigest, "severity " + f.Severity
	}
	return core.LevelDigest, "advisory without a severity"
}

// Level is FeedLevel as an engine.LevelFunc.
func Level(en core.Entry, src core.Source, _ time.Time) (core.Level, string) {
	return FeedLevel(en, src.Match)
}
