package cli

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/0xandi/foghorn/kit/config"
	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/mcpserver"
	"github.com/0xandi/foghorn/kit/notify"
	"github.com/0xandi/foghorn/kit/store"
	"github.com/0xandi/foghorn/kit/web"
)

func (a *App) serveCmd() *cobra.Command {
	var hub web.Hub
	cmd := &cobra.Command{
		Use:   "serve",
		Short: "Poll on a schedule, send alerts and the daily digest, serve the web page",
		Long: `Serve polls the watched ` + a.SubjectsWord() + ` every "interval" (default 30m), sends
alerts at once and the digest daily at "digest_at", and serves the web page
on "web.listen" unless it is "off". The digest goes out even when nothing is
new, so a missing digest means ` + a.Name + ` or its channel is down; a failed
digest is tried again after every poll. After every poll it requests
"ping_url", if set.

Watch-list edits apply at the next poll. Changes to notify, interval,
digest_at, ping_url or web need a restart. Stop with Ctrl-C or SIGTERM.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return a.serve(cmd.Context(), hub) },
	}
	// How foghorn-hub starts a product (kit/hub).
	cmd.Flags().StringVar(&hub.Socket, "hub-socket", "", "serve the page on this Unix socket, without a login, for foghorn-hub")
	cmd.Flags().StringVar(&hub.Path, "hub-path", "", "where foghorn-hub shows the page")
	cmd.Flags().BoolVar(&hub.Many, "hub-many", false, "foghorn-hub has other products too")
	for _, name := range []string{"hub-socket", "hub-path", "hub-many"} {
		cmd.Flags().MarkHidden(name)
	}
	return cmd
}

func (a *App) serve(ctx context.Context, hub web.Hub) error {
	c, st, err := a.OpenStore()
	if err != nil {
		return err
	}
	defer st.Close()
	sender, err := a.newSender(c) // also expands web.token
	if err != nil {
		return err
	}
	log := slog.Default()
	eng := &engine.Engine{Store: st, Client: a.Client, Notify: sender, Merge: a.Merge, Load: a.Pollers(log), Log: log, Flavour: a.flavour()}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	webDone := make(chan error, 1)
	if a.Web == nil || c.Web.Listen == "off" && hub.Socket == "" {
		webDone <- nil
	} else {
		srv := a.Web(c.Path, st)
		srv.Listen, srv.Token, srv.Log = c.Web.Listen, c.Web.Token, log
		srv.Hub, srv.About = hub, a.Short
		if srv.Flavour == nil {
			srv.Flavour = a.flavour()
		}
		load := a.Pollers(slog.New(slog.DiscardHandler)) // the page asks often; serve logs skipped entries
		srv.Describe = func() ([]core.SourceInfo, error) {
			plan, err := load()
			if err != nil && !errors.Is(err, engine.ErrWatchListIncomplete) {
				return nil, err
			}
			return engine.Describe(plan.Pollers, srv.SourceName), nil
		}
		srv.ReadNow, srv.Client, srv.Interval, srv.Now = eng.ReadNow, a.Client, c.Interval, nil
		ln, err := srv.Bind() // before the first poll, so a bad setting stops serve at once
		if err != nil {
			return err
		}
		go func() {
			err := srv.Serve(ctx, ln)
			if err != nil {
				cancel() // no page, no serve: the user asked for both
			}
			webDone <- err
		}()
	}
	log.Info(a.Command+" started", "version", a.Version, "config", c.Path, "interval", c.Interval, "digest_at", c.DigestAt)
	err = eng.Serve(ctx, c.Interval, c.DigestAt, c.PingURL)
	cancel()
	if err := errors.Join(err, <-webDone); err != nil {
		return err
	}
	log.Info(a.Command + " stopped")
	return nil
}

func (a *App) pollCmd() *cobra.Command {
	var since string
	var dryRun bool
	cmd := &cobra.Command{
		Use:   "poll",
		Short: "Run one poll cycle",
		Long: `Poll fetches every source of the watched ` + a.SubjectsWord() + ` once, stores what is
new and sends alerts. It does not send the digest; serve does that. It
requests "ping_url", if set, when the poll worked.

The first poll of a source only records what exists and sends nothing.
--since changes that first poll: entries published since then count as new.
It has no effect on sources that were polled before.

Only one poll runs on a database at a time: while serve is polling, poll
stops with an error, and you can try again a minute later.

--dry-run uses a throwaway in-memory database, so every source is new, and
prints the alert cards and then the digest to stdout instead of sending
them. Without --since a dry run therefore records everything and prints
only the digest's health summary.`,
		Example: a.example(`  foghorn poll --since 7d --dry-run           what would the last 7 days have produced?
  foghorn poll --since 2026-10-01 --dry-run
  foghorn poll                                one real cycle, as serve runs it`),
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return a.poll(cmd.Context(), since, dryRun) },
	}
	cmd.Flags().StringVar(&since, "since", "", "on a source's first poll, treat entries published since `time` as new: 7d, 24h, 2026-10-01 or RFC 3339")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "print cards and the digest instead of sending them; use an in-memory database")
	return cmd
}

func (a *App) poll(ctx context.Context, since string, dryRun bool) error {
	c, err := a.Settings()
	if err != nil {
		return err
	}
	var from time.Time
	if since != "" {
		if from, err = core.ParseSince(since, time.Now()); err != nil {
			return err
		}
	}
	log := slog.Default()
	eng := &engine.Engine{Client: a.Client, Merge: a.Merge, Load: a.Pollers(log), Since: from, Log: log, Flavour: a.flavour()}

	if dryRun {
		if from.IsZero() {
			fmt.Fprintln(os.Stderr, "Dry run without --since: every source is polled for the first time, which only records what exists. No alerts will be printed. Try --since 7d.")
		}
		st, err := store.Open(":memory:")
		if err != nil {
			return err
		}
		defer st.Close()
		if err := copySearches(st, c.DatabasePath()); err != nil {
			return err
		}
		eng.Store, eng.Notify = st, notify.Printer{W: a.Out, Format: a.format()}
		if err := eng.Poll(ctx); err != nil {
			return err
		}
		return eng.SendDigest(ctx) // prints what the next digest would hold
	}

	sender, err := a.newSender(c)
	if err != nil {
		return err
	}
	st, err := store.Open(c.DatabasePath())
	if err != nil {
		return err
	}
	defer st.Close()
	eng.Store, eng.Notify = st, sender
	err = eng.Poll(ctx)
	if errors.Is(err, engine.ErrPollRunning) {
		return fmt.Errorf("%w (probably %s serve's): try again in a minute", err, a.Command)
	}
	if err == nil {
		eng.Ping(ctx, c.PingURL)
	}
	return err
}

// copySearches copies the user's searches of the database at path to st, for
// a dry run. The managed ones come with the poll's plan.
func copySearches(st *store.Store, path string) error {
	list, err := store.ReadSearches(path)
	if err != nil {
		return err
	}
	for _, sr := range list {
		if sr.Managed != "" {
			continue
		}
		sr.ID = 0
		if err := st.SaveSearch(&sr, time.Now()); err != nil {
			return err
		}
	}
	return nil
}

// newSender expands ${VAR} in the notify URLs, ping_url and web.token, which
// only the commands that send need, and builds the sender. It warns when there is
// nowhere to send to.
func (a *App) newSender(c *config.Settings) (*notify.Sender, error) {
	if err := c.ExpandEnv(); err != nil {
		return nil, err
	}
	if len(c.Notify.Alert)+len(c.Notify.Digest) == 0 {
		slog.Warn("no notify URLs in the config: alerts are only stored and shown by " + a.Command + " alerts and the web page")
	}
	return notify.NewSender(c.Notify.Alert, c.Notify.Digest, a.UserAgent(), a.format())
}

func (a *App) testNotifyCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "test-notify",
		Short: "Send a test message to every alert and digest URL",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.Settings()
			if err != nil {
				return err
			}
			n := len(c.Notify.Alert) + len(c.Notify.Digest)
			if n == 0 {
				return fmt.Errorf("no notify URLs in %s: add some under notify.alert or notify.digest", c.Path)
			}
			sender, err := a.newSender(c)
			if err != nil {
				return err
			}
			if err := sender.Test(cmd.Context()); err != nil {
				return err
			}
			fmt.Fprintf(a.Out, "Sent a test message to %s.\n", Count(n, "URL", "URLs"))
			return nil
		},
	}
}

func (a *App) mcpCmd() *cobra.Command {
	short := "Serve items and searches to an AI agent over MCP (stdio)"
	if a.MCPReadOnly {
		short = "Serve alerts to an AI agent over MCP (stdio, read-only)"
	}
	return &cobra.Command{
		Use:   "mcp",
		Short: short,
		Long:  a.mcpLong(),
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, st, err := a.OpenStore()
			if err != nil {
				return err
			}
			defer st.Close()
			return mcpserver.Serve(cmd.Context(), a.mcpServer(c.Path, st))
		},
	}
}
