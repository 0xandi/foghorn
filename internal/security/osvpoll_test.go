package security

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
)

// osvEnv returns an env watching npm:next whose first poll has run at t0,
// so the npm cursor is t0-1h and the package baseline is t0.
func osvEnv(t *testing.T) *env {
	t.Helper()
	ev := newEnv(t)
	ev.techs = []Technology{{ID: "next", Name: "Next.js", Packages: []string{"npm:next"}}}
	ev.web.addOSV(osvRec{ID: "GHSA-base", Published: t0.Add(-48 * time.Hour), Modified: t0.Add(-time.Hour), Affected: npm("next")})
	ev.poll(t, t0)
	if st := ev.state(t, "osv:npm"); st.Cursor != t0.Add(-time.Hour).Format(time.RFC3339Nano) {
		t.Fatalf("first poll cursor = %q", st.Cursor)
	}
	if st := ev.state(t, "osv:npm:next"); !st.BaselineAt.Equal(t0) {
		t.Fatalf("package baseline = %v", st.BaselineAt)
	}
	return ev
}

func TestOSVRecords(t *testing.T) {
	pub, mod := t0.Add(5*time.Minute), t0.Add(10*time.Minute)
	tests := []struct {
		name     string
		recs     []osvRec
		want     []core.Level // levels of the stored items
		wantSent int
		wantKeys []string // keys of the stored item, if checked
	}{
		{
			name: "modified now but published before the baseline",
			recs: []osvRec{{ID: "GHSA-old", Published: t0.AddDate(0, -6, 0), Modified: mod, Affected: npm("next"), DatabaseSpecific: sev("CRITICAL")}},
		},
		{
			name:     "malicious package",
			recs:     []osvRec{{ID: "MAL-2026-1", Published: pub, Modified: mod, Affected: npm("next")}},
			want:     []core.Level{core.LevelAlert},
			wantSent: 1,
		},
		{
			name:     "critical",
			recs:     []osvRec{{ID: "GHSA-crit", Published: pub, Modified: mod, Affected: npm("next"), DatabaseSpecific: sev("critical")}},
			want:     []core.Level{core.LevelAlert},
			wantSent: 1,
		},
		{
			name: "moderate goes to the digest",
			recs: []osvRec{{ID: "GHSA-mod", Published: pub, Modified: mod, Affected: npm("next"), DatabaseSpecific: sev("MODERATE")}},
			want: []core.Level{core.LevelDigest},
		},
		{
			name: "withdrawn",
			recs: []osvRec{{ID: "GHSA-wd", Published: pub, Modified: mod, Withdrawn: mod.Format(time.RFC3339), Affected: npm("next"), DatabaseSpecific: sev("CRITICAL")}},
		},
		{
			name: "unwatched package",
			recs: []osvRec{{ID: "MAL-2026-2", Published: pub, Modified: mod, Affected: npm("left-pad")}},
		},
		{
			name: "records sharing an alias merge",
			recs: []osvRec{
				{ID: "GHSA-mmmm-nnnn-pppp", Published: pub, Modified: mod, Affected: npm("next"), DatabaseSpecific: sev("HIGH")},
				{ID: "MAL-2026-3", Aliases: []string{"GHSA-mmmm-nnnn-pppp"}, Published: pub, Modified: mod, Affected: npm("next")},
			},
			want:     []core.Level{core.LevelAlert},
			wantSent: 1,
			wantKeys: []string{"GHSA-mmmm-nnnn-pppp", "MAL-2026-3"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ev := osvEnv(t)
			ev.web.addOSV(tt.recs...)
			ev.poll(t, t0.Add(30*time.Minute))

			var levels []core.Level
			items := ev.items(t)
			for _, it := range items {
				levels = append(levels, it.Level)
			}
			if !slices.Equal(levels, tt.want) {
				t.Fatalf("levels = %v, want %v", levels, tt.want)
			}
			if len(ev.notifier.alerts) != tt.wantSent {
				t.Errorf("sent %d alerts, want %d", len(ev.notifier.alerts), tt.wantSent)
			}
			if tt.wantKeys != nil {
				keys := slices.Sorted(slices.Values(items[0].Keys))
				if !slices.Equal(keys, tt.wantKeys) {
					t.Errorf("keys = %v, want %v", keys, tt.wantKeys)
				}
			}
			if st := ev.state(t, "osv:npm"); st.Cursor != mod.Format(time.RFC3339Nano) || st.Failures != 0 {
				t.Errorf("state = %+v", st)
			}
		})
	}
}

func TestOSVCursorStopsAtFailedRecord(t *testing.T) {
	ev := osvEnv(t)
	rec := func(id string, modified time.Duration) osvRec {
		return osvRec{ID: id, Published: t0.Add(time.Minute), Modified: t0.Add(modified), Affected: npm("next")}
	}
	// Newest first. R2 fails and shares its Modified time with R1.
	ev.web.addOSV(rec("R3", 30*time.Minute), rec("R2", 20*time.Minute), rec("R1", 20*time.Minute), rec("R0", 10*time.Minute))
	ev.web.setStatus("/npm/R2.json", http.StatusInternalServerError, "")

	ev.poll(t, t0.Add(40*time.Minute))
	if n := len(ev.items(t)); n != 2 {
		t.Fatalf("stored %d items, want R0 and R1", n)
	}
	st := ev.state(t, "osv:npm")
	if st.Cursor != t0.Add(10*time.Minute).Format(time.RFC3339Nano) || st.Failures != 1 {
		t.Fatalf("state = %+v, want cursor at R0 and one failure", st)
	}

	ev.web.setStatus("/npm/R2.json", 0, "")
	ev.poll(t, t0.Add(70*time.Minute))
	if n := len(ev.items(t)); n != 4 {
		t.Fatalf("stored %d items, want 4 (R1 merged, not duplicated)", n)
	}
	st = ev.state(t, "osv:npm")
	if st.Cursor != t0.Add(30*time.Minute).Format(time.RFC3339Nano) || st.Failures != 0 {
		t.Errorf("state = %+v", st)
	}
}

func TestOSVSinceReplay(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{{ID: "next", Name: "Next.js", Packages: []string{"npm:next"}}}
	ev.Since = t0.Add(-24 * time.Hour)
	ev.web.addOSV(
		osvRec{ID: "MAL-new", Published: t0.Add(-2 * time.Hour), Modified: t0.Add(-time.Hour), Affected: npm("next")},
		osvRec{ID: "MAL-old", Published: t0.Add(-72 * time.Hour), Modified: t0.Add(-2 * time.Hour), Affected: npm("next")},
		osvRec{ID: "MAL-older", Published: t0.Add(-72 * time.Hour), Modified: t0.Add(-48 * time.Hour), Affected: npm("next")},
	)
	ev.poll(t, t0)
	items := ev.items(t)
	if len(items) != 1 || items[0].GUID != "MAL-new" {
		t.Fatalf("items = %+v, want only MAL-new", items)
	}
	if st := ev.state(t, "osv:npm:next"); !st.BaselineAt.Equal(ev.Since) {
		t.Errorf("package baseline = %v, want Since", st.BaselineAt)
	}
}

func TestOSVRecordForCVEInKEV(t *testing.T) {
	kev := kevVuln{CVEID: "CVE-2026-7777", Vendor: "Vercel", Product: "Next.js", DateAdded: "2026-11-04"}
	rec := osvRec{ID: "GHSA-kev", Aliases: []string{"CVE-2026-7777"}, Published: t0.Add(40 * time.Minute),
		Modified: t0.Add(45 * time.Minute), Affected: npm("next"), DatabaseSpecific: sev("HIGH")}
	for _, samePoll := range []bool{false, true} {
		t.Run(fmt.Sprint("same poll ", samePoll), func(t *testing.T) {
			ev := osvEnv(t)
			ev.web.addKEV(kev)
			if !samePoll {
				ev.poll(t, t0.Add(30*time.Minute))
			}
			ev.web.addOSV(rec)
			ev.poll(t, t0.Add(time.Hour))
			items := ev.items(t)
			if len(items) != 1 || items[0].Level != core.LevelAlert || !FieldsOf(items[0].Entry).KEV {
				t.Fatalf("items = %+v, want one KEV alert", items)
			}
			if len(ev.notifier.alerts) != 1 || ev.notifier.alerts[0].update {
				t.Errorf("alerts = %+v, want one new alert", ev.notifier.alerts)
			}
		})
	}
}

func TestOSVRecordFailingAfterOutageIsNotSkipped(t *testing.T) {
	ev := osvEnv(t)
	ev.web.setStatus("/npm/modified_id.csv", http.StatusInternalServerError, "")
	ev.poll(t, t0.Add(30*time.Minute))
	ev.poll(t, t0.Add(48*time.Hour))

	// The bucket is back, but one record fails twice, 30 min apart.
	ev.web.setStatus("/npm/modified_id.csv", 0, "")
	ev.web.addOSV(
		osvRec{ID: "R2", Published: t0.Add(time.Minute), Modified: t0.Add(20 * time.Minute), Affected: npm("next")},
		osvRec{ID: "R1", Published: t0.Add(time.Minute), Modified: t0.Add(10 * time.Minute), Affected: npm("next")},
	)
	ev.web.setStatus("/npm/R1.json", http.StatusInternalServerError, "")
	ev.poll(t, t0.Add(49*time.Hour))
	ev.poll(t, t0.Add(49*time.Hour+30*time.Minute))
	if n := len(ev.items(t)); n != 0 {
		t.Fatalf("stored %d items: R1 was skipped after failing for 30 min", n)
	}
	if st := ev.state(t, "osv:npm"); !st.FailingSince.Equal(t0.Add(30 * time.Minute)) {
		t.Errorf("FailingSince = %v, want when the outage started", st.FailingSince)
	}
}

// Other errors in between do not restart the day a stuck record gets.
func TestOSVSkipsStuckRecordDespiteOtherErrors(t *testing.T) {
	ev := osvEnv(t)
	rec := func(id string, modified time.Duration) osvRec {
		return osvRec{ID: id, Published: t0.Add(time.Minute), Modified: t0.Add(modified), Affected: npm("next")}
	}
	ev.web.addOSV(rec("R2", 20*time.Minute), rec("R1", 10*time.Minute))
	ev.web.setStatus("/npm/R1.json", http.StatusNotFound, "")
	ev.poll(t, t0.Add(30*time.Minute))
	ev.web.setStatus("/npm/modified_id.csv", http.StatusInternalServerError, "")
	ev.poll(t, t0.Add(12*time.Hour))
	ev.web.setStatus("/npm/modified_id.csv", 0, "")
	ev.poll(t, t0.Add(13*time.Hour))
	ev.poll(t, t0.Add(25*time.Hour))
	if items := ev.items(t); len(items) != 1 || items[0].GUID != "R2" {
		t.Fatalf("items = %+v, want R2 after skipping R1", items)
	}

	// A later failure of the same record starts a new day.
	ev.web.addOSV(rec("R1", 26*time.Hour))
	ev.poll(t, t0.Add(27*time.Hour))
	if st := ev.state(t, "osv:npm"); st.Failures != 1 {
		t.Errorf("state = %+v, want R1 failing again, not skipped at once", st)
	}
}

func TestOSVSkipsRecordStuckForADay(t *testing.T) {
	ev := osvEnv(t)
	rec := func(id string, modified time.Duration) osvRec {
		return osvRec{ID: id, Published: t0.Add(time.Minute), Modified: t0.Add(modified), Affected: npm("next")}
	}
	ev.web.addOSV(rec("R2", 20*time.Minute), rec("R1", 10*time.Minute))
	ev.web.setStatus("/npm/R1.json", http.StatusNotFound, "")

	ev.poll(t, t0.Add(30*time.Minute))
	ev.poll(t, t0.Add(12*time.Hour))
	if n := len(ev.items(t)); n != 0 {
		t.Fatalf("stored %d items while R1 blocks the cursor, want 0", n)
	}

	ev.poll(t, t0.Add(25*time.Hour))
	items := ev.items(t)
	if len(items) != 1 || items[0].GUID != "R2" {
		t.Fatalf("items = %+v, want R2 after skipping R1", items)
	}
	if st := ev.state(t, "osv:npm"); st.Failures != 0 || st.Cursor != t0.Add(20*time.Minute).Format(time.RFC3339Nano) {
		t.Errorf("state = %+v", st)
	}
}

// npmRange is an affected npm package with one SEMVER range, its events
// given as pairs: "introduced", "0", "fixed", "1.2.3", ...
func npmRange(name string, events ...string) osvAffected {
	a := npm(name)[0]
	r := osvRange{Type: "SEMVER"}
	for i := 0; i+1 < len(events); i += 2 {
		r.Events = append(r.Events, map[string]string{events[i]: events[i+1]})
	}
	a.Ranges = []osvRange{r}
	return a
}

func TestOSVVersionsOnItems(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{
		{ID: "next", Name: "Next.js", Packages: []string{"npm:next"}},
		{ID: "web", Name: "Web stack", Packages: []string{"npm:next", "npm:react"}},
	}
	ev.web.addOSV(osvRec{ID: "GHSA-base", Published: t0.Add(-48 * time.Hour), Modified: t0.Add(-time.Hour), Affected: npm("next")})
	ev.poll(t, t0)

	versions := func(t *testing.T, want map[string]string) {
		t.Helper()
		got := map[string]string{}
		for _, it := range ev.items(t) {
			got[it.SubjectID] = FieldsOf(it.Entry).Versions
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("versions by technology = %q, want %q", got, want)
		}
	}
	next := npmRange("next", "introduced", "0", "fixed", "14.2.30", "introduced", "15.0.0", "fixed", "15.2.3")
	ev.web.addOSV(osvRec{ID: "GHSA-vers", Published: t0.Add(5 * time.Minute), Modified: t0.Add(10 * time.Minute),
		Affected: []osvAffected{next, npmRange("react", "introduced", "0", "last_affected", "19.0.0")}, DatabaseSpecific: sev("HIGH")})
	ev.poll(t, t0.Add(30*time.Minute))
	versions(t, map[string]string{
		"next": "fixed in 15.2.3 and 14.2.30",
		"web":  "next: fixed in 15.2.3 and 14.2.30; react: affected up to 19.0.0, no fix yet",
	})

	// A record that merges in without versions keeps the text.
	ev.web.addOSV(osvRec{ID: "MAL-2026-9", Aliases: []string{"GHSA-vers"}, Published: t0.Add(35 * time.Minute),
		Modified: t0.Add(40 * time.Minute), Affected: npm("next", "react")})
	ev.poll(t, t0.Add(time.Hour))
	versions(t, map[string]string{
		"next": "fixed in 15.2.3 and 14.2.30",
		"web":  "next: fixed in 15.2.3 and 14.2.30; react: affected up to 19.0.0, no fix yet",
	})

	// The updated record's text replaces it.
	ev.web.addOSV(osvRec{ID: "GHSA-vers", Published: t0.Add(5 * time.Minute), Modified: t0.Add(70 * time.Minute),
		Affected: []osvAffected{next, npmRange("react", "introduced", "0", "fixed", "19.0.1")}, DatabaseSpecific: sev("HIGH")})
	ev.poll(t, t0.Add(90*time.Minute))
	versions(t, map[string]string{
		"next": "fixed in 15.2.3 and 14.2.30",
		"web":  "next: fixed in 15.2.3 and 14.2.30; react: fixed in 19.0.1",
	})
	if n := len(ev.items(t)); n != 2 {
		t.Errorf("stored %d items, want one per technology", n)
	}
}

// A record that affects watched packages in two ecosystems names each
// package in the versions text, whichever ecosystem's pass comes last.
func TestOSVVersionsAcrossEcosystems(t *testing.T) {
	ev := newEnv(t)
	tech := Technology{ID: "proto", Name: "Protobuf", Packages: []string{"pypi:protobuf", "npm:protobufjs"}}
	js, py := Package{Ecosystem: "npm", Name: "protobufjs"}, Package{Ecosystem: "PyPI", Name: "protobuf"}
	v := OSVVuln{
		Entry:    core.Entry{GUID: "GHSA-1", Title: "Prototype pollution", Keys: []string{"GHSA-1"}, Published: t0},
		Packages: []Package{js, py},
		Versions: map[Package]string{js: "fixed in 7.2.5", py: "fixed in 4.25.8"},
	}
	ev.Load = func() (engine.Plan, error) {
		plan := Plan(nil, []Technology{tech})
		plan.Pollers = []engine.Poller{pollFunc(func(r *engine.Run) error {
			for _, pkg := range []Package{py, js} { // one pass per ecosystem, like osvPoller
				watched := map[Package]*watchedPackage{pkg: {baseline: t0.Add(-time.Hour), techs: []Technology{tech}}}
				if err := (&osvRun{Run: r}).osvRecord(v, watched); err != nil {
					return err
				}
			}
			return nil
		})}
		return plan, nil
	}
	ev.poll(t, t0)
	items := ev.items(t)
	if want := "protobufjs: fixed in 7.2.5; protobuf: fixed in 4.25.8"; len(items) != 1 || FieldsOf(items[0].Entry).Versions != want {
		t.Errorf("items = %+v, want one with versions %q", items, want)
	}
}

// pollFunc is a poller without sources.
type pollFunc func(r *engine.Run) error

func (pollFunc) Keys() (polled, others []string)               { return nil, nil }
func (f pollFunc) Poll(_ context.Context, r *engine.Run) error { return f(r) }
