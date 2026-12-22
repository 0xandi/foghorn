package app

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/internal/security"
	"github.com/0xandi/foghorn/registry"
)

// kevRow is one KEV catalogue entry for a fixture.
type kevRow struct {
	vendor, product string
	daysAgo         int
}

// kevCatalogue renders rows as CISA's KEV JSON, dateAdded counted back from
// today.
func kevCatalogue(t *testing.T, rows ...kevRow) string {
	t.Helper()
	type vuln struct {
		CVEID         string `json:"cveID"`
		VendorProject string `json:"vendorProject"`
		Product       string `json:"product"`
		DateAdded     string `json:"dateAdded"`
	}
	var cat struct {
		Vulnerabilities []vuln `json:"vulnerabilities"`
	}
	for i, r := range rows {
		cat.Vulnerabilities = append(cat.Vulnerabilities, vuln{
			CVEID: fmt.Sprintf("CVE-2026-%d", i+1), VendorProject: r.vendor, Product: r.product,
			DateAdded: time.Now().AddDate(0, 0, -r.daysAgo).Format(time.DateOnly),
		})
	}
	data, err := json.Marshal(cat)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// fixtures serves files by path and answers 404 for anything else. Each
// test points the client's KEVURL and OSVBase at it.
func fixtures(t *testing.T, client *security.Client, files map[string]string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := files[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	client.KEVURL = srv.URL + "/kev.json"
	client.OSVBase = srv.URL
}

var acmeKEV = []kevRow{{"Acme", "Widget", 10}, {"Acme", "Widget", 20}, {"Acme", "Gadget", 30}, {"Acme", "Old", 2000}}

const (
	acmeNote  = "Acme matched 3 KEV entries in the last year. To narrow it, use Acme/Widget (2), Acme/Gadget (1)."
	acmeeNote = `No CISA KEV entry was ever listed under "Acmee". Check the spelling as CISA writes it.`
)

func TestWatchAddKEVNotes(t *testing.T) {
	c := newCLI(t)
	c.must("init")
	fixtures(t, c.client, map[string]string{"/kev.json": kevCatalogue(t, acmeKEV...)})

	out := c.must("watch", "add", "vendor:Acme", "vendor:Acmee", "vendor:Acme/Widget", "npm:next")
	want := "Now watching Acme (vendor:Acme): KEV Acme.\n" +
		"Now watching Acmee (vendor:Acmee): KEV Acmee.\n" +
		"Now watching Acme Widget (vendor:Acme/Widget): KEV Acme/Widget.\n" +
		"Now watching next (npm) (npm:next): 1 package.\n" +
		acmeNote + "\n" + acmeeNote + "\n"
	if out != want {
		t.Errorf("watch add printed:\n%s\nwant:\n%s", out, want)
	}
	if w := c.config().Watch; !slices.Contains(w, "vendor:Acmee") {
		t.Errorf("watch list = %v: a name CISA never listed must still be added", w)
	}

	// A catalogue that cannot be read skips the notes with a warning.
	c.client.KEVURL += ".missing"
	var log bytes.Buffer
	defer slog.SetDefault(slog.Default())
	slog.SetDefault(slog.New(slog.NewTextHandler(&log, nil)))
	if out := c.must("watch", "add", "vendor:Initech"); out != "Now watching Initech (vendor:Initech): KEV Initech.\n" {
		t.Errorf("with a broken catalogue, watch add printed %q", out)
	}
	if !strings.Contains(log.String(), "level=WARN") || !strings.Contains(log.String(), "404") || strings.Contains(log.String(), ".missing") {
		t.Errorf("want a warning without the URL path; log:\n%s", log.String())
	}
}

func TestRegistryCheckKEVNames(t *testing.T) {
	c := newCLI(t)
	fixtures(t, c.client, map[string]string{"/kev.json": kevCatalogue(t, acmeKEV...)})
	c.write("watch: [acme]\ntechnologies:\n  - id: acme\n    name: Acme\n    kev: [Acme, Acmee, Acme/Widget]\n")
	out, err := c.run("registry", "check", "acme")
	for _, want := range []string{
		"  CISA KEV:     Acme: 4 entries, 3 in the last year\n                " + acmeNote + "\n",
		"  CISA KEV:     Acmee: FAILED: " + acmeeNote + "\n",
		"  CISA KEV:     Acme/Widget: 2 entries, 2 in the last year\n",
		"  No feeds to check.\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("registry check printed:\n%s\nmissing %q", out, want)
		}
	}
	if err == nil || !strings.Contains(err.Error(), "1 of 3 KEV names matched no CISA KEV entry") {
		t.Errorf("err = %v, want a failure for the name CISA never listed", err)
	}

	c.write("watch: [acme]\ntechnologies:\n  - id: acme\n    name: Acme\n    kev: [Acme/Widget]\n")
	if _, err := c.run("registry", "check", "acme"); err != nil {
		t.Errorf("all names match: err = %v", err)
	}

	c.client.KEVURL += ".missing"
	out, err = c.run("registry", "check", "acme")
	if err == nil || !strings.Contains(out, "  CISA KEV:     Acme/Widget: FAILED: ") || strings.Contains(out, ".missing") {
		t.Errorf("broken catalogue: err = %v, output %q", err, out)
	}
}

// sharedFixtures returns files under which checkShared passes: a KEV
// catalogue with one entry (rows) for each KEV name in the registry (names),
// and the newest row of OSV.dev's npm change list with its record.
func sharedFixtures(t *testing.T) (files map[string]string, rows []kevRow, names []string) {
	t.Helper()
	techs, err := registry.All()
	if err != nil {
		t.Fatal(err)
	}
	for _, tech := range techs {
		for _, name := range tech.KEV {
			vendor, product, _ := strings.Cut(name, "/")
			rows = append(rows, kevRow{vendor, cmp.Or(product, "Product"), 1})
			names = append(names, name)
		}
	}
	files = map[string]string{
		"/kev.json":            kevCatalogue(t, rows...),
		"/npm/modified_id.csv": "2026-11-05T10:12:30Z,MAL-2026-1\n2026-11-05T09:00:00Z,GHSA-aaaa-bbbb-cccc\n",
		"/npm/MAL-2026-1.json": `{"id":"MAL-2026-1","summary":"Malicious code in evil-pkg (npm)","modified":"2026-11-05T10:12:30Z"}`,
	}
	return files, rows, names
}

func TestRegistryCheckShared(t *testing.T) {
	techs, err := registry.All()
	if err != nil {
		t.Fatal(err)
	}
	files, rows, names := sharedFixtures(t)
	if len(rows) == 0 {
		t.Skip("no registry entry has a KEV name")
	}
	run := func(files map[string]string) (string, error) {
		var out bytes.Buffer
		a := newApp(&out, security.NewClient("test"))
		fixtures(t, a.client, files)
		err := a.checkShared(t.Context())
		return out.String(), err
	}

	out, err := run(files)
	if err != nil {
		t.Errorf("err = %v; output:\n%s", err, out)
	}
	total := len(rows) + 2
	for _, want := range []string{
		"ok    shared      CISA KEV catalogue: " + strconv.Itoa(len(rows)) + " entries\n",
		"ok    shared      OSV npm: newest record MAL-2026-1, changed 2026-11-05 10:12 UTC\n",
		"\n" + strconv.Itoa(total) + " of " + strconv.Itoa(total) + " KEV and OSV checks ok.\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	for _, tech := range techs {
		for _, name := range tech.KEV {
			if want := "ok    " + tech.ID; !strings.Contains(out, want) || !strings.Contains(out, "CISA KEV "+name+": 1 entry, 1 in the last year") {
				t.Errorf("output lacks a line for %s %s:\n%s", tech.ID, name, out)
			}
		}
	}

	// The first name is missing from the catalogue, the OSV record is gone.
	files["/kev.json"] = kevCatalogue(t, rows[1:]...)
	delete(files, "/npm/MAL-2026-1.json")
	out, err = run(files)
	if err == nil || !strings.Contains(err.Error(), "2 of "+strconv.Itoa(total)+" KEV and OSV checks failed") {
		t.Errorf("err = %v, want 2 failed checks; output:\n%s", err, out)
	}
	for _, want := range []string{"No CISA KEV entry was ever listed under", "FAIL  shared      OSV npm: "} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}

	// Without the catalogue, the names cannot be checked.
	delete(files, "/kev.json")
	out, err = run(files)
	if err == nil || !strings.Contains(out, "FAIL  shared      CISA KEV catalogue: ") || strings.Contains(out, "CISA KEV "+names[0]) {
		t.Errorf("err = %v; output:\n%s", err, out)
	}
}
