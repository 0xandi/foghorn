package security

import (
	"strings"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
)

// Flavour says what Foghorn's items are made of. The facts are the Fields;
// they are never recomputed from the records, since the KEV poller sets one on
// items of other sources. An item's keys are vulnerability ids, so entries
// that share one are the same matter.
var Flavour = &core.Flavour{
	Results: "Incoming",
	Keyed:   true,
	Facts: []core.Fact{
		{Key: "severity", Type: core.FactText, Label: "Severity", Policy: core.PolicyKeep},
		{Key: "kev", Type: core.FactBool, Label: "Actively exploited", Policy: core.PolicyKeep},
		{Key: "malicious", Type: core.FactBool, Label: "Malicious package", Policy: core.PolicyKeep},
		{Key: "vendor", Type: core.FactText, Label: "Vendor", Policy: core.PolicyKeep},
		{Key: "product", Type: core.FactText, Label: "Product", Policy: core.PolicyKeep},
		{Key: "versions", Type: core.FactText, Label: "Versions", Policy: core.PolicyKeep},
	},
	SourceOf: sourceOf,
}

// sourceOf returns the polled source of a record's key: OSV records are stored
// under their package ("osv:pypi:django") and polled by ecosystem
// ("osv:PyPI").
func sourceOf(key string) string {
	if rest, ok := strings.CutPrefix(key, "osv:"); ok {
		if pkg, err := ParsePackage(rest); err == nil {
			return "osv:" + pkg.Ecosystem
		}
	}
	return key
}

// Plan returns what Foghorn polls for techs, with one search for each that
// finds all of its items at the level the pollers give them.
func Plan(c *Client, techs []Technology) engine.Plan {
	plan := engine.Plan{Pollers: Pollers(c, techs)}
	for _, t := range techs {
		plan.Searches = append(plan.Searches, core.Search{Name: t.Name, Managed: "watch:" + t.ID, Subjects: []string{t.ID},
			AsRated: true, NoAmount: true, Notify: core.NotifyNow})
	}
	return plan
}
