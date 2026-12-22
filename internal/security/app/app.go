// Package app is Foghorn Security's command line: the commands every product
// has (kit/cli), and init, watch and registry.
package app

import (
	"io"
	"os"
	"runtime/debug"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/spf13/cobra"

	"github.com/0xandi/foghorn/internal/security"
	"github.com/0xandi/foghorn/internal/security/config"
	"github.com/0xandi/foghorn/internal/security/mcpserver"
	"github.com/0xandi/foghorn/internal/security/web"
	"github.com/0xandi/foghorn/kit/cli"
	kitconfig "github.com/0xandi/foghorn/kit/config"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/store"
	kitweb "github.com/0xandi/foghorn/kit/web"
	"github.com/0xandi/foghorn/registry"
)

// Main runs the program under the name command, the binary's. version is
// what the release build set, or "dev".
func Main(version, command string) {
	security.App.Version, security.App.Command = buildVersion(version), command
	cli.Main(newApp(os.Stdout, security.NewClient(security.App.Version)).root())
}

// app holds what every command shares.
type app struct {
	cli.App
	client *security.Client // fetches feeds, OSV and KEV
}

func newApp(out io.Writer, client *security.Client) *app {
	a := &app{client: client}
	a.App = cli.App{
		App:   security.App,
		Short: "Tells you when a technology you depend on has a security problem",
		Long: `Foghorn watches the technologies you depend on through the vendors' own
feeds, OSV.dev package advisories and the CISA Known Exploited
Vulnerabilities catalogue, and tells you in one short format when one of
them has a security problem: alerts at once, everything else in a daily
digest.

Get started:
  foghorn init                        write a commented foghorn.yaml
  foghorn poll --since 7d --dry-run   see what the last 7 days would have produced
  foghorn serve                       poll every 30 min and serve the web page`,
		Out: out, Client: client.Client, Format: security.Format, Merge: security.Merge,
		Flavour: security.Flavour, MCPReadOnly: true,
		Load: func(path string) (*kitconfig.Settings, error) {
			c, err := config.Load(path)
			if err != nil {
				return nil, err
			}
			return &c.Settings, nil
		},
		Watch: func(path string) (engine.Plan, []error, error) {
			c, err := config.Load(path)
			if err != nil {
				return engine.Plan{}, nil, err
			}
			techs, errs := registry.Resolve(c.Watch, c.Technologies)
			return security.Plan(client, techs), errs, nil
		},
		CheckPoll: func(path string) error {
			c, err := config.Load(path)
			if err != nil {
				return err
			}
			return c.CheckExecPermissions() // also technologies that are not watched now
		},
		Web: func(path string, st *store.Store) *kitweb.Server { return web.New(path, st, client).Server },
		MCP: func(path string, st *store.Store) *mcp.Server {
			return mcpserver.NewServer(st, path, security.App.Version)
		},
	}
	return a
}

// root is the shared commands and Foghorn's own. The help texts say
// "foghorn"; hint puts the binary's name there.
func (a *app) root() *cobra.Command {
	root := a.Root(a.initCmd(), a.watchCmd(), a.registryCmd())
	for _, c := range root.Commands() {
		switch c.Name() {
		case "alerts":
			c.Example += "\n  foghorn alerts --tech railway --limit 0"
		case "sources":
			c.Long = `Sources lists every source the current watch list polls (feeds, the OSV
ecosystems of watched packages, and CISA KEV) with its last success,
consecutive failures and last error.`
		case "mcp":
			c.Long = `Mcp runs a read-only Model Context Protocol server on stdin/stdout with the
tools list_alerts, get_alert, list_watch, source_health, search_items,
get_item and list_searches. It reads the database that serve writes. Example
for Claude Code:

  claude mcp add foghorn -- foghorn mcp --config /path/to/foghorn.yaml`
		}
	}
	a.nameCommand(root)
	return root
}

// hint puts the binary's name into a text that says "foghorn <command>".
func (a *app) hint(s string) string { return strings.ReplaceAll(s, "foghorn ", a.Command+" ") }

// nameCommand applies hint to the help of c and its subcommands.
func (a *app) nameCommand(c *cobra.Command) {
	c.Long, c.Example = a.hint(c.Long), a.hint(c.Example)
	for _, sub := range c.Commands() {
		a.nameCommand(sub)
	}
}

// buildVersion is the version a release build set, or the module version for
// "go install ...@v0.1.0" builds.
func buildVersion(version string) string {
	if version != "dev" {
		return version
	}
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		return bi.Main.Version
	}
	return version
}

// config loads foghorn.yaml, with a hint when it does not exist yet.
func (a *app) config() (*config.Config, error) {
	c, err := config.Load(a.ConfigPath)
	return c, a.ConfigError(err)
}

// describe summarises what a technology watches, e.g. "2 feeds, 1 package,
// KEV Docker".
func describe(t security.Technology) string {
	var parts []string
	if n := len(t.Sources); n > 0 {
		parts = append(parts, cli.Count(n, "feed", "feeds"))
	}
	if n := len(t.Packages); n > 0 {
		parts = append(parts, cli.Count(n, "package", "packages"))
	}
	if len(t.KEV) > 0 {
		parts = append(parts, "KEV "+strings.Join(t.KEV, ", "))
	}
	return strings.Join(parts, ", ")
}
