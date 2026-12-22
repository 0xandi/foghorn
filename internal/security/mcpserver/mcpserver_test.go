package mcpserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/0xandi/foghorn/internal/security"
	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/mcpserver"
	"github.com/0xandi/foghorn/kit/store"
)

const testConfig = `
watch: [railway, npm:next, acme, nope]
technologies:
  - id: acme
    name: Acme Cloud
    sources:
      - type: exec
        command: [./check.sh, --token, s3cret]
`

// fixture item ids, in insertion order
const (
	idRecentAlert = iota + 1
	idDigest
	idDrop
	idOldAlert
)

// connect starts the server on a store with fixtures and returns a client
// session connected over in-memory transports.
func connect(t *testing.T, configPath string) *mcp.ClientSession {
	t.Helper()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	addFixtures(t, st)

	ctx := context.Background()
	serverT, clientT := mcp.NewInMemoryTransports()
	ss, err := NewServer(st, configPath, "test").Connect(ctx, serverT, nil)
	if err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "v0"}, nil).Connect(ctx, clientT, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cs.Close()
		ss.Wait()
	})
	return cs
}

func addFixtures(t *testing.T, st *store.Store) {
	now := time.Now()
	items := []core.Item{
		{SourceKey: "rss:railway:https://blog.railway.com/rss.xml?token=s3cret", SubjectID: "railway", SubjectName: "Railway",
			Entry: core.Entry{GUID: "a", Title: "Security incident", URL: "https://blog.railway.com/p/incident",
				Text: "Full incident report.", Published: now.Add(-2 * time.Hour), Keys: []string{"CVE-2026-1"},
				Extra: json.RawMessage(`{"severity":"CRITICAL","kev":true,"versions":"fixed in 1.2.3"}`)},
			Level: core.LevelAlert, SeenAt: now.Add(-1 * time.Hour)},
		{SourceKey: "osv", SubjectID: "npm:next", SubjectName: "next (npm)",
			Entry: core.Entry{GUID: "GHSA-1", Title: "Next.js cache poisoning", Text: "Details.", Keys: []string{"GHSA-1"},
				Extra: json.RawMessage(`{"versions":"fixed in 15.2.3 and 14.2.30"}`)},
			Level: core.LevelDigest, SeenAt: now.Add(-2 * time.Hour), Verdict: core.VerdictIrrelevant},
		{SourceKey: "rss:railway:https://blog.railway.com/rss.xml", SubjectID: "railway", SubjectName: "Railway",
			Entry: core.Entry{GUID: "b", Title: "New regions"}, Level: core.LevelDrop, SeenAt: now.Add(-3 * time.Hour)},
		{SourceKey: "kev", SubjectID: "railway", SubjectName: "Railway",
			Entry: core.Entry{GUID: "CVE-2026-0", Title: "Old exploited bug"}, Level: core.LevelAlert, SeenAt: now.AddDate(0, 0, -10)},
	}
	for i := range items {
		if err := st.InsertItem(&items[i]); err != nil {
			t.Fatal(err)
		}
	}
	states := []core.SourceState{
		{Key: "kev", BaselineAt: now.AddDate(0, 0, -20), LastSuccess: now},
		{Key: "rss:railway:https://blog.railway.com/rss.xml", LastError: "HTTP 503", Failures: 3, FailingSince: now.Add(-time.Hour)},
		{Key: "rss:old:https://old.example/feed.xml", LastError: "HTTP 404", Failures: 9}, // no longer watched
	}
	for _, s := range states {
		if err := st.SaveSourceState(s); err != nil {
			t.Fatal(err)
		}
	}
}

// writeConfig writes data to a temporary foghorn.yaml and returns its path.
func writeConfig(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "foghorn.yaml")
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// call runs a tool and returns its JSON text and whether it is a tool error.
func call(t *testing.T, cs *mcp.ClientSession, name string, args any) (string, bool) {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: protocol error: %v", name, err)
	}
	if len(res.Content) != 1 {
		t.Fatalf("%s: got %d content blocks, want 1", name, len(res.Content))
	}
	text := res.Content[0].(*mcp.TextContent).Text
	if !res.IsError && res.StructuredContent == nil {
		t.Errorf("%s: no structured content", name)
	}
	return text, res.IsError
}

// decode unmarshals a successful tool result into out.
func decode(t *testing.T, cs *mcp.ClientSession, name string, args, out any) string {
	t.Helper()
	text, isErr := call(t, cs, name, args)
	if isErr {
		t.Fatalf("%s: tool error: %s", name, text)
	}
	if err := json.Unmarshal([]byte(text), out); err != nil {
		t.Fatalf("%s: %v in %s", name, err, text)
	}
	return text
}

func TestListTools(t *testing.T) {
	cs := connect(t, writeConfig(t, testConfig))
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, tool := range res.Tools {
		names = append(names, tool.Name)
		if tool.Annotations == nil || !tool.Annotations.ReadOnlyHint {
			t.Errorf("%s is not marked read-only", tool.Name)
		}
		if tool.OutputSchema == nil {
			t.Errorf("%s has no output schema", tool.Name)
		}
	}
	slices.Sort(names)
	if want := []string{"get_alert", "list_alerts", "list_watch", "source_health"}; !slices.Equal(names, want) {
		t.Errorf("tools = %v, want %v", names, want)
	}
}

func TestListAlerts(t *testing.T) {
	cs := connect(t, writeConfig(t, testConfig))
	tests := []struct {
		name string
		args map[string]any
		want []int64 // ids, newest first
	}{
		{"defaults", nil, []int64{idRecentAlert, idDigest}},
		{"alert only", map[string]any{"level": "alert"}, []int64{idRecentAlert}},
		{"digest", map[string]any{"level": "Digest"}, []int64{idRecentAlert, idDigest}},
		{"technology", map[string]any{"technology": "npm:next"}, []int64{idDigest}},
		{"unknown technology", map[string]any{"technology": "nope"}, []int64{}},
		{"limit", map[string]any{"limit": 1}, []int64{idRecentAlert}},
		{"limit above max", map[string]any{"limit": 10000}, []int64{idRecentAlert, idDigest}},
		{"since days", map[string]any{"since": "30d"}, []int64{idRecentAlert, idDigest, idOldAlert}},
		{"since RFC 3339", map[string]any{"since": time.Now().Add(-90 * time.Minute).Format(time.RFC3339)}, []int64{idRecentAlert}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out alertsOut
			text := decode(t, cs, "list_alerts", tt.args, &out)
			ids := []int64{}
			for _, a := range out.Alerts {
				ids = append(ids, a.ID)
			}
			if !slices.Equal(ids, tt.want) {
				t.Errorf("ids = %v, want %v", ids, tt.want)
			}
			if strings.Contains(text, `"text"`) {
				t.Errorf("listing includes full text: %s", text)
			}
		})
	}
}

func TestListAlertsSummary(t *testing.T) {
	cs := connect(t, writeConfig(t, testConfig))
	var out alertsOut
	decode(t, cs, "list_alerts", nil, &out)
	a := out.Alerts[0]
	if a.ID != idRecentAlert || a.Level != core.LevelAlert || a.Technology != "railway" ||
		a.Title != "Security incident" || a.URL != "https://blog.railway.com/p/incident" ||
		!slices.Equal(a.Keys, []string{"CVE-2026-1"}) || a.Severity != "CRITICAL" || !a.KEV ||
		a.Versions != "fixed in 1.2.3" || a.Published.IsZero() || a.SeenAt.IsZero() {
		t.Errorf("summary = %+v", a)
	}
	if out.Alerts[1].Verdict != core.VerdictIrrelevant {
		t.Errorf("verdict = %q, want %q", out.Alerts[1].Verdict, core.VerdictIrrelevant)
	}
}

func TestListAlertsBadInput(t *testing.T) {
	cs := connect(t, writeConfig(t, testConfig))
	tests := []struct {
		args map[string]any
		want string // part of the error text
	}{
		{map[string]any{"since": "last week"}, "last week"},
		{map[string]any{"level": "urgent"}, "urgent"},
		{map[string]any{"level": "drop"}, "want alert or digest"},
		{map[string]any{"limit": -1}, "negative"},
		{map[string]any{"limit": "ten"}, "limit"},
		{map[string]any{"colour": "red"}, "colour"},
	}
	for _, tt := range tests {
		text, isErr := call(t, cs, "list_alerts", tt.args)
		if !isErr || !strings.Contains(text, tt.want) {
			t.Errorf("%v: got isError=%v %q, want a tool error containing %q", tt.args, isErr, text, tt.want)
		}
	}
}

func TestGetAlert(t *testing.T) {
	cs := connect(t, writeConfig(t, testConfig))
	var it security.ItemJSON
	text := decode(t, cs, "get_alert", map[string]any{"id": idRecentAlert}, &it)
	if it.ID != idRecentAlert || it.Text != "Full incident report." || it.SubjectName != "Railway" ||
		it.SourceKey != "railway rss blog.railway.com" || it.Level != core.LevelAlert || !it.KEV {
		t.Errorf("item = %+v", it)
	}
	if strings.Contains(text, "s3cret") {
		t.Errorf("feed URL token leaked: %s", text)
	}
	var osv security.ItemJSON
	text = decode(t, cs, "get_alert", map[string]any{"id": idDigest}, &osv)
	if osv.Versions != "fixed in 15.2.3 and 14.2.30" || !strings.Contains(text, `"versions":"fixed in 15.2.3 and 14.2.30"`) {
		t.Errorf("versions = %q in %s", osv.Versions, text)
	}

	for _, args := range []map[string]any{{"id": 999}, {}} {
		text, isErr := call(t, cs, "get_alert", args)
		if !isErr {
			t.Errorf("%v: got %s, want a tool error", args, text)
		}
	}
}

func TestListWatch(t *testing.T) {
	cs := connect(t, writeConfig(t, testConfig))
	var out listWatchOut
	text := decode(t, cs, "list_watch", nil, &out)

	var ids []string
	for _, tech := range out.Technologies {
		ids = append(ids, tech.ID)
	}
	if want := []string{"railway", "npm:next", "acme"}; !slices.Equal(ids, want) {
		t.Errorf("ids = %v, want %v", ids, want)
	}
	if len(out.Errors) != 1 || !strings.Contains(out.Errors[0], `"nope"`) {
		t.Errorf("errors = %v, want one naming nope", out.Errors)
	}
	if railway := out.Technologies[0]; !slices.Equal(railway.Packages, []string{"npm:@railway/cli"}) {
		t.Errorf("railway packages = %v", railway.Packages)
	}
	for _, leak := range []string{"s3cret", "check.sh", "blog.railway.com", `"sources"`} {
		if strings.Contains(text, leak) {
			t.Errorf("list_watch shows %q, want no sources: %s", leak, text)
		}
	}
}

func TestListWatchBadConfig(t *testing.T) {
	cs := connect(t, filepath.Join(t.TempDir(), "missing.yaml"))
	for _, tool := range []string{"list_watch", "source_health"} {
		if text, isErr := call(t, cs, tool, nil); !isErr {
			t.Errorf("%s: got %s, want a tool error", tool, text)
		}
	}
}

func TestSourceHealth(t *testing.T) {
	cs := connect(t, writeConfig(t, testConfig))
	var out healthOut
	text := decode(t, cs, "source_health", nil, &out)
	var keys []string
	for _, s := range out.Sources {
		keys = append(keys, s.Key)
	}
	// Watched sources only (not old.example), named without URL paths or
	// exec arguments, and no per-package baselines.
	if want := []string{"acme exec ./check.sh", "kev", "osv:npm", "railway rss blog.railway.com"}; !slices.Equal(keys, want) {
		t.Fatalf("sources = %v, want %v", keys, want)
	}
	if strings.Contains(text, "s3cret") {
		t.Errorf("exec arguments leaked: %s", text)
	}
	kev, rss := out.Sources[1], out.Sources[3]
	if kev.LastSuccess.IsZero() || kev.Failures != 0 {
		t.Errorf("kev = %+v", kev)
	}
	if rss.LastError != "HTTP 503" || rss.Failures != 3 || rss.FailingSince.IsZero() {
		t.Errorf("rss = %+v", rss)
	}
}

func TestServeStops(t *testing.T) {
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer devNull.Close()
	stdin, stdout := os.Stdin, os.Stdout
	defer func() { os.Stdin, os.Stdout = stdin, stdout }()
	os.Stdout = devNull

	// stdin closes
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	os.Stdin = r
	w.Close()
	err = mcpserver.Serve(context.Background(), NewServer(st, "foghorn.yaml", "test"))
	r.Close()
	if err != nil {
		t.Errorf("Serve after stdin closed: %v", err)
	}

	// ctx is cancelled while stdin stays open
	r, w, err = os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	os.Stdin = r
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := mcpserver.Serve(ctx, NewServer(st, "foghorn.yaml", "test")); err != nil {
		t.Errorf("Serve after cancel: %v", err)
	}
}

// alertsOut and healthOut are the results of list_alerts and source_health.
type alertsOut struct {
	Alerts []alertSummary `json:"alerts"`
}

type healthOut struct {
	Sources []core.SourceState `json:"sources"`
}
