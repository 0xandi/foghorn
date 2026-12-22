package sources

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

const execTimeout = 60 * time.Second

// execItem is one item an exec command prints. Only these fields are read,
// and what the app's ExecExtra takes from the same item.
type execItem struct {
	GUID      string    `json:"guid"`
	Title     string    `json:"title"`
	URL       string    `json:"url"`
	Text      string    `json:"text"`
	Published time.Time `json:"published"`
	Keys      []string  `json:"keys"`
	Level     string    `json:"level"`
}

// ExecExtra reads the app's extra fields (core.Entry.Extra) from the JSON of
// one item that a command printed.
type ExecExtra func(item json.RawMessage) (any, error)

// RunExec runs command (argv, no shell) with a 60 s timeout and parses its
// stdout (at most 10 MB) as a JSON array of items (fields guid, title, url,
// text, published, keys, level). Items without guid or title are errors.
// extra, if not nil, returns the extra fields of an item from its JSON. Text is converted with HTMLToText and capped.
//
// published must be RFC 3339; level must be alert, digest or drop. Errors
// name only the program, never its arguments, which may hold tokens. stderr
// goes to the app's own stderr (the terminal or service log), not into
// errors, which reach the digest and MCP; it may hold tokens too.
func RunExec(ctx context.Context, command []string, extra ExecExtra) ([]core.Entry, error) {
	if len(command) == 0 || strings.TrimSpace(command[0]) == "" {
		return nil, errors.New("exec: empty command")
	}
	ctx, cancel := context.WithTimeout(ctx, execTimeout)
	defer cancel()
	stdout := capped{max: maxFeedBytes}
	cmd := exec.CommandContext(ctx, command[0], command[1:]...)
	cmd.Stdout, cmd.Stderr = &stdout, os.Stderr
	killChildren(cmd)
	cmd.WaitDelay = 5 * time.Second // do not hang on children that keep stdout open
	err := cmd.Run()
	if stdout.over {
		return nil, fmt.Errorf("exec %s: stdout is over %d MB", command[0], maxFeedBytes>>20)
	}
	if err != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		return nil, fmt.Errorf("exec %s: %w", command[0], err)
	}

	var raw []json.RawMessage
	err = json.Unmarshal(stdout.buf.Bytes(), &raw)
	items := make([]execItem, len(raw))
	extras := make([]any, len(raw))
	for i := 0; i < len(raw) && err == nil; i++ {
		if err = json.Unmarshal(raw[i], &items[i]); err == nil && extra != nil {
			extras[i], err = extra(raw[i])
		}
	}
	if err != nil {
		return nil, fmt.Errorf("exec %s: stdout is not a JSON array of items: %w", command[0], err)
	}
	entries := make([]core.Entry, len(items))
	for i, it := range items {
		e := core.Entry{
			GUID: strings.TrimSpace(it.GUID), Title: Cut(strings.TrimSpace(it.Title), core.MaxTextBytes),
			URL: it.URL, Text: HTMLToText(it.Text, core.MaxTextBytes), Published: it.Published,
			Keys: it.Keys,
		}
		if extras[i] != nil {
			e.SetExtra(extras[i])
		}
		if e.GUID == "" || e.Title == "" {
			return nil, fmt.Errorf("exec %s: item %d: guid and title are required", command[0], i+1)
		}
		if it.Level != "" {
			level, err := core.ParseLevel(it.Level)
			if err != nil {
				return nil, fmt.Errorf("exec %s: item %d: %w", command[0], i+1, err)
			}
			e.SourceLevel = level
		}
		entries[i] = e
	}
	return entries, nil
}

// capped is a buffer that refuses to grow past max bytes. It has no
// ReadFrom, so io.Copy goes through Write.
type capped struct {
	buf  bytes.Buffer
	max  int
	over bool
}

func (b *capped) Write(p []byte) (int, error) {
	if b.buf.Len()+len(p) > b.max {
		b.over = true
		return 0, errors.New("too much output")
	}
	return b.buf.Write(p)
}
