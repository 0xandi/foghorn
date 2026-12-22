package security

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/sources"
)

// OSVChange is one row of an ecosystem's modified_id.csv.
type OSVChange struct {
	ID       string
	Modified time.Time
}

// OSVChanges streams <OSVBase>/<ecosystem>/modified_id.csv (newest first)
// and returns rows with Modified after since, newest first. It stops reading
// at the first row at or before since and closes the connection, so a poll
// downloads only the top of the file.
func (c *Client) OSVChanges(ctx context.Context, ecosystem string, since time.Time) ([]OSVChange, error) {
	var changes []OSVChange
	err := c.readModified(ctx, ecosystem, func(ch OSVChange) bool {
		if !ch.Modified.After(since) {
			return false
		}
		changes = append(changes, ch)
		return true
	})
	if err != nil {
		return nil, err
	}
	return changes, nil
}

// OSVLatest returns the first (newest) row of the ecosystem's
// modified_id.csv. Its Modified time sets the cursor on the first poll.
func (c *Client) OSVLatest(ctx context.Context, ecosystem string) (OSVChange, error) {
	var latest OSVChange
	err := c.readModified(ctx, ecosystem, func(ch OSVChange) bool {
		latest = ch
		return false
	})
	if err == nil && latest.ID == "" {
		err = fmt.Errorf("%s/modified_id.csv has no rows", ecosystem)
	}
	return latest, err
}

// readModified streams <OSVBase>/<ecosystem>/modified_id.csv, whose rows are
// "<RFC 3339 modified>,<id>", and calls fn for each row until fn returns
// false. Returning closes the body, so the rest is never downloaded.
func (c *Client) readModified(ctx context.Context, ecosystem string, fn func(OSVChange) bool) error {
	resp, err := c.Open(ctx, c.OSVBase+"/"+url.PathEscape(ecosystem)+"/modified_id.csv", "", "")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	sc := bufio.NewScanner(resp.Body)
	for line := 1; sc.Scan(); line++ {
		row := strings.TrimSpace(sc.Text())
		if row == "" {
			continue
		}
		modified, id, _ := strings.Cut(row, ",")
		t, err := time.Parse(time.RFC3339, modified)
		if err != nil || id == "" {
			return fmt.Errorf("%s/modified_id.csv line %d: want <RFC 3339 time>,<id>", ecosystem, line)
		}
		if !fn(OSVChange{ID: id, Modified: t}) {
			return nil
		}
	}
	if err := sc.Err(); err != nil {
		return fmt.Errorf("read %s/modified_id.csv: %w", ecosystem, sources.WithoutURL(err))
	}
	return nil
}

// OSVVuln is one OSV record, converted.
type OSVVuln struct {
	Entry     core.Entry // GUID = id; Title = summary (else id); Text = details (capped); URL = "https://osv.dev/vulnerability/<id>"; Published; Keys = id + aliases; Severity = database_specific.severity (upper-case) if present; Malicious = id starts with "MAL-"
	Packages  []Package  // affected packages, names normalised with NormalizePackageName
	Withdrawn bool
	// Versions says for each affected package which versions are hit, e.g.
	// "fixed in 15.2.3 and 14.2.30". Packages without a text are missing.
	Versions map[Package]string
}

// osvRecord is the part of an OSV record that Foghorn reads.
type osvRecord struct {
	ID        string    `json:"id"`
	Summary   string    `json:"summary"`
	Details   string    `json:"details"`
	Aliases   []string  `json:"aliases"`
	Published time.Time `json:"published"`
	Withdrawn string    `json:"withdrawn"`
	Affected  []struct {
		Package struct {
			Ecosystem string `json:"ecosystem"`
			Name      string `json:"name"`
		} `json:"package"`
		Ranges []struct {
			Type   string `json:"type"` // SEMVER, ECOSYSTEM or GIT
			Events []struct {
				Introduced   string `json:"introduced"`
				Fixed        string `json:"fixed"`
				LastAffected string `json:"last_affected"`
				Limit        string `json:"limit"`
			} `json:"events"`
		} `json:"ranges"`
		Versions []string `json:"versions"`
	} `json:"affected"`
	DatabaseSpecific struct {
		Severity any `json:"severity"` // a string such as "CRITICAL" in GHSA records
	} `json:"database_specific"`
}

// OSVVuln fetches <OSVBase>/<ecosystem>/<id>.json and converts it.
// Details are kept as written (Markdown), only capped. An affected
// ecosystem's suffix is stripped ("Debian:12" becomes "Debian") and
// duplicate packages are dropped. The ranges and versions of all affected
// entries of a package are summed up in Versions.
func (c *Client) OSVVuln(ctx context.Context, ecosystem, id string) (OSVVuln, error) {
	u := c.OSVBase + "/" + url.PathEscape(ecosystem) + "/" + url.PathEscape(id) + ".json"
	body, _, err := c.Get(ctx, u, "", "", maxOSVBytes)
	if err != nil {
		return OSVVuln{}, err
	}
	var r osvRecord
	if err := json.Unmarshal(body, &r); err != nil {
		return OSVVuln{}, fmt.Errorf("parse OSV record %s: %w", id, err)
	}
	if r.ID == "" {
		return OSVVuln{}, fmt.Errorf("OSV record %s has no id", id)
	}

	v := OSVVuln{
		Entry: core.Entry{
			GUID:      r.ID,
			Title:     sources.Cut(cmp.Or(strings.TrimSpace(r.Summary), r.ID), core.MaxTextBytes),
			URL:       "https://osv.dev/vulnerability/" + url.PathEscape(r.ID),
			Text:      sources.Cut(strings.TrimSpace(r.Details), core.MaxTextBytes),
			Published: r.Published,
			Keys:      append([]string{r.ID}, r.Aliases...),
		},
		Withdrawn: r.Withdrawn != "",
	}
	f := Fields{Malicious: strings.HasPrefix(r.ID, "MAL-")}
	if s, ok := r.DatabaseSpecific.Severity.(string); ok {
		f.Severity = strings.ToUpper(strings.TrimSpace(s))
	}
	v.Entry.SetExtra(f)
	seen := map[Package]*affectedVersions{}
	for _, a := range r.Affected {
		eco, _, _ := strings.Cut(strings.TrimSpace(a.Package.Ecosystem), ":")
		p := Package{Ecosystem: eco, Name: NormalizePackageName(eco, a.Package.Name)}
		if p.Ecosystem == "" || p.Name == "" {
			continue
		}
		av := seen[p]
		if av == nil {
			av = &affectedVersions{}
			seen[p] = av
			v.Packages = append(v.Packages, p)
		}
		av.listed = append(av.listed, a.Versions...)
		for _, rg := range a.Ranges {
			if strings.EqualFold(rg.Type, "GIT") {
				continue // commit hashes mean nothing to a package user
			}
			av.ranged = true
			ends := 0
			for _, ev := range rg.Events {
				switch {
				case ev.Introduced != "":
					ends--
				case ev.Fixed != "":
					av.fixed = append(av.fixed, ev.Fixed)
					ends++
				case ev.LastAffected != "":
					av.last = append(av.last, ev.LastAffected)
					ends++
				case ev.Limit != "":
					ends++
				}
			}
			av.open = av.open || ends < 0
		}
	}
	for _, p := range v.Packages {
		if text := seen[p].text(); text != "" {
			if v.Versions == nil {
				v.Versions = map[Package]string{}
			}
			v.Versions[p] = text
		}
	}
	return v, nil
}

// maxVersionsBytes caps the versions text of an item.
const maxVersionsBytes = 200

// maxListedVersions is how many versions a versions text names before it
// says "and N more".
const maxListedVersions = 5

// affectedVersions collects what an OSV record says about one package's
// versions, across all its affected entries.
type affectedVersions struct {
	fixed  []string // "fixed" events
	last   []string // "last_affected" events
	open   bool     // a range was introduced and never ends: no fix
	ranged bool     // the record has non-GIT ranges for the package
	listed []string // the affected entry's versions list
}

// text describes the versions in a few words: "fixed in 15.2.3 and
// 14.2.30", "affected up to 2.88.2, no fix yet", "no fixed version yet", or
// "fixed in 1.2.0, no fix yet for some versions". A package with no ranges
// gets its listed versions instead ("affects 0.0.12 and 0.0.16"), as
// malicious-package reports have. "" when the record says nothing.
func (av *affectedVersions) text() string {
	if !av.ranged {
		if len(av.listed) == 0 {
			return ""
		}
		return "affects " + versionList(av.listed)
	}
	var parts []string
	if len(av.fixed) > 0 {
		parts = append(parts, "fixed in "+versionList(av.fixed))
	}
	switch {
	case len(av.last) > 0:
		parts = append(parts, "affected up to "+versionList(av.last)+", no fix yet")
	case av.open && len(av.fixed) > 0:
		parts = append(parts, "no fix yet for some versions")
	case av.open:
		parts = append(parts, "no fixed version yet")
	}
	return strings.Join(parts, ", ")
}

// versionList names one or more versions newest first, without
// duplicates, at most maxListedVersions of them: "1.2", "1.2 and 1.1",
// "1.7, 1.6, 1.5, 1.4, 1.3 and 2 more".
func versionList(versions []string) string {
	vs := slices.Clone(versions)
	slices.SortFunc(vs, func(a, b string) int { return compareVersions(b, a) })
	vs = slices.Compact(vs)
	switch n := len(vs); {
	case n > maxListedVersions:
		return strings.Join(vs[:maxListedVersions], ", ") + fmt.Sprintf(" and %d more", n-maxListedVersions)
	case n > 1:
		return strings.Join(vs[:n-1], ", ") + " and " + vs[n-1]
	}
	return strings.Join(vs, "")
}

// compareVersions orders version strings naturally: runs of digits compare
// as numbers, so 1.10.0 comes after 1.9.2. It only orders what is shown;
// matching never depends on versions.
func compareVersions(a, b string) int {
	for a != "" && b != "" {
		ca, cb := versionChunk(a), versionChunk(b)
		a, b = a[len(ca):], b[len(cb):]
		if isDigit(ca[0]) && isDigit(cb[0]) {
			ca, cb = strings.TrimLeft(ca, "0"), strings.TrimLeft(cb, "0")
			if c := cmp.Compare(len(ca), len(cb)); c != 0 {
				return c
			}
		}
		if c := strings.Compare(ca, cb); c != 0 {
			return c
		}
	}
	return cmp.Compare(len(a), len(b))
}

// versionChunk returns the leading run of digits, or of other bytes, of s.
func versionChunk(s string) string {
	i := 1
	for i < len(s) && isDigit(s[i]) == isDigit(s[0]) {
		i++
	}
	return s[:i]
}

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

// VersionsFor returns the versions text of an item that watches pkgs, all
// affected by v: the package's text alone for one package, else "name:
// text" for each, joined by "; " ("next: fixed in 15.2.3; react: no fixed
// version yet"). Packages without a text are left out. The result is at
// most 200 bytes; a longer one is cut after a whole word and ends in "...",
// so it never shows part of a version.
func (v OSVVuln) VersionsFor(pkgs []Package) string {
	var parts []string
	for _, p := range pkgs {
		text := v.Versions[p]
		if text == "" {
			continue
		}
		if len(pkgs) > 1 {
			text = p.Name + ": " + text
		}
		parts = append(parts, text)
	}
	s := strings.Join(parts, "; ")
	if len(s) > maxVersionsBytes {
		s = sources.Cut(s, maxVersionsBytes-2)
		s = strings.TrimRight(s[:max(strings.LastIndexByte(s, ' '), 0)], ",;:") + "..."
	}
	return s
}
