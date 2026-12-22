package security

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

// kevProducts is how many products KEVName lists for a vendor-only name.
const kevProducts = 5

// KEVName says how a KEV name ("Vendor" or "Vendor/Product") matches the
// CISA KEV catalogue.
type KEVName struct {
	Name     string       // as given, trimmed
	Total    int          // catalogue entries it matches
	LastYear int          // of those, added in the 365 days before now
	Products []KEVProduct // vendor-only names: the products with most entries added in those 365 days, at most 5
}

// KEVProduct is one product of a vendor and how many entries it had.
type KEVProduct struct {
	Name  string // "Vendor/Product" as CISA writes it
	Count int
}

// CheckKEVName counts the catalogue entries (from Client.FetchKEV:
// Vendor, Product, Published = dateAdded) that name matches with
// KEVMatch, in total and added in the 365 days before now. For a
// vendor-only name it also lists the vendor's products with most entries in
// those 365 days, most first, ties by name. CISA's catch-all product
// "Multiple Products" is counted but never listed: watching it would miss
// every entry filed under a named product.
func CheckKEVName(entries []core.Entry, name string, now time.Time) KEVName {
	k := KEVName{Name: strings.TrimSpace(name)}
	vendorOnly := !strings.Contains(k.Name, "/")
	from := now.AddDate(0, 0, -365)
	products := map[string]*KEVProduct{} // by lower-case product
	for _, en := range entries {
		f := FieldsOf(en)
		if !KEVMatch(k.Name, f.Vendor, f.Product) {
			continue
		}
		k.Total++
		if en.Published.IsZero() || en.Published.Before(from) {
			continue
		}
		k.LastYear++
		key := strings.ToLower(strings.TrimSpace(f.Product))
		if !vendorOnly || key == "multiple products" {
			continue
		}
		if products[key] == nil {
			products[key] = &KEVProduct{Name: strings.TrimSpace(f.Vendor) + "/" + strings.TrimSpace(f.Product)}
		}
		products[key].Count++
	}
	for _, p := range products {
		k.Products = append(k.Products, *p)
	}
	slices.SortFunc(k.Products, func(a, b KEVProduct) int {
		return cmp.Or(b.Count-a.Count, strings.Compare(a.Name, b.Name))
	})
	k.Products = k.Products[:min(len(k.Products), kevProducts)]
	return k
}

// Note is what to tell someone who just added the name: that CISA never
// listed an entry under it (likely a typo), or for a vendor-only name with
// entries in the last year, how many and which products would narrow it.
// Otherwise it is "".
func (k KEVName) Note() string {
	switch {
	case k.Total == 0:
		return fmt.Sprintf("No CISA KEV entry was ever listed under %q. Check the spelling as CISA writes it.", k.Name)
	case len(k.Products) == 0:
		return ""
	}
	use := make([]string, len(k.Products))
	for i, p := range k.Products {
		use[i] = fmt.Sprintf("%s (%d)", p.Name, p.Count)
	}
	entries := "entries"
	if k.LastYear == 1 {
		entries = "entry"
	}
	return fmt.Sprintf("%s matched %d KEV %s in the last year. To narrow it, use %s.", k.Name, k.LastYear, entries, strings.Join(use, ", "))
}

// KEVNotes returns the notes (KEVName.Note) for the names that have one.
func KEVNotes(entries []core.Entry, names []string, now time.Time) []string {
	var notes []string
	for _, n := range names {
		if note := CheckKEVName(entries, n, now).Note(); note != "" {
			notes = append(notes, note)
		}
	}
	return notes
}
