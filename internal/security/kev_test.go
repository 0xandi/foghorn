package security

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

func TestFetchKEV(t *testing.T) {
	data, err := os.ReadFile("testdata/kev.json")
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		if r.Header.Get("If-None-Match") == `"k1"` {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", `"k1"`)
		w.Write(data)
	}))
	defer srv.Close()
	c := testClient(srv)

	res, err := c.FetchKEV(context.Background(), "", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []core.Entry{
		{
			GUID:      "CVE-2024-27834",
			Title:     "Apple Multiple Products: Apple Multiple Products Improper Authentication Vulnerability",
			URL:       "https://nvd.nist.gov/vuln/detail/CVE-2024-27834",
			Text:      "Apple iOS, iPadOS, macOS, Safari, tvOS and watchOS 10.5 contain an improper authentication vulnerability.\nRequired action: Apply mitigations per vendor instructions.",
			Published: time.Date(2026, 11, 4, 0, 0, 0, 0, time.UTC),
			Keys:      []string{"CVE-2024-27834"},
			Extra:     extra(Fields{KEV: true, Vendor: "Apple", Product: "Multiple Products"}),
		},
		{
			GUID:      "CVE-2026-24858",
			Title:     "Fortinet FortiOS: Fortinet FortiOS Authentication Bypass Vulnerability",
			URL:       "https://nvd.nist.gov/vuln/detail/CVE-2026-24858",
			Text:      "Fortinet FortiOS contains an authentication bypass vulnerability.",
			Published: time.Date(2026, 1, 27, 0, 0, 0, 0, time.UTC),
			Keys:      []string{"CVE-2026-24858"},
			Extra:     extra(Fields{KEV: true, Vendor: "Fortinet", Product: "FortiOS"}),
		},
	}
	if !reflect.DeepEqual(res.Entries, want) {
		t.Errorf("entries:\n got %+v\nwant %+v", res.Entries, want)
	}
	if res.ETag != `"k1"` {
		t.Errorf("ETag = %q", res.ETag)
	}

	again, err := c.FetchKEV(context.Background(), res.ETag, "")
	if err != nil || !again.NotModified || len(again.Entries) != 0 {
		t.Errorf("conditional fetch = %+v, %v; want NotModified", again, err)
	}
	for _, p := range paths {
		if p != "/kev.json" {
			t.Errorf("requested %q, want /kev.json", p)
		}
	}
}

func TestFetchKEVErrors(t *testing.T) {
	tests := []struct{ name, body, wantErr string }{
		{"empty catalogue", `{"vulnerabilities":[]}`, "no vulnerabilities"},
		{"not json", `<html>`, "parse KEV"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Write([]byte(tt.body))
			}))
			defer srv.Close()
			_, err := testClient(srv).FetchKEV(context.Background(), "", "")
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}
