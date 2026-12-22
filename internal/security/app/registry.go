package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/0xandi/foghorn/internal/security"
	"github.com/0xandi/foghorn/internal/security/config"
	"github.com/0xandi/foghorn/kit/cli"
	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/notify"
	"github.com/0xandi/foghorn/registry"
)

func (a *app) registryCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "registry",
		Short: "List or check the built-in technologies",
	}
	list := &cobra.Command{
		Use:   "list",
		Short: "List the technologies built into this binary",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			techs, err := registry.All()
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(a.Out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tNAME\tWATCHES")
			for _, t := range techs {
				fmt.Fprintf(tw, "%s\t%s\t%s\n", t.ID, t.Name, describe(t))
			}
			return tw.Flush()
		},
	}
	check := &cobra.Command{
		Use:   "check [id]",
		Short: "Fetch feeds now and show what they would alert on",
		Long: `With an id, check fetches every feed of that technology (a registry entry or
one of your own) and shows its newest entries with the level their feed text
gets. Without an id, it checks every registry entry and prints one pass/fail line
per feed. The exit status is non-zero if any feed fails. Nothing is stored.
A feed whose newest post is over 180 days old gets a warning: it may have
moved. Warnings do not change the exit status.

Every KEV name must match at least one entry of the CISA KEV catalogue,
or the check fails. Without an id, check also reads the shared sources:
the KEV catalogue and the newest OSV.dev npm record. Packages are matched
against OSV.dev during polls; use "foghorn poll --since 30d --dry-run" to
see those.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 1 {
				return a.checkOne(cmd.Context(), args[0])
			}
			err := a.checkAll(cmd.Context())
			if cmd.Context().Err() != nil {
				return err
			}
			return errors.Join(err, a.checkShared(cmd.Context()))
		},
	}
	cmd.AddCommand(list, check)
	return cmd
}

// checkOne prints the newest entries of each feed of one technology and
// checks its KEV names (checkKEVNames).
func (a *app) checkOne(ctx context.Context, id string) error {
	c, err := config.Load(a.ConfigPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err // a broken foghorn.yaml, not an unknown id
	}
	var own []security.Technology
	if c != nil {
		if err := c.CheckExecPermissions(); err != nil {
			return err // checking runs exec sources too
		}
		own = c.Technologies
	}
	techs, errs := registry.Resolve([]string{id}, own)
	if len(techs) != 1 {
		return errors.Join(errs...)
	}
	t := techs[0]
	fmt.Fprintf(a.Out, "%s (%s)\n", t.Name, t.ID)
	if len(t.Packages) > 0 {
		fmt.Fprintf(a.Out, "  OSV packages: %s\n", strings.Join(t.Packages, ", "))
	}
	kevErr := a.checkKEVNames(ctx, t)
	if len(t.Sources) == 0 {
		fmt.Fprintln(a.Out, "  No feeds to check.")
		return kevErr
	}
	failed := 0
	for _, r := range engine.Check(ctx, a.Client, t.Subject(), security.Level) {
		fmt.Fprintf(a.Out, "\n%s\n", sourceName(r.Source, true))
		if len(r.Source.Match) > 0 {
			fmt.Fprintf(a.Out, "match: %s\n", strings.Join(r.Source.Match, ", "))
		}
		if r.Err != nil {
			failed++
			fmt.Fprintf(a.Out, "  FAILED: %s\n", notify.Clip(r.Err.Error(), 300)) // server text may hold escape sequences
			continue
		}
		if len(r.Entries) == 0 {
			fmt.Fprintln(a.Out, "  no entries")
		}
		if w := frozen(r, time.Now()); w != "" {
			fmt.Fprintf(a.Out, "  warning: %s\n", w)
		}
		tw := tabwriter.NewWriter(a.Out, 0, 4, 2, ' ', 0)
		for i, en := range r.Entries {
			fmt.Fprintf(tw, "  %s\t%s\t%s\n", r.Levels[i], day(en), notify.Clip(en.Title, 100))
		}
		tw.Flush()
	}
	if failed > 0 {
		return errors.Join(fmt.Errorf("%d of %s failed", failed, cli.Count(len(t.Sources), "feed", "feeds")), kevErr)
	}
	return kevErr
}

// checkAll fetches every feed of every registry entry, one line per feed.
func (a *app) checkAll(ctx context.Context) error {
	techs, err := registry.All()
	if err != nil {
		return err
	}
	failed, total := 0, 0
	for _, t := range techs {
		for _, r := range engine.Check(ctx, a.Client, t.Subject(), security.Level) {
			total++
			if r.Err != nil {
				failed++
				fmt.Fprintf(a.Out, "FAIL  %-11s %s: %s\n", t.ID, sourceName(r.Source, false), notify.Clip(r.Err.Error(), 200))
				continue
			}
			fmt.Fprintf(a.Out, "ok    %-11s %s: %s\n", t.ID, sourceName(r.Source, false), levelSummary(r))
			if w := frozen(r, time.Now()); w != "" {
				fmt.Fprintf(a.Out, "warning: %s %s: %s\n", t.ID, sourceName(r.Source, false), w)
			}
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	fmt.Fprintf(a.Out, "\n%d of %s ok.\n", total-failed, cli.Count(total, "feed", "feeds"))
	if failed > 0 {
		return fmt.Errorf("%d of %s failed", failed, cli.Count(total, "feed", "feeds"))
	}
	return nil
}

// levelSummary says how fresh a feed is and how its newest entries level.
func levelSummary(r engine.CheckResult) string {
	if len(r.Entries) == 0 {
		return "no entries"
	}
	n := map[core.Level]int{}
	for _, l := range r.Levels {
		n[l]++
	}
	return fmt.Sprintf("newest %s; newest %d: %d alert, %d digest, %d drop",
		day(r.Entries[0]), len(r.Entries), n[core.LevelAlert], n[core.LevelDigest], n[core.LevelDrop])
}

// frozen says when the newest entry of a feed was published, if that is so
// long ago that the feed may have moved (core.LooksFrozen), else "". The
// date is written as day writes it, like the "newest" date on the ok line.
func frozen(r engine.CheckResult, now time.Time) string {
	if !core.LooksFrozen(r.Newest, now) {
		return ""
	}
	return "looks frozen, newest post " + day(core.Entry{Published: r.Newest})
}

// sourceName names a feed. Exec arguments are left out because they may
// hold tokens; full shows the whole feed URL instead of host and path.
func sourceName(s core.Source, full bool) string {
	switch s.Type {
	case "exec":
		return "exec " + s.Command[0]
	case "rss":
		if u, err := url.Parse(s.URL); err == nil && !full {
			return "rss " + u.Host + u.Path
		}
	}
	return s.Type + " " + s.URL
}

// day is an entry's publication date, or "-" when the feed gives none.
func day(en core.Entry) string {
	if en.Published.IsZero() {
		return "-"
	}
	return en.Published.Local().Format("2006-01-02")
}
