package security

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// When cisa.gov refuses, the copy on GitHub is read; another address set in
// its place has no copy.
func TestFetchKEVMirror(t *testing.T) {
	const list = `{"vulnerabilities":[{"cveID":"CVE-2026-0001","vendorProject":"Acme","product":"Door"}]}`
	var hosts []string
	status := map[string]int{}
	c := NewClient("test")
	c.HTTP = &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		hosts = append(hosts, r.URL.Host)
		code := status[r.URL.Host]
		return &http.Response{StatusCode: code, Status: http.StatusText(code), Header: http.Header{}, Body: io.NopCloser(strings.NewReader(list)), Request: r}, nil
	})}
	const cisa, github = "www.cisa.gov", "raw.githubusercontent.com"
	for _, tc := range []struct {
		name         string
		cisa, github int
		url          string
		hosts        string
		ok           bool
	}{
		{"cisa answers", 200, 200, DefaultKEVURL, cisa, true},
		{"cisa refuses", 403, 200, DefaultKEVURL, cisa + " " + github, true},
		{"both refuse", 403, 404, DefaultKEVURL, cisa + " " + github, false},
		{"another address", 403, 200, "https://www.cisa.gov/other.json", cisa, false},
	} {
		hosts, status[cisa], status[github], c.KEVURL = nil, tc.cisa, tc.github, tc.url
		res, err := c.FetchKEV(t.Context(), "", "")
		if got := strings.Join(hosts, " "); got != tc.hosts || (err == nil) != tc.ok || tc.ok && len(res.Entries) != 1 {
			t.Errorf("%s: asked %q, %d entries, err %v", tc.name, got, len(res.Entries), err)
		}
		if tc.name == "both refuse" && err != nil && !(strings.Contains(err.Error(), cisa) && strings.Contains(err.Error(), github)) {
			t.Errorf("the error does not name both: %v", err)
		}
	}
}
