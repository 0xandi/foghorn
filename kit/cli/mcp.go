package cli

import (
	"errors"
	"log/slog"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/mcpserver"
	"github.com/0xandi/foghorn/kit/store"
)

// mcpServer returns the server of the command mcp: the app's own with the
// tools of mcpserver.Flavour.
func (a *App) mcpServer(path string, st *store.Store) *mcp.Server {
	s := a.MCP(path, st)
	load := a.Pollers(slog.New(slog.DiscardHandler)) // mcp talks on stdout; skipped entries are serve's to log
	mcpserver.Flavour{Flavour: a.flavour(), Store: st, ReadOnly: a.MCPReadOnly, Sources: func() ([]core.SourceInfo, error) {
		plan, err := load()
		if err != nil && !errors.Is(err, engine.ErrWatchListIncomplete) {
			return nil, err
		}
		return engine.Describe(plan.Pollers, nil), nil
	}}.Add(s)
	return s
}

// mcpLong is the help text of the command mcp.
func (a *App) mcpLong() string {
	entities := ""
	if len(a.flavour().Roles) > 0 {
		entities = `
list_entities, get_entity,`
	}
	intro := `Mcp runs a read-only Model Context Protocol server on stdin/stdout with the
tools list_alerts, get_alert, source_health, search_items, get_item,` + entities + `
and list_searches.`
	if !a.MCPReadOnly {
		intro = `Mcp runs a Model Context Protocol server on stdin/stdout with the tools
list_alerts, get_alert, source_health, search_items, get_item,` + entities + `
and list_searches, which only read, and set_verdict, set_favourite,
save_search and pause_search, which change your verdicts, favourites and
searches (they never send anything).`
	}
	return intro + ` It uses the database that serve writes.
Example for Claude Code:

  claude mcp add ` + a.Command + ` -- ` + a.Command + ` mcp --config /path/to/` + a.ConfigFile()
}
