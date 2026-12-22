package sources

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

// printCmd returns a command that prints out on stdout.
func printCmd(out string) []string {
	return []string{"/bin/sh", "-c", `printf '%s' "$1"`, "sh", out}
}

func TestRunExec(t *testing.T) {
	out := `[
		{"guid":" a ","title":"Hello","url":"https://x.example/a","text":"<p>One</p><p>Two &amp; three</p>",
		 "published":"2026-10-21T12:00:00Z","keys":["CVE-2026-1"],"severity":"HIGH","level":"ALERT",
		 "kev":true,"malicious":true,"vendor":"V","product":"P","versions":"1.0"},
		{"guid":"b","title":"Second"}
	]`
	got, err := RunExec(context.Background(), printCmd(out), func(item json.RawMessage) (any, error) {
		var v struct {
			Severity string `json:"severity,omitempty"`
		}
		err := json.Unmarshal(item, &v)
		return v, err
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []core.Entry{
		{
			GUID: "a", Title: "Hello", URL: "https://x.example/a", Text: "One\nTwo & three",
			Published: time.Date(2026, 10, 21, 12, 0, 0, 0, time.UTC),
			Keys:      []string{"CVE-2026-1"}, Extra: json.RawMessage(`{"severity":"HIGH"}`), SourceLevel: core.LevelAlert,
		},
		{GUID: "b", Title: "Second"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("entries:\n got %+v\nwant %+v", got, want)
	}
}

// A command that prints without end is stopped at 10 MB.
func TestRunExecCapsStdout(t *testing.T) {
	start := time.Now()
	_, err := RunExec(context.Background(), []string{"/bin/sh", "-c", "head -c 11000000 /dev/zero"}, nil)
	if err == nil || !strings.Contains(err.Error(), "stdout is over 10 MB") {
		t.Errorf("err = %v, want the cap", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("took %s, want the command stopped at once", d)
	}
}

func TestRunExecEmptyArray(t *testing.T) {
	got, err := RunExec(context.Background(), printCmd("[]"), nil)
	if err != nil || len(got) != 0 {
		t.Errorf("got %v, %v; want no entries and no error", got, err)
	}
}

func TestRunExecErrors(t *testing.T) {
	tests := []struct {
		name    string
		command []string
		wantErr string
	}{
		{"empty command", nil, "empty command"},
		{"exit status", []string{"/bin/sh", "-c", "exit 3"}, "exit status 3"},
		{"missing program", []string{"/nonexistent/foghorn-test"}, "/nonexistent/foghorn-test"},
		{"invalid json", printCmd("not json"), "not a JSON array"},
		{"object instead of array", printCmd(`{"guid":"a","title":"b"}`), "not a JSON array"},
		{"missing guid", printCmd(`[{"title":"b"}]`), "item 1: guid and title are required"},
		{"missing title", printCmd(`[{"guid":"a"},{"guid":"b","title":"  "}]`), "item 1"},
		{"bad level", printCmd(`[{"guid":"a","title":"b","level":"urgent"}]`), "unknown level"},
		{"bad published", printCmd(`[{"guid":"a","title":"b","published":"21 Oct"}]`), "not a JSON array"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := RunExec(context.Background(), tt.command, nil)
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Errorf("err = %v, want it to contain %q", err, tt.wantErr)
			}
		})
	}
}

func TestRunExecHidesArguments(t *testing.T) {
	_, err := RunExec(context.Background(), []string{"/bin/sh", "-c", "exit 1", "s3cret"}, nil)
	if err == nil || strings.Contains(err.Error(), "s3cret") {
		t.Errorf("err = %v, want an error without the arguments", err)
	}
}

// stderr often carries a failed request's URL, key included; errors end up
// in the digest and MCP, so it must stay out of them.
func TestRunExecKeepsStderrOutOfErrors(t *testing.T) {
	_, err := RunExec(context.Background(), []string{"/bin/sh", "-c", `echo "GET https://api.example/x?key=s3cret: timeout" >&2; exit 1`}, nil)
	if err == nil || strings.Contains(err.Error(), "s3cret") || !strings.Contains(err.Error(), "exit status 1") {
		t.Errorf("err = %v, want exit status 1 without the stderr text", err)
	}
}

// The shell runs sleep as a child, which keeps stdout open: a timeout must
// kill the child too, not only the shell.
func TestRunExecContextTimeout(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := RunExec(ctx, []string{"/bin/sh", "-c", "sleep 10; true"}, nil)
	if err == nil || !strings.Contains(err.Error(), "deadline exceeded") {
		t.Errorf("err = %v, want deadline exceeded", err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("took %v, want the command killed promptly", d)
	}
}
