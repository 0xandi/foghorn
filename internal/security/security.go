// Package security is what makes Foghorn a security tool: the OSV.dev and CISA
// KEV sources, how entries are rated, and how they are matched to
// technologies. Everything else is generic polling, storing and sending.
package security

import (
	"strings"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/sources"
)

// App is Foghorn Security. Its files keep the name foghorn whatever the binary
// is called; app.Main sets Command to the binary's name, and the version.
var App = core.App{Name: "Foghorn", Command: "foghorn", Base: "foghorn", URL: "https://github.com/0xandi/foghorn", Source: "https://github.com/0xandi/foghorn",
	Subject: "technology", Subjects: "technologies", SubjectShort: "tech"}

// Default endpoints. Tests point Client at httptest servers instead.
const (
	DefaultOSVBase = "https://osv-vulnerabilities.storage.googleapis.com"
	DefaultKEVURL  = "https://www.cisa.gov/sites/default/files/feeds/known_exploited_vulnerabilities.json"
	// kevMirror is CISA's own copy on GitHub: www.cisa.gov refuses some
	// hosting networks.
	kevMirror = "https://raw.githubusercontent.com/cisagov/kev-data/main/known_exploited_vulnerabilities.json"
)

// Response body caps.
const (
	maxKEVBytes = 20 << 20
	maxOSVBytes = 2 << 20
)

// Client fetches feeds, OSV records and the KEV catalogue.
type Client struct {
	*sources.Client
	OSVBase string
	KEVURL  string
}

// NewClient returns a Client with defaults for the given version string.
func NewClient(version string) *Client {
	app := App
	app.Version = version
	c := sources.NewClient(app)
	c.ExecExtra = execExtra
	return &Client{Client: c, OSVBase: DefaultOSVBase, KEVURL: DefaultKEVURL}
}

const (
	// oldPost is how long ago an unseen post may have been published before
	// it is capped at digest.
	oldPost = 14 * 24 * time.Hour
	// groupWindow is how long after an alert item of a feed was seen the
	// feed's next alert-level posts are grouped into it.
	groupWindow = 48 * time.Hour
)

// Pollers returns what Foghorn polls for techs, nil when there are none. The
// order matters: KEV first, so a CVE listed today raises items stored before
// and marks the OSV records stored after it; feeds before OSV, so a vendor's
// own post is the item that an advisory with the same id merges into.
func Pollers(c *Client, techs []Technology) []engine.Poller {
	if len(techs) == 0 {
		return nil
	}
	feeds := &engine.Feeds{Level: Level, MaxAge: oldPost, GroupWithin: groupWindow}
	for _, t := range techs {
		feeds.Subjects = append(feeds.Subjects, t.Subject())
	}
	return []engine.Poller{&kevPoller{c, techs}, feeds, &osvPoller{c, techs}}
}

// SourceName names the sources that are not feeds: "CISA KEV", "OSV npm",
// "OSV npm:next". It returns "" for a feed.
func SourceName(key string) string {
	if key == kevKey {
		return "CISA KEV"
	}
	if rest, ok := strings.CutPrefix(key, "osv:"); ok {
		return "OSV " + rest
	}
	return ""
}

func sourceInfo(key, note string) core.SourceInfo {
	return core.SourceInfo{Key: key, Name: SourceName(key), Note: note,
		Arrival: core.ArrivalAPI, Access: core.AccessOpen, Scope: core.ScopePlatform}
}

// PolledSources lists the state keys of the sources a poll of techs fetches:
// feeds, OSV ecosystems and KEV.
func PolledSources(techs []Technology) []string {
	return engine.PolledSources(Pollers(nil, techs))
}

// Merge is engine.Engine.Merge: KEV and malicious stay once set, and a
// non-empty severity or versions text replaces the item's, because it is
// newer. Only KEV alerts an item again, and its poller does that itself.
func Merge(it *core.Item, en core.Entry) (again string) {
	f, n := FieldsOf(it.Entry), FieldsOf(en)
	f.KEV = f.KEV || n.KEV
	f.Malicious = f.Malicious || n.Malicious
	if n.Severity != "" {
		f.Severity = n.Severity
	}
	if n.Versions != "" {
		f.Versions = n.Versions
	}
	it.SetExtra(f)
	return ""
}
