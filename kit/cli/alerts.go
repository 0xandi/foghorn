package cli

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/notify"
	"github.com/0xandi/foghorn/kit/store"
)

// TimeFormat is how the CLI prints times, in local time.
const TimeFormat = "2006-01-02 15:04"

func (a *App) alertsCmd() *cobra.Command {
	var since, level, subject string
	var limit int
	cmd := &cobra.Command{
		Use:     "alerts",
		Short:   "List recent alerts and digest items with their ids",
		Example: a.example("  foghorn alerts\n  foghorn alerts --since 30d --level alert"),
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			from, err := core.ParseSince(since, time.Now())
			if err != nil {
				return err
			}
			minLevel, err := core.ParseLevel(level)
			if err != nil {
				return err
			}
			if limit < 0 {
				return errors.New("--limit must be 0 (no limit) or more")
			}
			_, st, err := a.OpenStore()
			if err != nil {
				return err
			}
			defer st.Close()
			items, err := st.Items(store.ItemFilter{Since: from, MinLevel: minLevel, SubjectID: subject, Limit: limit})
			if err != nil {
				return err
			}
			if len(items) == 0 {
				fmt.Fprintf(a.Out, "Nothing since %s.\n", from.Format(TimeFormat))
				return nil
			}
			tw := tabwriter.NewWriter(a.Out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tLEVEL\tSEEN\t"+strings.ToUpper(a.SubjectWord())+"\tMARK\tTITLE\tLINK")
			for _, it := range items {
				mark := it.Verdict
				if mark == "" {
					mark = "-"
				}
				fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%s\t%s\t%s\n", it.ID, it.Level, it.SeenAt.Local().Format(TimeFormat),
					it.SubjectID, mark, notify.Clip(it.Title, 80), Link(it.URL))
			}
			return tw.Flush()
		},
	}
	cmd.Flags().StringVar(&since, "since", "7d", "show items seen since `time`: 7d, 24h, 2026-10-01 or RFC 3339")
	cmd.Flags().StringVar(&level, "level", "digest", "lowest `level` to show: alert, digest (alerts too) or drop (everything)")
	cmd.Flags().StringVar(&subject, a.SubjectParam(), "", "only this "+a.SubjectWord()+" `id`")
	cmd.Flags().IntVar(&limit, "limit", 50, "show at most `n` items, newest first; 0 means no limit")
	return cmd
}

func (a *App) markCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "mark <id> relevant|irrelevant",
		Short: "Record whether an alert was useful",
		Long: `Mark records your verdict on an item (ids come from "` + a.Command + ` alerts"). The
verdicts measure noise and will train a noise filter later.`,
		Example:   a.example("  foghorn mark 42 irrelevant"),
		Args:      cobra.ExactArgs(2),
		ValidArgs: []string{core.VerdictRelevant, core.VerdictIrrelevant},
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return fmt.Errorf("%q is not an item id (see %s alerts)", args[0], a.Command)
			}
			verdict := args[1]
			if verdict != core.VerdictRelevant && verdict != core.VerdictIrrelevant {
				return fmt.Errorf("verdict %q: want relevant or irrelevant", verdict)
			}
			_, st, err := a.OpenStore()
			if err != nil {
				return err
			}
			defer st.Close()
			it, err := st.Item(id)
			if errors.Is(err, store.ErrNotFound) {
				return fmt.Errorf("no item with id %d (see %s alerts)", id, a.Command)
			} else if err != nil {
				return err
			}
			if err := st.SetVerdict(id, verdict); err != nil {
				return err
			}
			fmt.Fprintf(a.Out, "Marked %d %s: %s\n", id, verdict, notify.Clip(it.Title, 100))
			return nil
		},
	}
}

func (a *App) sourcesCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "sources",
		Short: "Show the health of every watched source",
		Long: `Sources lists every source the current watch list polls with its last
success, consecutive failures and last error.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, st, err := a.OpenStore()
			if err != nil {
				return err
			}
			defer st.Close()
			plan, skipped, err := a.Watch(c.Path)
			if err != nil {
				return err
			}
			for _, err := range skipped {
				fmt.Fprintln(os.Stderr, "skipping:", err)
			}
			now := time.Now()
			tw := tabwriter.NewWriter(a.Out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "SOURCE\tLAST SUCCESS\tFAILURES\tLAST ERROR")
			for _, key := range engine.PolledSources(plan.Pollers) {
				s, err := st.SourceState(key)
				if err != nil {
					return err
				}
				last := "never"
				if !s.LastSuccess.IsZero() {
					last = s.LastSuccess.Local().Format(TimeFormat)
				}
				msg := notify.Clip(s.LastError, 100)
				if s.SkipUntil.After(now) {
					msg += " (paused until " + s.SkipUntil.Local().Format(TimeFormat) + ")"
				}
				fmt.Fprintf(tw, "%s\t%s\t%d\t%s\n", key, last, s.Failures, msg)
			}
			return tw.Flush()
		},
	}
}
