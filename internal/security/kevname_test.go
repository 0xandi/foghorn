package security

import (
	"reflect"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

func TestCheckKEVName(t *testing.T) {
	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	kev := func(vendor, product string, daysAgo int) core.Entry {
		return core.Entry{Extra: extra(Fields{Vendor: vendor, Product: product}), Published: now.AddDate(0, 0, -daysAgo).Truncate(24 * time.Hour)}
	}
	entries := []core.Entry{
		kev("Microsoft", "Windows", 3),
		kev("Microsoft", "Windows", 40),
		kev("Microsoft", "windows", 100), // same product, other case
		kev("Microsoft", "Office", 10),
		kev("Microsoft", "Office", 20),
		kev("Microsoft", "Exchange Server", 30),
		kev("Microsoft", "Internet Explorer", 50),
		kev("Microsoft", "SharePoint", 60),
		kev("Microsoft", "Edge", 70),
		kev("Microsoft", "Win32k", 900),
		kev("Microsoft", "Windows", 366),                                    // just over a year ago
		{Extra: extra(Fields{Vendor: "Microsoft", Product: "Silverlight"})}, // dateAdded unreadable
		kev("Fortinet", "FortiOS", 400),
		kev("Docker", "Desktop", 1),
		kev("Apple", "Multiple Products", 5),
		kev("Apple", "multiple products", 6),
		kev("Apple", "iOS", 7),
		kev("Atlassian", "Multiple Products", 8),
	}
	tests := []struct {
		name string
		want KEVName
		note string
	}{
		{"Microsoft", KEVName{Name: "Microsoft", Total: 12, LastYear: 9, Products: []KEVProduct{
			{"Microsoft/Windows", 3}, {"Microsoft/Office", 2}, {"Microsoft/Edge", 1},
			{"Microsoft/Exchange Server", 1}, {"Microsoft/Internet Explorer", 1},
		}}, "Microsoft matched 9 KEV entries in the last year. To narrow it, use Microsoft/Windows (3), " +
			"Microsoft/Office (2), Microsoft/Edge (1), Microsoft/Exchange Server (1), Microsoft/Internet Explorer (1)."},
		{" microsoft/WINDOWS ", KEVName{Name: "microsoft/WINDOWS", Total: 4, LastYear: 3}, ""},
		{"docker", KEVName{Name: "docker", Total: 1, LastYear: 1, Products: []KEVProduct{{"Docker/Desktop", 1}}},
			"docker matched 1 KEV entry in the last year. To narrow it, use Docker/Desktop (1)."},
		{"Fortinet", KEVName{Name: "Fortinet", Total: 1}, ""}, // nothing in the last year: no noise to warn about
		// "Multiple Products" would miss the entries under a named product.
		{"Apple", KEVName{Name: "Apple", Total: 3, LastYear: 3, Products: []KEVProduct{{"Apple/iOS", 1}}},
			"Apple matched 3 KEV entries in the last year. To narrow it, use Apple/iOS (1)."},
		{"Atlassian", KEVName{Name: "Atlassian", Total: 1, LastYear: 1}, ""},
		{"Fortinte", KEVName{Name: "Fortinte"}, `No CISA KEV entry was ever listed under "Fortinte". Check the spelling as CISA writes it.`},
		{"Fortinet/FortiGate", KEVName{Name: "Fortinet/FortiGate"}, `No CISA KEV entry was ever listed under "Fortinet/FortiGate". Check the spelling as CISA writes it.`},
	}
	for _, tt := range tests {
		got := CheckKEVName(entries, tt.name, now)
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("CheckKEVName(%q) =\n %+v\nwant %+v", tt.name, got, tt.want)
		}
		if note := got.Note(); note != tt.note {
			t.Errorf("Note for %q =\n %q\nwant %q", tt.name, note, tt.note)
		}
	}
}
