package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/0xandi/foghorn/internal/security"
	"github.com/0xandi/foghorn/internal/security/config"
	"github.com/0xandi/foghorn/kit/cli"
	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/registry"
)

func (a *app) initCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "init",
		Short: "Write a commented starter foghorn.yaml (never overwrites)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := config.Init(a.ConfigPath); err != nil {
				return err
			}
			flag := ""
			if cmd.Flags().Changed("config") {
				flag = " --config " + a.ConfigPath
			}
			fmt.Fprintf(a.Out, a.hint(`Wrote %s. Next:
  1. Edit it: pick what to watch ("foghorn registry list") and where to send alerts.
  2. foghorn poll%s --since 7d --dry-run   shows what the last 7 days would have produced
  3. foghorn test-notify%s                 checks your notification URLs
  4. foghorn serve%s                       polls every 30 min and serves the web page
`), a.ConfigPath, flag, flag, flag)
			return nil
		},
	}
}

func (a *app) watchCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Add, remove or list watched technologies",
	}
	cmd.AddCommand(a.watchAddCmd(), a.watchRemoveCmd(), a.watchListCmd())
	return cmd
}

func (a *app) watchAddCmd() *cobra.Command {
	var name, feed string
	var match []string
	cmd := &cobra.Command{
		Use:   "add <id>...",
		Short: "Watch registry entries, shorthands, or your own feed",
		Long: `Add ids to the watch list in foghorn.yaml. An id is a registry entry
("foghorn registry list"), one of your own technologies, or a shorthand:

  npm:next  pypi:django  go:<module>  cargo:  maven:  nuget:  composer:  gem:
                                     packages, matched against OSV.dev
  vendor:Fortinet  vendor:Fortinet/FortiOS
                                     a vendor or product in CISA KEV

With --feed, add your own technology with one RSS or Atom feed instead:
give one new id, a --name, and the words an item must contain (--match).`,
		Example: `  foghorn watch add railway npm:next vendor:Fortinet
  foghorn watch add acme --name "Acme Cloud" --feed https://acme.example/blog/feed.xml --match security,incident,breach`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, ids []string) error {
			if feed != "" {
				if len(ids) != 1 {
					return errors.New("--feed adds one technology: give exactly one new id")
				}
				return a.addFeed(ids[0], name, feed, match)
			}
			if name != "" || len(match) > 0 {
				return errors.New("--name and --match only go with --feed")
			}
			return a.watchAdd(cmd.Context(), ids)
		},
	}
	cmd.Flags().StringVar(&feed, "feed", "", "add your own technology with this RSS or Atom feed `url`")
	cmd.Flags().StringVar(&name, "name", "", "display name of your own technology (with --feed; default: the id)")
	cmd.Flags().StringSliceVar(&match, "match", nil, "comma-separated `words`; an item counts only if it contains one (with --feed; none: every item counts)")
	return cmd
}

// watchAdd checks every id first, so a typo adds nothing, then stores each
// in its canonical form ("NPM:Next" becomes "npm:next"). Added vendor:X
// shorthands are checked against the CISA KEV catalogue (printKEVNotes).
func (a *app) watchAdd(ctx context.Context, ids []string) error {
	c, err := a.config()
	if err != nil {
		return err
	}
	var add []security.Technology
	var errs []error
	for _, id := range ids {
		techs, rerrs := registry.Resolve([]string{id}, c.Technologies)
		if len(techs) != 1 {
			errs = append(errs, rerrs...)
			continue
		}
		t := techs[0]
		if slices.Contains(c.Watch, t.ID) || slices.ContainsFunc(add, func(o security.Technology) bool { return o.ID == t.ID }) {
			fmt.Fprintf(a.Out, "Already watching %s (%s).\n", t.Name, t.ID)
			continue
		}
		add = append(add, t)
	}
	if len(errs) > 0 {
		return errors.Join(errs...)
	}
	if len(add) == 0 {
		return nil
	}
	newIDs := make([]string, len(add))
	for i, t := range add {
		newIDs[i] = t.ID
	}
	if err := config.AddWatch(a.ConfigPath, newIDs...); err != nil {
		return err
	}
	for _, t := range add {
		fmt.Fprintf(a.Out, "Now watching %s (%s): %s.\n", t.Name, t.ID, describe(t))
	}
	a.printKEVNotes(ctx, add)
	return nil
}

// addFeed adds an own technology with one rss source and watches it.
func (a *app) addFeed(id, name, feed string, match []string) error {
	if _, ok := registry.Get(id); ok {
		return fmt.Errorf("%q is a registry entry: watch it with \"%s watch add %s\", or give your feed another id", id, a.Command, id)
	}
	if name == "" {
		name = id
	}
	var words []string
	for _, w := range match {
		if w = strings.TrimSpace(w); w != "" {
			words = append(words, w)
		}
	}
	t := security.Technology{ID: id, Name: name, Sources: []core.Source{{Type: "rss", URL: feed, Match: words}}}
	if err := config.AddTechnology(a.ConfigPath, t); err != nil {
		return err
	}
	fmt.Fprintf(a.Out, "Added %s (%s) and started watching it.\nSee what it would alert on: %s registry check %s\n", name, id, a.Command, id)
	return nil
}

func (a *app) watchRemoveCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "remove <id>",
		Short: "Stop watching a technology",
		Long: `Remove an id from the watch list in foghorn.yaml. The definition of your
own technology stays under "technologies", so you can watch it again later.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := config.RemoveWatch(a.ConfigPath, args[0]); err != nil {
				return err
			}
			fmt.Fprintf(a.Out, "Stopped watching %s.\n", args[0])
			return nil
		},
	}
}

func (a *app) watchListCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List watched technologies and flag unknown ids",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.config()
			if err != nil {
				return err
			}
			if len(c.Watch) == 0 {
				fmt.Fprintln(a.Out, a.hint("Nothing watched yet. Add with: foghorn watch add <id>"))
				return nil
			}
			tw := tabwriter.NewWriter(a.Out, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tNAME\tWATCHES")
			unknown := 0
			for _, id := range c.Watch {
				techs, errs := registry.Resolve([]string{id}, c.Technologies)
				if len(techs) != 1 {
					unknown++
					fmt.Fprintf(tw, "%s\tUNKNOWN\t%v\n", id, errors.Join(errs...))
					continue
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\n", id, techs[0].Name, describe(techs[0]))
			}
			tw.Flush()
			if unknown > 0 {
				fmt.Fprintf(os.Stderr, "%s not polled: fix the id or remove it with %s watch remove <id>.\n", cli.Count(unknown, "unknown id is", "unknown ids are"), a.Command)
			}
			return nil
		},
	}
}
