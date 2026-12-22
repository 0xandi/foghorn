package security

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

const modifiedCSV = `2026-11-04T20:30:05.229624128Z,MAL-2026-11986
2026-11-04T20:30:05.147034774Z,MAL-2026-18646
2026-11-04T18:30:04Z,GHSA-aaaa-bbbb-cccc
2026-11-04T18:30:04Z,GHSA-dddd-eeee-ffff
2026-11-03T09:00:00Z,MAL-2026-1
`

// testClient returns a client whose OSV and KEV endpoints point at srv.
func testClient(srv *httptest.Server) *Client {
	c := NewClient("test")
	c.OSVBase = srv.URL
	c.KEVURL = srv.URL + "/kev.json"
	return c
}

// serveFile answers every request with a testdata file.
func serveFile(t *testing.T, name string) *httptest.Server {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write(data) }))
	t.Cleanup(srv.Close)
	return srv
}

// serveCSV serves body as <ecosystem>/modified_id.csv and records the path.
func serveCSV(t *testing.T, body string, path *string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*path = r.URL.Path
		w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestOSVChanges(t *testing.T) {
	at := func(s string) time.Time {
		tm, err := time.Parse(time.RFC3339, s)
		if err != nil {
			t.Fatal(err)
		}
		return tm
	}
	tests := []struct {
		name  string
		since time.Time
		want  []string
	}{
		{"newer rows only", at("2026-11-04T18:30:04Z"), []string{"MAL-2026-11986", "MAL-2026-18646"}},
		{"between rows", at("2026-11-04T12:00:00Z"), []string{"MAL-2026-11986", "MAL-2026-18646", "GHSA-aaaa-bbbb-cccc", "GHSA-dddd-eeee-ffff"}},
		{"nothing new", at("2026-11-04T20:30:05.229624128Z"), nil},
		{"whole file", time.Time{}, []string{"MAL-2026-11986", "MAL-2026-18646", "GHSA-aaaa-bbbb-cccc", "GHSA-dddd-eeee-ffff", "MAL-2026-1"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var path string
			srv := serveCSV(t, modifiedCSV, &path)
			changes, err := testClient(srv).OSVChanges(context.Background(), "crates.io", tt.since)
			if err != nil {
				t.Fatal(err)
			}
			var ids []string
			for _, ch := range changes {
				ids = append(ids, ch.ID)
				if !ch.Modified.After(tt.since) {
					t.Errorf("%s modified %v, not after %v", ch.ID, ch.Modified, tt.since)
				}
			}
			if !reflect.DeepEqual(ids, tt.want) {
				t.Errorf("ids = %v, want %v", ids, tt.want)
			}
			if path != "/crates.io/modified_id.csv" {
				t.Errorf("path = %q", path)
			}
		})
	}
	if got := at("2026-11-04T20:30:05.229624128Z").Nanosecond(); got != 229624128 {
		t.Errorf("fractional seconds lost: %d", got)
	}
}

func TestOSVChangesStopsEarly(t *testing.T) {
	const total = 500_000 // about 20 MB of rows
	top := time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)
	var written atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for i := range total {
			row := fmt.Sprintf("%s,MAL-%d\n", top.Add(-time.Duration(i)*time.Second).Format(time.RFC3339), i)
			if _, err := w.Write([]byte(row)); err != nil {
				return // the client hung up
			}
			written.Add(1)
		}
	}))
	changes, err := testClient(srv).OSVChanges(context.Background(), "npm", top.Add(-10*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 10 || changes[0].ID != "MAL-0" || changes[9].ID != "MAL-9" {
		t.Errorf("changes = %v, want MAL-0..MAL-9", changes)
	}
	srv.Close() // waits for the handler to return
	t.Logf("server wrote %d of %d rows", written.Load(), total)
	if n := written.Load(); n >= total {
		t.Errorf("server wrote all %d rows; the client should have stopped reading", n)
	}
}

func TestOSVChangesBadRow(t *testing.T) {
	var path string
	srv := serveCSV(t, "2026-11-04T20:30:05Z,MAL-1\nnot a row\n", &path)
	_, err := testClient(srv).OSVChanges(context.Background(), "npm", time.Time{})
	if err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Errorf("err = %v, want a line 2 error", err)
	}
}

func TestOSVLatest(t *testing.T) {
	var path string
	srv := serveCSV(t, modifiedCSV, &path)
	got, err := testClient(srv).OSVLatest(context.Background(), "PyPI")
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 11, 4, 20, 30, 5, 229624128, time.UTC); !got.Modified.Equal(want) || got.ID == "" {
		t.Errorf("latest = %v, want %v", got, want)
	}
	if path != "/PyPI/modified_id.csv" {
		t.Errorf("path = %q", path)
	}

	empty := serveCSV(t, "", &path)
	if _, err := testClient(empty).OSVLatest(context.Background(), "PyPI"); err == nil {
		t.Error("empty file: want an error")
	}
}

func TestOSVVuln(t *testing.T) {
	tests := []struct {
		file, id string
		want     OSVVuln
	}{
		{"osv-ghsa.json", "GHSA-9vg3-4rfj-wgcm", OSVVuln{
			Entry: core.Entry{
				GUID:      "GHSA-9vg3-4rfj-wgcm",
				Title:     "vm2 has Sandbox Breakout Through Null Proto Exception",
				URL:       "https://osv.dev/vulnerability/GHSA-9vg3-4rfj-wgcm",
				Text:      "### Summary\n\nVM2 suffers from a sandbox breakout vulnerability. `<script>` stays as written.",
				Published: time.Date(2026, 5, 8, 16, 20, 58, 0, time.UTC),
				Keys:      []string{"GHSA-9vg3-4rfj-wgcm", "CVE-2026-44009"},
				Extra:     extra(Fields{Severity: "CRITICAL"}),
			},
			Packages: []Package{{Ecosystem: "npm", Name: "vm2"}},
			Versions: map[Package]string{{Ecosystem: "npm", Name: "vm2"}: "fixed in 3.11.2"},
		}},
		{"osv-mal.json", "MAL-2026-11986", OSVVuln{
			Entry: core.Entry{
				GUID:      "MAL-2026-11986",
				Title:     "Malicious code in server-hemera-mongo (npm)",
				URL:       "https://osv.dev/vulnerability/MAL-2026-11986",
				Text:      "npm/server-hemera-mongo is affected by a self-propagating npm supply-chain worm.",
				Published: time.Date(2026, 8, 4, 16, 8, 55, 0, time.UTC),
				Keys:      []string{"MAL-2026-11986", "GHSA-rrhh-mxmx-x7xf"},
				Extra:     extra(Fields{Malicious: true}),
			},
			Packages: []Package{{Ecosystem: "npm", Name: "server-hemera-mongo"}},
			Versions: map[Package]string{{Ecosystem: "npm", Name: "server-hemera-mongo"}: "affects 0.0.16 and 0.0.12"},
		}},
		{"osv-mixed.json", "PYSEC-2026-1", OSVVuln{
			Entry: core.Entry{
				GUID:      "PYSEC-2026-1",
				Title:     "PYSEC-2026-1", // no summary
				URL:       "https://osv.dev/vulnerability/PYSEC-2026-1",
				Text:      "Example record without a summary.",
				Published: time.Date(2026, 10, 30, 9, 0, 0, 0, time.UTC),
				Keys:      []string{"PYSEC-2026-1"},
				// numeric database_specific.severity is ignored
			},
			Packages: []Package{
				{Ecosystem: "PyPI", Name: "django-rest-framework"},
				{Ecosystem: "Debian", Name: "python-django"},
				{Ecosystem: "Maven", Name: "org.Example:Lib"},
			},
			Withdrawn: true,
		}},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			data, err := os.ReadFile("testdata/" + tt.file)
			if err != nil {
				t.Fatal(err)
			}
			var path string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				path = r.URL.Path
				w.Write(data)
			}))
			defer srv.Close()
			got, err := testClient(srv).OSVVuln(context.Background(), "npm", tt.id)
			if err != nil {
				t.Fatal(err)
			}
			if want := "/npm/" + tt.id + ".json"; path != want {
				t.Errorf("path = %q, want %q", path, want)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestOSVVulnErrors(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		wantErr string
	}{
		{"not found", http.StatusNotFound, "", "404"},
		{"not json", http.StatusOK, "<html>", "parse OSV record"},
		{"no id", http.StatusOK, `{"summary":"x"}`, "has no id"},
		{"too large", http.StatusOK, `{"details":"` + strings.Repeat("a", maxOSVBytes) + `"}`, "larger than 2 MB"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				w.Write([]byte(tt.body))
			}))
			defer srv.Close()
			_, err := testClient(srv).OSVVuln(context.Background(), "npm", "GHSA-x")
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

// TestOSVVersions reads real records: Next.js with four fixed release lines,
// request with no fix (last_affected) next to @cypress/request with one, and
// a Go record for the standard library and golang.org/x/net.
func TestOSVVersions(t *testing.T) {
	next := Package{Ecosystem: "npm", Name: "next"}
	request := Package{Ecosystem: "npm", Name: "request"}
	cypress := Package{Ecosystem: "npm", Name: "@cypress/request"}
	stdlib := Package{Ecosystem: "Go", Name: "stdlib"}
	xnet := Package{Ecosystem: "Go", Name: "golang.org/x/net"}
	tests := []struct {
		file, id string
		want     map[Package]string
		watched  []Package // an item watching these packages
		wantItem string
	}{
		{"osv-next.json", "GHSA-f82v-jwr5-mffw",
			map[Package]string{next: "fixed in 15.2.3, 14.2.25, 13.5.9 and 12.3.5"},
			[]Package{next}, "fixed in 15.2.3, 14.2.25, 13.5.9 and 12.3.5"},
		{"osv-request.json", "GHSA-p8p7-x288-28g6",
			map[Package]string{request: "affected up to 2.88.2, no fix yet", cypress: "fixed in 3.0.0"},
			[]Package{request, cypress}, "request: affected up to 2.88.2, no fix yet; @cypress/request: fixed in 3.0.0"},
		{"osv-go.json", "GO-2024-2687",
			map[Package]string{stdlib: "fixed in 1.22.2 and 1.21.9", xnet: "fixed in 0.23.0"},
			[]Package{xnet}, "fixed in 0.23.0"},
	}
	for _, tt := range tests {
		t.Run(tt.file, func(t *testing.T) {
			srv := serveFile(t, tt.file)
			v, err := testClient(srv).OSVVuln(context.Background(), "npm", tt.id)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(v.Versions, tt.want) {
				t.Errorf("Versions = %q, want %q", v.Versions, tt.want)
			}
			if got := v.VersionsFor(tt.watched); got != tt.wantItem {
				t.Errorf("VersionsFor = %q, want %q", got, tt.wantItem)
			}
		})
	}
}

func TestOSVVersionsText(t *testing.T) {
	tests := []struct {
		name     string
		affected string // the record's affected array, all for npm:pkg
		want     string // "" = no text
	}{
		{"fixed", `[{"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.2.3"}]}]}]`, "fixed in 1.2.3"},
		{"no fix", `[{"ranges":[{"type":"SEMVER","events":[{"introduced":"0"}]}]}]`, "no fixed version yet"},
		{"last affected", `[{"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"1.0"},{"last_affected":"4.2"}]}]}]`, "affected up to 4.2, no fix yet"},
		{"one line fixed, a newer one open", `[{"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.2.0"},{"introduced":"2.0.0"}]}]}]`,
			"fixed in 1.2.0, no fix yet for some versions"},
		{"both lines fixed", `[{"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.21.9"},{"introduced":"1.22.0-0"},{"fixed":"1.22.2"}]}]}]`,
			"fixed in 1.22.2 and 1.21.9"},
		{"numbers sort as numbers", `[{"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.9.2"},{"introduced":"1.10.0"},{"fixed":"1.10.1"}]}]}]`,
			"fixed in 1.10.1 and 1.9.2"},
		{"at most five", `[{"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.1"},{"introduced":"2"},{"fixed":"2.1"},{"introduced":"3"},{"fixed":"3.1"},{"introduced":"4"},{"fixed":"4.1"}]}]},
			{"ranges":[{"type":"SEMVER","events":[{"introduced":"5"},{"fixed":"5.1"},{"introduced":"6"},{"fixed":"6.1"},{"introduced":"10"},{"fixed":"10.1"}]}]}]`,
			"fixed in 10.1, 6.1, 5.1, 4.1, 3.1 and 2 more"},
		{"duplicates once", `[{"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"},{"fixed":"2.0"}]}]},{"ranges":[{"type":"ECOSYSTEM","events":[{"introduced":"0"},{"fixed":"2.0"}]}]}]`,
			"fixed in 2.0"},
		{"GIT ranges skipped", `[{"ranges":[{"type":"GIT","repo":"https://example.com/r","events":[{"introduced":"0"},{"fixed":"a1b2c3d"}]}]}]`, ""},
		{"GIT next to SEMVER", `[{"ranges":[{"type":"GIT","events":[{"introduced":"0"},{"fixed":"a1b2c3d"}]},{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"3.0.0"}]}]}]`,
			"fixed in 3.0.0"},
		{"limit is not a missing fix", `[{"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"limit":"2.0.0"}]}]}]`, ""},
		{"listed versions only", `[{"versions":["1.0.1","1.0.2"]}]`, "affects 1.0.2 and 1.0.1"},
		{"many listed versions", `[{"versions":["1","2","3","4","5","6","7","8"]}]`, "affects 8, 7, 6, 5, 4 and 3 more"},
		{"ranges win over listed versions", `[{"ranges":[{"type":"SEMVER","events":[{"introduced":"0"},{"fixed":"1.0.3"}]}],"versions":["1.0.1","1.0.2"]}]`,
			"fixed in 1.0.3"},
		{"nothing", `[{}]`, ""},
	}
	pkg := Package{Ecosystem: "npm", Name: "pkg"}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var affected []map[string]any
			if err := json.Unmarshal([]byte(tt.affected), &affected); err != nil {
				t.Fatal(err)
			}
			for _, a := range affected {
				a["package"] = map[string]string{"ecosystem": "npm", "name": "pkg"}
			}
			body, _ := json.Marshal(map[string]any{"id": "GHSA-x", "affected": affected})
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(body) }))
			defer srv.Close()
			v, err := testClient(srv).OSVVuln(context.Background(), "npm", "GHSA-x")
			if err != nil {
				t.Fatal(err)
			}
			if got := v.Versions[pkg]; got != tt.want {
				t.Errorf("text = %q, want %q", got, tt.want)
			}
			if _, ok := v.Versions[pkg]; ok == (tt.want == "") {
				t.Errorf("Versions = %q: want an entry only for a text", v.Versions)
			}
		})
	}
}

func TestVersionsFor(t *testing.T) {
	a := Package{Ecosystem: "npm", Name: "a"}
	b := Package{Ecosystem: "npm", Name: "b"}
	c := Package{Ecosystem: "npm", Name: "c"} // no text
	v := OSVVuln{Versions: map[Package]string{a: "fixed in 1.0.1", b: "no fixed version yet"}}
	var fixed []string
	for i := range 30 {
		fixed = append(fixed, fmt.Sprintf("1.0.%d", i))
	}
	long := OSVVuln{Versions: map[Package]string{a: "fixed in " + strings.Join(fixed[:20], ", "), b: "fixed in " + strings.Join(fixed[20:], ", ")}}
	tests := []struct {
		name string
		v    OSVVuln
		pkgs []Package
		want string
	}{
		{"one package, no name", v, []Package{a}, "fixed in 1.0.1"},
		{"two packages, named", v, []Package{a, b}, "a: fixed in 1.0.1; b: no fixed version yet"},
		{"package without a text left out", v, []Package{c, b}, "b: no fixed version yet"},
		{"only a package without a text", v, []Package{c}, ""},
		{"none", v, nil, ""},
		{"cut after a whole version", long, []Package{a, b}, "a: fixed in " + strings.Join(fixed[:20], ", ") + "; b: fixed in 1.0.20, 1.0.21..."},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := tt.v.VersionsFor(tt.pkgs)
			if got != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
			if len(got) > maxVersionsBytes {
				t.Errorf("%d bytes, want at most %d", len(got), maxVersionsBytes)
			}
		})
	}
}
