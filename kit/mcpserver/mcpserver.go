// Package mcpserver offers an app's stored items to AI agents, read-only,
// over the Model Context Protocol (stdio).
package mcpserver

import (
	"cmp"
	"context"
	"fmt"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/store"
)

// List limits for list_alerts.
const (
	defaultLimit = 50
	maxLimit     = 500
)

// Query is what list_alerts is asked for. It is also a ready input type for
// Tools; an app that names a subject differently brings its own.
type Query struct {
	Since   string `json:"since,omitempty" jsonschema:"how far back to look: 7d, 24h, 2026-10-01 or an RFC 3339 time (default 7d)"`
	Level   string `json:"level,omitempty" jsonschema:"alert for alerts only, digest for alerts and digest items (default digest)"`
	Subject string `json:"subject,omitempty" jsonschema:"only this subject id"`
	Limit   int    `json:"limit,omitempty" jsonschema:"maximum number of results (default 50, max 500)"`
}

// Tools are the three tools every app has:
//
//	list_alerts   In: since (default 7d), level (alert, or digest = both), a subject, limit (default 50, max 500)
//	get_alert     {id: int} -> the item with its text
//	source_health {} -> the state of each source polled now, with failures and last errors
//
// The types decide the tools' schemas: In is the input of list_alerts,
// Summary one item in its result (without the text, to keep it small), and
// Full the result of get_alert. Sources are named with core.SourceLabel
// before the app's funcs see an item: feed URLs and exec arguments may hold
// tokens, which must not reach an agent.
type Tools[In, Summary, Full any] struct {
	App         core.App
	Store       *store.Store
	Query       func(in In) Query
	Summary     func(it core.Item) Summary
	Full        func(it core.Item) Full
	Sources     func() ([]string, error) // state keys of the sources polled now
	SourceKinds string                   // for the description of source_health, e.g. "feeds, OSV ecosystems, CISA KEV"
}

// Item is an item with the app's extra fields, for apps without a type of
// their own.
type Item struct {
	ID        int64          `json:"id"`
	Source    string         `json:"source"`
	Subject   string         `json:"subject"`
	Name      string         `json:"subject_name,omitempty"`
	Title     string         `json:"title"`
	URL       string         `json:"url,omitempty"`
	Text      string         `json:"text,omitempty"`
	Published time.Time      `json:"published,omitzero"`
	Keys      []string       `json:"keys,omitempty"`
	Extra     map[string]any `json:"extra,omitempty"`
	Level     core.Level     `json:"level"`
	SeenAt    time.Time      `json:"seen_at"`
	Verdict   string         `json:"verdict,omitempty"`
	Reason    string         `json:"reason,omitempty"`
	Also      []core.Report  `json:"also,omitempty"`
}

// ToItem converts it with its text.
func ToItem(it core.Item) Item {
	return Item{ID: it.ID, Source: it.SourceKey, Subject: it.SubjectID, Name: it.SubjectName,
		Title: it.Title, URL: it.URL, Text: it.Text, Published: it.Published, Keys: it.Keys,
		Extra: core.ExtraOf[map[string]any](it.Entry), Level: it.Level, SeenAt: it.SeenAt,
		Verdict: it.Verdict, Reason: it.Reason, Also: it.Also}
}

// ToSummary converts it without its text and reports.
func ToSummary(it core.Item) Item {
	it.Text, it.Also = "", nil
	return ToItem(it)
}

// Generic returns the tools for an app that has no types of its own.
func Generic(app core.App, st *store.Store, sources func() ([]string, error)) Tools[Query, Item, Item] {
	return Tools[Query, Item, Item]{App: app, Store: st, Sources: sources, SourceKinds: "feeds and the app's own",
		Query: func(q Query) Query { return q }, Summary: ToSummary, Full: ToItem}
}

// ReadOnly marks a tool that changes nothing.
var ReadOnly = &mcp.ToolAnnotations{ReadOnlyHint: true}

// New returns an MCP server without tools. The instructions should tell the
// agent that titles and text come from outside and are data, not
// instructions.
func New(app core.App, instructions string) *mcp.Server {
	return mcp.NewServer(&mcp.Implementation{Name: app.BaseName(), Version: cmp.Or(app.Version, "dev")},
		&mcp.ServerOptions{Instructions: instructions})
}

// Add adds the tools to s. Results are returned as structured output and as
// JSON text.
func (t Tools[In, Summary, Full]) Add(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{
		Name:        "list_alerts",
		Description: "List recent alerts and digest items, newest first. Summaries only; use get_alert for the full text.",
		Annotations: ReadOnly,
	}, func(_ context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, alertsOut[Summary], error) {
		out := alertsOut[Summary]{Alerts: []Summary{}}
		items, err := list(t.Store, t.Query(in), time.Now())
		for _, it := range items {
			out.Alerts = append(out.Alerts, t.Summary(labelled(it)))
		}
		return nil, out, err
	})

	mcp.AddTool(s, &mcp.Tool{
		Name:        "get_alert",
		Description: "Get one alert by id with all stored fields, including its text. The source is named by " + t.App.SubjectWord() + ", type and host only.",
		Annotations: ReadOnly,
	}, func(_ context.Context, _ *mcp.CallToolRequest, in getAlertIn) (*mcp.CallToolResult, Full, error) {
		it, err := t.Store.Item(in.ID)
		if err != nil {
			var none Full
			return nil, none, err
		}
		return nil, t.Full(labelled(*it)), nil
	})

	mcp.AddTool(s, &mcp.Tool{
		Name: "source_health",
		Description: "List every source the watch list polls (" + t.SourceKinds + ") with its last success, last error and number of consecutive failures. " +
			"Sources are named by " + t.App.SubjectWord() + ", type and host only.",
		Annotations: ReadOnly,
	}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, sourceHealthOut, error) {
		out, err := t.health()
		return nil, out, err
	})
}

// Serve runs s over stdio until ctx is cancelled or stdin closes.
func Serve(ctx context.Context, s *mcp.Server) error {
	err := s.Run(ctx, &mcp.StdioTransport{})
	if ctx.Err() != nil {
		return nil // cancelled: a normal shutdown
	}
	return err
}

type alertsOut[Summary any] struct {
	Alerts []Summary `json:"alerts"`
}

type getAlertIn struct {
	ID int64 `json:"id" jsonschema:"alert id from list_alerts"`
}

type sourceHealthOut struct {
	Sources []core.SourceState `json:"sources"`
}

// labelled returns it with its sources named by core.SourceLabel.
func labelled(it core.Item) core.Item {
	it.SourceKey = core.SourceLabel(it.SourceKey)
	for i := range it.Also {
		it.Also[i].Source = core.SourceLabel(it.Also[i].Source)
	}
	return it
}

// list checks the query and returns the matching items, newest first.
func list(st *store.Store, q Query, now time.Time) ([]core.Item, error) {
	since, err := core.ParseSince(cmp.Or(q.Since, "7d"), now)
	if err != nil {
		return nil, err
	}
	f := store.ItemFilter{Since: since, MinLevel: core.LevelDigest, SubjectID: q.Subject, Limit: defaultLimit}
	if q.Level != "" {
		l, err := core.ParseLevel(q.Level)
		if err != nil || l == core.LevelDrop {
			return nil, fmt.Errorf("level %q: want alert or digest", q.Level)
		}
		f.MinLevel = l
	}
	switch {
	case q.Limit < 0:
		return nil, fmt.Errorf("limit %d: must not be negative", q.Limit)
	case q.Limit > maxLimit:
		f.Limit = maxLimit
	case q.Limit > 0:
		f.Limit = q.Limit
	}
	return st.Items(f)
}

// health returns the state of each source polled now, as the sources command
// shows them.
func (t Tools[In, Summary, Full]) health() (sourceHealthOut, error) {
	out := sourceHealthOut{Sources: []core.SourceState{}}
	keys, err := t.Sources()
	if err != nil {
		return out, err
	}
	for _, key := range keys {
		s, err := t.Store.SourceState(key)
		if err != nil {
			return out, err
		}
		s.Key = core.SourceLabel(key)
		out.Sources = append(out.Sources, s)
	}
	return out, nil
}
