// Package cli holds the commands every app has: serve, poll, alerts, mark,
// sources, test-notify, mcp, import and version. An app describes itself with App and
// adds its own commands to Root.
package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"
	"unicode"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/0xandi/foghorn/kit/config"
	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/notify"
	"github.com/0xandi/foghorn/kit/sources"
	"github.com/0xandi/foghorn/kit/store"
	"github.com/0xandi/foghorn/kit/web"
)

// App is an app: who it is, what it polls and how it words things. The funcs
// get the path of the config file and read it afresh, so edits apply without
// a restart.
type App struct {
	core.App
	Short, Long string // help of the root command

	Out        io.Writer // command output; logs and hints go to stderr
	ConfigPath string    // set by the flag --config
	Client     *sources.Client
	Format     notify.Format                                     // its App is set to App
	Merge      func(it *core.Item, en core.Entry) (again string) // engine.Engine.Merge; may be nil

	// Load reads and checks the config file (config.Load).
	Load func(path string) (*config.Settings, error)
	// Watch returns the pollers for what is watched with the searches the app
	// manages itself (engine.Plan), and an error for every entry of the watch
	// list that it had to leave out. Those are logged and skipped, so one typo
	// does not stop the other sources from being polled.
	Watch func(path string) (plan engine.Plan, skipped []error, err error)
	// CheckPoll, if set, runs before every poll and can refuse it. That the
	// config file is private when a watched feed runs a command is checked
	// anyway (config.Settings.CheckExecPermissions).
	CheckPoll func(path string) error
	// Web returns the web interface; serve sets its Listen, Token and Log.
	// Nil: the app has none.
	Web func(path string, st *store.Store) *web.Server
	// MCP returns the MCP server. Nil: the app has no command mcp.
	MCP func(path string, st *store.Store) *mcp.Server
	// MCPReadOnly leaves out the tools that change verdicts, favourites and
	// searches.
	MCPReadOnly bool
	// Flavour words and describes the app's items (core.Flavour); nil = one
	// without kinds, facts and roles.
	Flavour *core.Flavour
	// Packs are the built-in packs (kit/pack), one <name>.yaml each. Nil: the
	// app has no command import.
	Packs fs.FS

	hasInit bool // the app has a command init
}

// flavour is Flavour, or an empty one.
func (a *App) flavour() *core.Flavour {
	if a.Flavour == nil {
		a.Flavour = &core.Flavour{}
	}
	return a.Flavour
}

// Main runs the command line and ends the process: with status 1 and the
// error on stderr if the command failed. Ctrl-C and SIGTERM cancel the
// command's context.
func Main(root *cobra.Command) {
	slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		stop() // a second Ctrl-C ends the process at once
	}()
	err := root.ExecuteContext(ctx)
	stop()
	if err != nil {
		fmt.Fprintln(os.Stderr, root.Name()+":", err)
		os.Exit(1)
	}
}

// Root returns the root command with the shared commands and cmds.
func (a *App) Root(cmds ...*cobra.Command) *cobra.Command {
	root := &cobra.Command{
		Use: a.Command, Short: a.Short, Long: a.Long,
		Version:       a.Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.SetOut(a.Out)
	root.SetVersionTemplate(a.Command + " {{.Version}}\n")
	root.CompletionOptions.HiddenDefaultCmd = true

	root.PersistentFlags().StringVar(&a.ConfigPath, "config", a.defaultConfig(), "config `file`; $"+configEnv(a.BaseName())+" sets the default")

	root.AddCommand(a.serveCmd(), a.pollCmd(), a.alertsCmd(), a.markCmd(), a.sourcesCmd(), a.testNotifyCmd(), a.versionCmd())
	if a.MCP != nil {
		root.AddCommand(a.mcpCmd())
	}
	if a.Packs != nil {
		root.AddCommand(a.importCmd())
	}
	root.AddCommand(cmds...)
	a.hasInit = slices.ContainsFunc(cmds, func(c *cobra.Command) bool { return c.Name() == "init" })
	return root
}

// configEnv is the environment variable that names the config file.
func configEnv(base string) string {
	return strings.ToUpper(strings.ReplaceAll(base, "-", "_")) + "_CONFIG"
}

// defaultConfig is the config file without --config: what the environment
// names, else the first of <Base>.yaml and <OldBase>.yaml that exists, else
// <Base>.yaml.
func (a *App) defaultConfig() string {
	names := []string{a.BaseName()}
	if a.OldBase != "" {
		names = append(names, a.OldBase)
	}
	for _, name := range names {
		if v := os.Getenv(configEnv(name)); v != "" {
			return v
		}
	}
	for _, name := range names {
		if _, err := os.Stat(name + ".yaml"); err == nil {
			return name + ".yaml"
		}
	}
	return a.ConfigFile()
}

func (a *App) versionCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version",
		Args:  cobra.NoArgs,
		Run:   func(*cobra.Command, []string) { fmt.Fprintln(a.Out, a.Command, a.Version) },
	}
}

// Settings loads the config file.
func (a *App) Settings() (*config.Settings, error) {
	s, err := a.Load(a.ConfigPath)
	return s, a.ConfigError(err)
}

// ConfigError adds a hint to err when it says that the config file itself,
// not another file it names, does not exist.
func (a *App) ConfigError(err error) error {
	if pe, ok := errors.AsType[*fs.PathError](err); ok && pe.Path == a.ConfigPath && errors.Is(pe, fs.ErrNotExist) {
		if !a.hasInit {
			return fmt.Errorf("no config file at %s: write one, or pass --config", a.ConfigPath)
		}
		return fmt.Errorf("no config file at %s: run \"%s init\" first, or pass --config", a.ConfigPath, a.Command)
	}
	return err
}

// OpenStore loads the config, opens its database and runs the flavour's
// upgrade of older items when it is due (engine.Upgrade).
func (a *App) OpenStore() (*config.Settings, *store.Store, error) {
	c, err := a.Settings()
	if err != nil {
		return nil, nil, err
	}
	st, err := store.Open(c.DatabasePath())
	if err != nil {
		return nil, nil, fmt.Errorf("open database %s: %w", c.DatabasePath(), err)
	}
	if err := engine.Upgrade(st, a.flavour(), time.Now()); err != nil {
		st.Close()
		return nil, nil, fmt.Errorf("upgrade database %s: %w", c.DatabasePath(), err)
	}
	return c, st, nil
}

// Pollers returns the engine's Load function. It is the one way serve and
// poll get sources, so it refuses a file with command sources that other
// users can change.
func (a *App) Pollers(log *slog.Logger) func() (engine.Plan, error) {
	return func() (engine.Plan, error) {
		var none engine.Plan
		c, err := a.Settings()
		if err != nil {
			return none, err
		}
		if a.CheckPoll != nil {
			if err := a.CheckPoll(c.Path); err != nil {
				return none, err
			}
		}
		plan, skipped, err := a.Watch(c.Path)
		if err != nil {
			return none, err
		}
		for _, p := range plan.Pollers {
			if f, ok := p.(*engine.Feeds); ok {
				for _, sub := range f.Subjects {
					if err := c.CheckExecPermissions(sub.Sources...); err != nil {
						return none, err
					}
				}
			}
		}
		for _, err := range skipped {
			log.Warn("skipping watch-list entry", "error", err)
		}
		if len(skipped) > 0 {
			return plan, engine.ErrWatchListIncomplete // poll the rest, forget nothing
		}
		return plan, nil
	}
}

func (a *App) format() notify.Format {
	f := a.Format
	f.App = a.App
	f.Results = cmp.Or(f.Results, a.flavour().Results)
	return f
}

// example puts the app's command into an example written for foghorn.
func (a *App) example(s string) string { return strings.ReplaceAll(s, "foghorn", a.Command) }

// Count returns n with the word for one or many: "1 feed", "2 feeds".
func Count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// Link drops whitespace and control characters from an untrusted URL so it
// prints as one harmless token.
func Link(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
}
