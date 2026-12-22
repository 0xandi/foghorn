package security

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
)

// osvWorkers bounds concurrent OSV record downloads.
const osvWorkers = 8

// stuckAfter is how long an ecosystem may fail on one record before that
// record is skipped.
const stuckAfter = 24 * time.Hour

// watchedPackage is an OSV package that one or more technologies watch.
type watchedPackage struct {
	baseline time.Time // records published before this are old news
	techs    []Technology
}

// osvPoller polls the OSV bucket once for every ecosystem a watched package
// uses. It keeps one state per ecosystem ("osv:<Ecosystem>", Cursor = RFC 3339
// Modified of the newest row processed) and one per watched package
// ("osv:<pkg.String()>", BaselineAt only). The first poll of an ecosystem
// starts at Since if set, else at the newest change. Every changed record is
// fetched; withdrawn ones are skipped. A record becomes an item of every
// technology watching a package it lists, if it was published at or after
// that package's BaselineAt (a new package's is now, or Since).
type osvPoller struct {
	client *Client
	techs  []Technology
}

func (p *osvPoller) Keys() (polled, others []string) {
	for _, t := range p.techs {
		for _, s := range t.Packages {
			if pkg, err := ParsePackage(s); err == nil {
				polled = append(polled, "osv:"+pkg.Ecosystem)
				others = append(others, "osv:"+pkg.String())
			}
		}
	}
	return polled, others
}

func (p *osvPoller) Describe() []core.SourceInfo {
	var out []core.SourceInfo
	for _, key := range engine.PolledSources([]engine.Poller{p}) {
		out = append(out, sourceInfo(key, "Advisories for the packages you watch"))
	}
	return out
}

func (p *osvPoller) Poll(ctx context.Context, run *engine.Run) error {
	o := &osvRun{Run: run, client: p.client}
	defer func() { run.Note("osv_records", o.records) }()
	return o.poll(ctx, p.techs)
}

// osvRun is one poll of osvPoller.
type osvRun struct {
	*engine.Run
	client  *Client
	records int // changed records, for the log
}

func (p *osvRun) poll(ctx context.Context, techs []Technology) error {
	watched := map[string]map[Package]*watchedPackage{} // ecosystem -> package
	for _, t := range techs {
		for _, s := range t.Packages {
			pkg, err := ParsePackage(s)
			if err != nil {
				p.Log.Warn("skipping package", "technology", t.ID, "error", err)
				continue
			}
			if watched[pkg.Ecosystem] == nil {
				watched[pkg.Ecosystem] = map[Package]*watchedPackage{}
			}
			w := watched[pkg.Ecosystem][pkg]
			if w == nil {
				base, err := p.packageBaseline(pkg)
				if err != nil {
					return err
				}
				w = &watchedPackage{baseline: base}
				watched[pkg.Ecosystem][pkg] = w
			}
			w.techs = append(w.techs, t)
		}
	}
	for _, eco := range slices.Sorted(maps.Keys(watched)) {
		if err := p.osvEcosystem(ctx, eco, watched[eco]); err != nil {
			return err
		}
	}
	return nil
}

// packageBaseline returns when pkg started being watched. The first time it
// records now, or Since when set.
func (p *osvRun) packageBaseline(pkg Package) (time.Time, error) {
	st, err := p.Store.SourceState("osv:" + pkg.String())
	if err != nil || !st.BaselineAt.IsZero() {
		return st.BaselineAt, err
	}
	st.BaselineAt = p.Since
	if st.BaselineAt.IsZero() {
		st.BaselineAt = p.Now
	}
	return st.BaselineAt, p.Store.SaveSourceState(st)
}

// osvEcosystem reads the ecosystem's changes since its cursor, downloads
// the changed records and stores items for watched packages. The cursor
// only moves past records that were processed, so a failed download is
// tried again next poll.
func (p *osvRun) osvEcosystem(ctx context.Context, eco string, watched map[Package]*watchedPackage) error {
	key := "osv:" + eco
	st, ok, err := p.State(key)
	if err != nil || !ok {
		return err
	}
	cursor, err := p.osvCursor(ctx, eco, st)
	if err != nil {
		return p.Fail(ctx, st, err)
	}
	changes, err := p.client.OSVChanges(ctx, eco, cursor)
	if err != nil {
		return p.Fail(ctx, st, err)
	}
	slices.Reverse(changes) // oldest first, so the cursor can follow
	p.records += len(changes)
	stuck, err := p.Store.Meta(stuckKey(eco))
	if err != nil {
		return err
	}
	var fetchErr error
	for i, r := range fetchOSV(ctx, p.client, eco, changes) {
		if r.err != nil {
			id := changes[i].ID
			since, ok := stuckSince(stuck, id)
			if !ok {
				since = p.Now
				if err := p.Store.SetMeta(stuckKey(eco), id+" "+p.Now.UTC().Format(time.RFC3339Nano)); err != nil {
					return err
				}
			}
			if p.Now.Sub(since) <= stuckAfter {
				fetchErr = fmt.Errorf("record %s: %w", id, r.err)
				break
			}
			p.Log.Warn("skipping an OSV record that failed to download for a day", "ecosystem", eco, "record", changes[i].ID, "error", r.err)
		} else if err := p.osvRecord(r.vuln, watched); err != nil {
			return err
		}
		// Rows can share a Modified time: pass it only when all are done.
		if i == len(changes)-1 || changes[i+1].Modified.After(changes[i].Modified) {
			cursor = changes[i].Modified
		}
	}
	st.Cursor = cursor.UTC().Format(time.RFC3339Nano)
	if fetchErr != nil {
		return p.Fail(ctx, st, fetchErr)
	}
	if stuck != "" {
		if err := p.Store.SetMeta(stuckKey(eco), ""); err != nil { // past the record
			return err
		}
	}
	p.Succeed(&st)
	return p.Store.SaveSourceState(st)
}

// stuckKey is the meta key holding "<record id> <time>": the record an
// ecosystem's poll stopped on and when that record first failed. Other
// errors in between (the change list failing, say) do not reset it.
func stuckKey(eco string) string { return "osv-stuck:" + eco }

// stuckSince returns when record id first failed, from the stuckKey value
// stuck. A record failing for more than stuckAfter is skipped, so one record
// that never downloads (a 404, say) cannot stop the ecosystem for good.
func stuckSince(stuck, id string) (time.Time, bool) {
	got, at, ok := strings.Cut(stuck, " ")
	if !ok || got != id {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, at)
	return t, err == nil
}

// osvCursor returns where to continue reading an ecosystem's changes. The
// first poll starts at Since, or else at the newest change, so nothing that
// happened before counts.
func (p *osvRun) osvCursor(ctx context.Context, eco string, st core.SourceState) (time.Time, error) {
	if st.Cursor != "" {
		return time.Parse(time.RFC3339Nano, st.Cursor)
	}
	if !p.Since.IsZero() {
		return p.Since, nil
	}
	latest, err := p.client.OSVLatest(ctx, eco)
	return latest.Modified, err
}

// osvRecord stores the record as an item for every technology watching a
// package it affects, unless it is withdrawn or was published before that
// package's baseline. A record whose CVE is already in KEV is marked so.
// The item's Versions covers all the technology's packages the record
// affects, in every ecosystem, so each ecosystem's pass writes the same
// text into the merged item.
func (p *osvRun) osvRecord(v OSVVuln, watched map[Package]*watchedPackage) error {
	if v.Withdrawn {
		return nil
	}
	f := FieldsOf(v.Entry)
	for _, k := range v.Entry.Keys {
		inKEV, err := p.Store.Seen(kevKey, k)
		if err != nil {
			return err
		}
		f.KEV = f.KEV || inKEV
	}
	v.Entry.SetExtra(f)
	level, reason := VulnLevel(v.Entry)
	for _, pkg := range v.Packages {
		w := watched[pkg]
		if w == nil || v.Entry.Published.Before(w.baseline) {
			continue
		}
		for _, t := range w.techs {
			en := v.Entry
			f.Versions = v.VersionsFor(affected(t, v.Packages))
			en.SetExtra(f)
			if err := p.Save(p.Store, "osv:"+pkg.String(), t.Subject(), en, level, reason); err != nil {
				return err
			}
		}
	}
	return nil
}

// osvResult is one downloaded record.
type osvResult struct {
	vuln OSVVuln
	err  error
}

// fetchOSV downloads the records of changes, osvWorkers at a time, and
// returns the results in the order of changes.
func fetchOSV(ctx context.Context, c *Client, eco string, changes []OSVChange) []osvResult {
	results := make([]osvResult, len(changes))
	sem := make(chan struct{}, osvWorkers)
	var wg sync.WaitGroup
	for i, ch := range changes {
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			results[i].vuln, results[i].err = c.OSVVuln(ctx, eco, ch.ID)
		})
	}
	wg.Wait()
	return results
}

// affected returns the packages of pkgs that t watches, in the order of
// pkgs.
func affected(t Technology, pkgs []Package) []Package {
	var out []Package
	for _, pkg := range pkgs {
		watches := slices.ContainsFunc(t.Packages, func(s string) bool {
			p, err := ParsePackage(s)
			return err == nil && p == pkg
		})
		if watches && !slices.Contains(out, pkg) {
			out = append(out, pkg)
		}
	}
	return out
}
