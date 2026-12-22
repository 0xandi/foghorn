package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/0xandi/foghorn/internal/security"
	"github.com/0xandi/foghorn/kit/cli"
	"github.com/0xandi/foghorn/kit/notify"
	"github.com/0xandi/foghorn/registry"
)

// printKEVNotes prints a note for each KEV name of the vendor:X shorthands in
// techs: a name CISA never listed, or a vendor-only name and the products
// that would narrow it (security.KEVName.Note). A catalogue that cannot be
// downloaded is logged and skips the notes.
func (a *app) printKEVNotes(ctx context.Context, techs []security.Technology) {
	var names []string
	for _, t := range techs {
		if strings.HasPrefix(t.ID, "vendor:") {
			names = append(names, t.KEV...)
		}
	}
	if len(names) == 0 {
		return
	}
	res, err := a.client.FetchKEV(ctx, "", "")
	if err != nil {
		slog.Warn("could not check the names against the CISA KEV catalogue", "error", err)
		return
	}
	for _, note := range security.KEVNotes(res.Entries, names, time.Now()) {
		fmt.Fprintln(a.Out, notify.Clip(note, 1000))
	}
}

// checkKEVNames prints how each KEV name of t matches the CISA KEV catalogue,
// for "foghorn registry check <id>". A name that matches no entry, or a
// catalogue that cannot be read, is an error.
func (a *app) checkKEVNames(ctx context.Context, t security.Technology) error {
	if len(t.KEV) == 0 {
		return nil
	}
	res, err := a.client.FetchKEV(ctx, "", "")
	if err != nil {
		fmt.Fprintf(a.Out, "  CISA KEV:     %s: FAILED: %s\n", notify.Clip(strings.Join(t.KEV, ", "), 200), notify.Clip(err.Error(), 300))
		return fmt.Errorf("CISA KEV catalogue: %w", err)
	}
	failed := 0
	for _, name := range t.KEV {
		k := security.CheckKEVName(res.Entries, name, time.Now())
		if k.Total == 0 {
			failed++
			fmt.Fprintf(a.Out, "  CISA KEV:     %s: FAILED: %s\n", notify.Clip(name, 100), notify.Clip(k.Note(), 300))
			continue
		}
		fmt.Fprintf(a.Out, "  CISA KEV:     %s: %s\n", notify.Clip(name, 100), kevCounts(k))
		if note := k.Note(); note != "" {
			fmt.Fprintf(a.Out, "                %s\n", notify.Clip(note, 1000))
		}
	}
	if failed > 0 {
		return fmt.Errorf("%d of %s matched no CISA KEV entry", failed, cli.Count(len(t.KEV), "KEV name", "KEV names"))
	}
	return nil
}

// checkShared checks what the registry relies on besides feeds, for
// "foghorn registry check" without an id: the CISA KEV catalogue downloads
// and parses, every KEV name of every registry entry matches at least one
// of its entries, and the newest row of OSV.dev's npm change list and that
// record can be read. It prints one line per check and returns an error if
// any failed.
func (a *app) checkShared(ctx context.Context) error {
	techs, err := registry.All()
	if err != nil {
		return err
	}
	fmt.Fprintln(a.Out)
	failed, total := 0, 0
	report := func(err error, id, what, ok string) {
		total++
		if err != nil {
			failed++
			fmt.Fprintf(a.Out, "FAIL  %-11s %s: %s\n", id, what, notify.Clip(err.Error(), 300))
			return
		}
		fmt.Fprintf(a.Out, "ok    %-11s %s: %s\n", id, what, ok)
	}

	res, err := a.client.FetchKEV(ctx, "", "")
	report(err, "shared", "CISA KEV catalogue", fmt.Sprintf("%d entries", len(res.Entries)))
	if err == nil {
		now := time.Now()
		for _, t := range techs {
			for _, name := range t.KEV {
				k := security.CheckKEVName(res.Entries, name, now)
				var nameErr error
				if k.Total == 0 {
					nameErr = errors.New(k.Note())
				}
				report(nameErr, t.ID, "CISA KEV "+name, kevCounts(k))
			}
		}
	}

	newest, err := a.newestOSV(ctx, "npm")
	report(err, "shared", "OSV npm", newest)

	fmt.Fprintf(a.Out, "\n%d of %s ok.\n", total-failed, cli.Count(total, "KEV and OSV check", "KEV and OSV checks"))
	if failed > 0 {
		return fmt.Errorf("%d of %s failed", failed, cli.Count(total, "KEV and OSV check", "KEV and OSV checks"))
	}
	return nil
}

// newestOSV reads the newest row of an ecosystem's OSV.dev change list and
// the record it names, and says which record that is and when it changed.
func (a *app) newestOSV(ctx context.Context, ecosystem string) (string, error) {
	latest, err := a.client.OSVLatest(ctx, ecosystem)
	if err != nil {
		return "", err
	}
	v, err := a.client.OSVVuln(ctx, ecosystem, latest.ID)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("newest record %s, changed %s", notify.Clip(v.Entry.GUID, 100), latest.Modified.UTC().Format("2006-01-02 15:04 MST")), nil
}

// kevCounts says how many catalogue entries a KEV name matches, e.g. "12
// entries, 3 in the last year".
func kevCounts(k security.KEVName) string {
	return fmt.Sprintf("%s, %d in the last year", cli.Count(k.Total, "entry", "entries"), k.LastYear)
}
