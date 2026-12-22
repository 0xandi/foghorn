package security

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/notify"
)

// Fields are the extra fields of Foghorn's entries (core.Entry.Extra).
type Fields struct {
	Severity  string `json:"severity,omitempty"`  // e.g. "CRITICAL" (GHSA), "" if unknown
	KEV       bool   `json:"kev,omitempty"`       // listed in CISA KEV (actively exploited)
	Malicious bool   `json:"malicious,omitempty"` // OSV malicious-package report (MAL-*)
	Vendor    string `json:"vendor,omitempty"`    // KEV entries only
	Product   string `json:"product,omitempty"`   // KEV entries only
	Versions  string `json:"versions,omitempty"`  // OSV entries only: affected and fixed versions of the watched packages, e.g. "fixed in 15.2.3 and 14.2.30"
}

// FieldsOf returns the extra fields of en.
func FieldsOf(en core.Entry) Fields { return core.ExtraOf[Fields](en) }

// execExtra takes only the severity from an item that a command printed, so a
// command cannot mark an item as listed in CISA KEV or as a malicious package.
func execExtra(item json.RawMessage) (any, error) {
	var v struct {
		Severity string `json:"severity"`
	}
	err := json.Unmarshal(item, &v)
	return Fields{Severity: v.Severity}, err
}

// Format is how Foghorn words its cards, digest and webhook payloads.
var Format = notify.Format{
	App:     App,
	Dropped: "not security-related",
	Results: Flavour.Results,
	Lines:   func(it core.Item) []string { return []string{vulnLine(it), versionsLine(it)} },
	Suffix:  func(it core.Item) string { return FieldsOf(it.Entry).Versions },
	JSON:    func(it core.Item) any { return ToJSON(it) },
}

// vulnLine lists vulnerability IDs, severity, KEV and malicious-package
// status, e.g. "CVE-2026-1234, GHSA-xxxx-xxxx-xxxx · CRITICAL · actively
// exploited (CISA KEV)", or returns "" when there is none.
func vulnLine(it core.Item) string {
	f := FieldsOf(it.Entry)
	var parts []string
	if len(it.Keys) > 0 {
		parts = append(parts, strings.Join(it.Keys, ", "))
	}
	if f.Severity != "" {
		parts = append(parts, f.Severity)
	}
	if f.KEV {
		parts = append(parts, "actively exploited (CISA KEV)")
	}
	if f.Malicious {
		parts = append(parts, "malicious package")
	}
	return strings.Join(parts, " · ")
}

// versionsLine says which versions an OSV item hits, or returns "" when that
// is not known.
func versionsLine(it core.Item) string {
	if v := FieldsOf(it.Entry).Versions; v != "" {
		return "Versions: " + v
	}
	return ""
}

// AlertJSON is one alert in webhook payloads.
type AlertJSON struct {
	ID             int64             `json:"id"`
	Level          string            `json:"level"`
	Technology     string            `json:"technology"`
	TechnologyName string            `json:"technology_name"`
	Title          string            `json:"title"`
	Summary        string            `json:"summary"`
	URL            string            `json:"url"`
	Keys           []string          `json:"keys,omitempty"`
	Severity       string            `json:"severity,omitempty"`
	Versions       string            `json:"versions,omitempty"` // OSV only: e.g. "fixed in 15.2.3 and 14.2.30"
	KEV            bool              `json:"kev"`
	Malicious      bool              `json:"malicious"`
	Published      time.Time         `json:"published,omitzero"`
	Source         string            `json:"source"`
	Posts          []notify.PostJSON `json:"posts,omitempty"` // later posts of the feed that the alert card lists
}

// ToJSON is notify.ToJSON with Foghorn's fields.
func ToJSON(it core.Item) AlertJSON {
	j, f := notify.ToJSON(it), FieldsOf(it.Entry)
	return AlertJSON{
		ID: j.ID, Level: j.Level, Technology: j.Subject, TechnologyName: j.SubjectName,
		Title: j.Title, Summary: j.Summary, URL: j.URL, Keys: j.Keys,
		Severity: f.Severity, Versions: notify.Sanitize(f.Versions), KEV: f.KEV, Malicious: f.Malicious,
		Published: j.Published, Source: j.Source, Posts: j.Posts,
	}
}

// ItemJSON is a stored item as the MCP server returns it.
type ItemJSON struct {
	ID          int64     `json:"id"`
	SourceKey   string    `json:"source"`
	SubjectID   string    `json:"technology"`
	SubjectName string    `json:"technology_name"`
	GUID        string    `json:"guid"`
	Title       string    `json:"title"`
	URL         string    `json:"url,omitempty"`
	Text        string    `json:"text,omitempty"`
	Published   time.Time `json:"published,omitzero"`
	Keys        []string  `json:"keys,omitempty"`
	Fields
	Level   core.Level    `json:"level"`
	SeenAt  time.Time     `json:"seen_at"`
	AlertAt time.Time     `json:"alert_at,omitzero"`
	SentAt  time.Time     `json:"sent_at,omitzero"`
	Verdict string        `json:"verdict,omitempty"`
	Reason  string        `json:"reason,omitempty"`
	Also    []core.Report `json:"also,omitempty"`
}

// ToItemJSON converts it with every stored field.
func ToItemJSON(it core.Item) ItemJSON {
	return ItemJSON{
		ID: it.ID, SourceKey: it.SourceKey, SubjectID: it.SubjectID, SubjectName: it.SubjectName,
		GUID: it.GUID, Title: it.Title, URL: it.URL, Text: it.Text, Published: it.Published, Keys: it.Keys,
		Fields: FieldsOf(it.Entry),
		Level:  it.Level, SeenAt: it.SeenAt, AlertAt: it.AlertAt, SentAt: it.SentAt,
		Verdict: it.Verdict, Reason: it.Reason, Also: it.Also,
	}
}
