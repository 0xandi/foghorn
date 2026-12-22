package config

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"time"

	"go.yaml.in/yaml/v3"
)

// Init writes template to a new file at path. It refuses to overwrite an
// existing one.
func Init(path, template string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(template); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// Edit parses the YAML file at path, lets change modify its top-level
// mapping and writes the result back. Comments travel with the node tree.
// The app's own edits (the CLI, the web page) take turns through a lock
// file, so neither overwrites the other. When another program (a text
// editor) changed the file meanwhile, the whole edit is done again on the
// new content, up to 3 times.
func Edit(path string, change func(root *yaml.Node) error) error {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target // replace the file a symlink points to, not the link
	}
	unlock, err := lock(path)
	if err != nil {
		return err
	}
	defer unlock()
	for range 3 {
		if err := editOnce(path, change); !errors.Is(err, errChanged) {
			return err
		}
	}
	return fmt.Errorf("%s changed during the edit, try again", path)
}

// lockWait is how long an edit waits for another one to finish. A lock
// file older than staleLock was left by an edit that was killed: edits take
// milliseconds.
const (
	lockWait  = 5 * time.Second
	staleLock = 10 * time.Second
)

// lock takes the lock file path+".lock", created with O_EXCL so it works on
// every system, and returns the function that removes it. It waits up to
// lockWait for another edit, and removes a stale lock file.
func lock(path string) (unlock func(), err error) {
	name := path + ".lock"
	for start := time.Now(); ; time.Sleep(10 * time.Millisecond) {
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			f.Close()
			return func() { os.Remove(name) }, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, err
		}
		if info, err := os.Stat(name); err == nil && time.Since(info.ModTime()) > staleLock {
			os.Remove(name)
		}
		if time.Since(start) > lockWait {
			return nil, fmt.Errorf("%s is being edited by another process; if none is running, remove %s", path, name)
		}
	}
}

// errChanged means the file no longer holds the content an edit was made
// from.
var errChanged = errors.New("file changed during the edit")

// editOnce is one attempt of Edit. It returns errChanged, and leaves the
// file alone, if the file changed after it was read.
func editOnce(path string, change func(root *yaml.Node) error) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(markBlankLines(data), &doc); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	var out bytes.Buffer
	if len(doc.Content) == 0 {
		// Empty or only comments: keep the text as it is and add keys below.
		out.Write(data)
		if len(data) > 0 && data[len(data)-1] != '\n' {
			out.WriteByte('\n')
		}
		doc = yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("%s: the top level must be a mapping of keys", path)
	}
	if err := change(root); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	out.Write(blankMarker.ReplaceAll(buf.Bytes(), []byte("\n")))
	return writeFile(path, out.Bytes(), data)
}

// The YAML encoder keeps comments but drops blank lines, so Edit turns blank
// lines into marker comments before parsing and back after encoding.
var (
	blankLine   = regexp.MustCompile(`(?m)^[ \t]*\r?\n`)
	blankMarker = regexp.MustCompile(`(?m)^[ \t]*#kit:blank\n`)
)

// markBlankLines replaces blank lines with marker comments. It returns data
// unchanged if that would change a value, such as a multi-line string.
func markBlankLines(data []byte) []byte {
	marked := blankLine.ReplaceAll(data, []byte("#kit:blank\n"))
	var before, after any
	if yaml.Unmarshal(data, &before) != nil || yaml.Unmarshal(marked, &after) != nil ||
		!reflect.DeepEqual(before, after) {
		return data
	}
	return marked
}

// Value returns the value node of key in mapping m, or nil.
func Value(m *yaml.Node, key string) *yaml.Node {
	if m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// List returns the list under key in mapping m. A missing key is added
// at the end and an empty value (`key:` alone) becomes an empty list.
func List(m *yaml.Node, key string) (*yaml.Node, error) {
	v := Value(m, key)
	switch {
	case v == nil:
		v = &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"}
		m.Content = append(m.Content, String(key), v)
	case v.Kind == yaml.ScalarNode && v.ShortTag() == "!!null":
		v.Kind, v.Tag, v.Value, v.Style = yaml.SequenceNode, "!!seq", "", 0
	case v.Kind != yaml.SequenceNode:
		return nil, fmt.Errorf("%s must be a list", key)
	}
	return v, nil
}

// Append adds n to the end of seq. A comment block below the last item,
// such as commented-out examples, stays at the end of the list. An empty
// list ("[]", left behind when its last item was removed) becomes a block
// list again.
func Append(seq, n *yaml.Node) {
	if k := len(seq.Content); k > 0 {
		n.FootComment, seq.Content[k-1].FootComment = seq.Content[k-1].FootComment, ""
	} else {
		seq.Style = 0
	}
	seq.Content = append(seq.Content, n)
}

// Remove deletes item i from seq. Comment blocks above and below it
// often describe the list, so they move to a neighbour; its own line comment
// goes with it.
func Remove(seq *yaml.Node, i int) {
	gone := seq.Content[i]
	seq.Content = slices.Delete(seq.Content, i, i+1)
	comments := joinComments(gone.HeadComment, gone.FootComment)
	switch {
	case i < len(seq.Content):
		seq.Content[i].HeadComment = joinComments(comments, seq.Content[i].HeadComment)
	case i > 0:
		seq.Content[i-1].FootComment = joinComments(seq.Content[i-1].FootComment, comments)
	default:
		seq.FootComment = joinComments(comments, seq.FootComment)
	}
}

func joinComments(a, b string) string {
	if a == "" || b == "" {
		return a + b
	}
	return a + "\n" + b
}

// Index returns the position of the string s in sequence seq, or -1.
func Index(seq *yaml.Node, s string) int {
	return slices.IndexFunc(seq.Content, func(n *yaml.Node) bool {
		return n.Kind == yaml.ScalarNode && n.Value == s
	})
}

// String returns s as a YAML node.
func String(s string) *yaml.Node {
	n := &yaml.Node{}
	n.SetString(s)
	return n
}

// beforeRename, when a test sets it, runs in writeFile just before the
// check that the file is unchanged.
var beforeRename func()

// writeFile replaces path with data through a temporary file and a rename,
// so a crash never leaves half a file. The file mode is kept. If path no
// longer holds base, the content data was made from, it returns errChanged
// and leaves path alone.
func writeFile(path string, data, base []byte) error {
	info, err := os.Stat(path)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".edit-*.yaml")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // cleans up on failure; gone after the rename
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if beforeRename != nil {
		beforeRename()
	}
	now, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if !bytes.Equal(now, base) {
		return errChanged
	}
	return os.Rename(tmp.Name(), path)
}
