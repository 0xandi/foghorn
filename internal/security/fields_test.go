package security

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

// extra encodes f for a literal.
func extra(f Fields) json.RawMessage {
	var en core.Entry
	en.SetExtra(f)
	return en.Extra
}

func TestFormatAlert(t *testing.T) {
	osv := core.Item{
		SubjectID:   "nextjs",
		SubjectName: "Next.js",
		Entry: core.Entry{
			Title: "Next.js middleware authorization bypass",
			Text:  "### Summary\nAn attacker can bypass middleware. Details follow.",
			URL:   "https://osv.dev/vulnerability/GHSA-abcd-efgh-ijkl",
			Keys:  []string{"CVE-2026-1234", "GHSA-abcd-efgh-ijkl"},
			Extra: extra(Fields{Severity: "CRITICAL"}),
		},
		Level: core.LevelAlert,
	}
	kevUpdate := osv
	kevUpdate.SetExtra(Fields{Severity: "CRITICAL", KEV: true})
	kevUpdate.Reason, kevUpdate.SentAt = "now actively exploited (CISA KEV)", time.Date(2026, 11, 4, 8, 0, 0, 0, time.UTC)
	osvVersions := osv
	osvVersions.SetExtra(Fields{Severity: "CRITICAL", Versions: "next: fixed in 15.2.3 and 14.2.30; @next/font: no fixed version yet\n"})

	tests := []struct {
		name string
		it   core.Item
		want string
	}{
		{
			name: "feed",
			it: core.Item{
				SubjectID:   "railway",
				SubjectName: "Railway",
				Entry: core.Entry{
					Title: "Incident report: unauthorized access to build logs",
					Text:  "We detected unauthorized access to a subset of build logs on 21 October. We rotated all tokens.",
					URL:   "https://blog.railway.com/p/incident-report",
				},
				Level: core.LevelAlert,
			},
			want: "[ALERT] Railway\n" +
				"Incident report: unauthorized access to build logs\n" +
				"We detected unauthorized access to a subset of build logs on 21 October.\n" +
				"https://blog.railway.com/p/incident-report",
		},
		{
			name: "osv critical",
			it:   osv,
			want: "[ALERT] Next.js\n" +
				"Next.js middleware authorization bypass\n" +
				"An attacker can bypass middleware.\n" +
				"CVE-2026-1234, GHSA-abcd-efgh-ijkl · CRITICAL\n" +
				"https://osv.dev/vulnerability/GHSA-abcd-efgh-ijkl",
		},
		{
			name: "osv with versions",
			it:   osvVersions,
			want: "[ALERT] Next.js\n" +
				"Next.js middleware authorization bypass\n" +
				"An attacker can bypass middleware.\n" +
				"CVE-2026-1234, GHSA-abcd-efgh-ijkl · CRITICAL\n" +
				"Versions: next: fixed in 15.2.3 and 14.2.30; ＠next/font: no fixed version yet\n" +
				"https://osv.dev/vulnerability/GHSA-abcd-efgh-ijkl",
		},
		{
			name: "kev",
			it: core.Item{
				SubjectID:   "vendor-fortinet",
				SubjectName: "Fortinet",
				Entry: core.Entry{
					Title: "CVE-2026-9999: Fortinet FortiOS Out-of-Bounds Write",
					Text:  "Fortinet FortiOS contains an out-of-bounds write vulnerability. It allows code execution.",
					URL:   "https://nvd.nist.gov/vuln/detail/CVE-2026-9999",
					Keys:  []string{"CVE-2026-9999"},
					Extra: extra(Fields{KEV: true}),
				},
				Level: core.LevelAlert,
			},
			want: "[ALERT] Fortinet\n" +
				"CVE-2026-9999: Fortinet FortiOS Out-of-Bounds Write\n" +
				"Fortinet FortiOS contains an out-of-bounds write vulnerability.\n" +
				"CVE-2026-9999 · actively exploited (CISA KEV)\n" +
				"https://nvd.nist.gov/vuln/detail/CVE-2026-9999",
		},
		{
			name: "malicious package, name falls back to id",
			it: core.Item{
				SubjectID: "npm:left-pad",
				Entry: core.Entry{
					Title: "Malicious code in left-pad (npm)",
					URL:   "https://osv.dev/vulnerability/MAL-2026-1234",
					Keys:  []string{"MAL-2026-1234"},
					Extra: extra(Fields{Malicious: true}),
				},
				Level: core.LevelAlert,
			},
			want: "[ALERT] npm:left-pad\n" +
				"Malicious code in left-pad (npm)\n" +
				"MAL-2026-1234 · malicious package\n" +
				"https://osv.dev/vulnerability/MAL-2026-1234",
		},
		{
			name: "update: now in kev",
			it:   kevUpdate,
			want: "[ALERT UPDATE] Next.js\n" +
				"Update: now actively exploited (CISA KEV)\n" +
				"Next.js middleware authorization bypass\n" +
				"An attacker can bypass middleware.\n" +
				"CVE-2026-1234, GHSA-abcd-efgh-ijkl · CRITICAL · actively exploited (CISA KEV)\n" +
				"https://osv.dev/vulnerability/GHSA-abcd-efgh-ijkl",
		},
		{
			name: "summary equal to title is not repeated, bad link dropped",
			it: core.Item{
				SubjectName: "Acme",
				Entry:       core.Entry{Title: "Same text", Text: "Same text", URL: "javascript:alert(1)"},
			},
			want: "[ALERT] Acme\nSame text",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := Format.Alert(tt.it); got != tt.want {
				t.Errorf("got:\n%s\n\nwant:\n%s", got, tt.want)
			}
		})
	}
}

func TestToJSON(t *testing.T) {
	it := core.Item{ID: 7, SubjectID: "nextjs", SubjectName: "Next.js", SourceKey: "osv:npm", Level: core.LevelAlert,
		Entry: core.Entry{Title: "Bypass @room", Extra: extra(Fields{Severity: "CRITICAL", KEV: true, Versions: "@next/font: fixed in\n15.2.3"})}}
	data, err := json.Marshal(ToJSON(it))
	want := `{"id":7,"level":"alert","technology":"nextjs","technology_name":"Next.js","title":"Bypass ＠room","summary":"","url":"",` +
		`"severity":"CRITICAL","versions":"＠next/font: fixed in 15.2.3","kev":true,"malicious":false,"source":"osv:npm"}`
	if err != nil || string(data) != want {
		t.Errorf("got  %s, %v\nwant %s", data, err, want)
	}
}

// A command may give a severity, but not claim what only KEV and OSV know.
func TestExecExtra(t *testing.T) {
	got, err := execExtra([]byte(`{"guid":"a","severity":"HIGH","kev":true,"malicious":true,"vendor":"V","product":"P","versions":"1.0"}`))
	if err != nil || got != (Fields{Severity: "HIGH"}) {
		t.Errorf("got %+v, %v; want only the severity", got, err)
	}
	if _, err := execExtra([]byte(`{"severity":3}`)); err == nil || !strings.Contains(err.Error(), "severity") {
		t.Errorf("a number as severity: err = %v", err)
	}
}
