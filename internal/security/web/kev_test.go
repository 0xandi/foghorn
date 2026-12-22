package web

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/0xandi/foghorn/internal/security"
)

// kevSite serves a KEV catalogue at /kev.json with entries added days ago
// and counts the downloads. It answers 500 when broken is set.
func kevSite(t *testing.T, s *Server, broken bool) *atomic.Int32 {
	t.Helper()
	day := func(daysAgo int) string { return time.Now().AddDate(0, 0, -daysAgo).Format(time.DateOnly) }
	catalogue := fmt.Sprintf(`{"vulnerabilities":[
{"cveID":"CVE-2026-1","vendorProject":"Acme","product":"Widget","dateAdded":%q},
{"cveID":"CVE-2026-2","vendorProject":"Acme","product":"Widget","dateAdded":%q},
{"cveID":"CVE-2026-3","vendorProject":"Acme","product":"Gadget","dateAdded":%q},
{"cveID":"CVE-2020-1","vendorProject":"Acme","product":"Old","dateAdded":"2020-01-01"},
{"cveID":"CVE-2026-4","vendorProject":"Initech","product":"TPS","dateAdded":%q}]}`, day(10), day(20), day(30), day(5))
	var downloads atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		downloads.Add(1)
		if broken || r.URL.Path != "/kev.json" {
			http.Error(w, "broken", http.StatusInternalServerError)
			return
		}
		io.WriteString(w, catalogue)
	}))
	t.Cleanup(srv.Close)
	s.Client = security.NewClient("test")
	s.Client.KEVURL = srv.URL + "/kev.json"
	return &downloads
}

const (
	acmeNote  = "Acme matched 3 KEV entries in the last year. To narrow it, use Acme/Widget (2), Acme/Gadget (1)."
	acmeeNote = `No CISA KEV entry was ever listed under "Acmee". Check the spelling as CISA writes it.`
)

func TestKEVNotesOnSave(t *testing.T) {
	s := newServer(t)
	downloads := kevSite(t, s, false)
	acme := func(kev string) url.Values {
		return url.Values{"id": {"acme"}, "name": {"Acme Cloud"},
			"feed_url": {"https://acme.example/feed.xml"}, "feed_match": {"security"}, "keep": {"0"}, "kev": {kev}}
	}

	_, msg, errMsg := submit(t, s, "/technology", acme("Acme\nAcmee\nAcme/Widget"))
	if want := "Saved Acme Cloud. " + acmeNote + " " + acmeeNote; msg != want || errMsg != "" {
		t.Errorf("save:\n msg %q\nwant %q (err %q)", msg, want, errMsg)
	}
	if got := loadConfig(t, s).Technologies[0].KEV; !slices.Equal(got, []string{"Acme", "Acmee", "Acme/Widget"}) {
		t.Errorf("saved kev = %v: a name CISA never listed must still be saved", got)
	}

	// Names saved before are not checked again; the catalogue is kept an hour.
	if _, msg, _ := submit(t, s, "/technology", acme("Acme\nAcmee\nAcme/Widget\nInitech")); msg != "Saved Acme Cloud. Initech matched 1 KEV entry in the last year. To narrow it, use Initech/TPS (1)." {
		t.Errorf("second save: msg %q", msg)
	}
	if n := downloads.Load(); n != 1 {
		t.Errorf("%d downloads within the hour, want 1", n)
	}
	s.kev.at = s.kev.at.Add(-2 * time.Hour)
	if _, msg, _ := submit(t, s, "/technology", acme("Acme\nAcmee\nAcme/Widget\nInitech\nAcme/Gizmo")); !strings.Contains(msg, `"Acme/Gizmo"`) {
		t.Errorf("third save: msg %q", msg)
	}
	if n := downloads.Load(); n != 2 {
		t.Errorf("%d downloads after the hour, want 2", n)
	}

	// A registry entry saved with a KEV name becomes your own copy, checked the same way.
	form := railwayForm()
	form.Set("kev", "Acmee")
	if _, msg, _ := submit(t, s, "/technology", form); msg != "Saved Railway. "+acmeeNote {
		t.Errorf("registry copy: msg %q", msg)
	}
}

func TestKEVNotesOnAddWatch(t *testing.T) {
	s := newServer(t)
	kevSite(t, s, false)
	tests := []struct{ id, msg string }{
		{"vendor:Acme", "Now watching Acme. " + acmeNote},
		{"vendor:Acmee", "Now watching Acmee. " + acmeeNote},
		{"vendor:Acme/Widget", "Now watching Acme Widget."},
		{"railway", "Now watching Railway. Untick a feed below to stop reading it."},
	}
	for _, tt := range tests {
		if _, msg, errMsg := submit(t, s, "/watch/add", url.Values{"id": {tt.id}}); msg != tt.msg || errMsg != "" {
			t.Errorf("add %s:\n msg %q\nwant %q (err %q)", tt.id, msg, tt.msg, errMsg)
		}
	}
	if got := loadConfig(t, s).Watch; !slices.Contains(got, "vendor:Acmee") {
		t.Errorf("watch = %v: a name CISA never listed must still be added", got)
	}
}

func TestKEVNotesSkippedWhenCatalogueFails(t *testing.T) {
	s := newServer(t)
	kevSite(t, s, true)
	var log bytes.Buffer
	s.Log = slog.New(slog.NewTextHandler(&log, nil))
	if _, msg, errMsg := submit(t, s, "/watch/add", url.Values{"id": {"vendor:Acmee"}}); msg != "Now watching Acmee." || errMsg != "" {
		t.Errorf("msg %q err %q", msg, errMsg)
	}
	if !strings.Contains(log.String(), "level=WARN") || !strings.Contains(log.String(), "could not check KEV names") ||
		strings.Contains(log.String(), "kev.json") {
		t.Errorf("want a warning without the URL path, log:\n%s", log.String())
	}

	s.Client = nil // no client: no check, no warning
	log.Reset()
	if _, msg, _ := submit(t, s, "/watch/add", url.Values{"id": {"vendor:Initech"}}); msg != "Now watching Initech." || log.Len() != 0 {
		t.Errorf("without a client: msg %q, log %q", msg, log.String())
	}
}
