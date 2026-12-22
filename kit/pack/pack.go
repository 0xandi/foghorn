// Package pack reads packs: files with searches, and the sources they need,
// that a user can import in one go (command import of kit/cli).
//
//	name: Example pack
//	searches:
//	  - name: Storm notices
//	    words: [storm*]
//	    sources: [Example board]
//	sources:
//	  - {type: rss, name: Example board, url: https://board.example/feed}
package pack

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/0xandi/foghorn/kit/config"
	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/match"
)

// Pack is a checked pack.
type Pack struct {
	Name     string
	Searches []core.Search // Sources holds names, not state keys
	Sources  []core.Source
}

// file is a pack as it is written.
type file struct {
	Name     string        `yaml:"name"`
	Searches []search      `yaml:"searches"`
	Sources  []core.Source `yaml:"sources"`
}

type search struct {
	Name      string   `yaml:"name"`
	Words     []string `yaml:"words"`
	Not       []string `yaml:"not"`
	Codes     []string `yaml:"codes"`
	Kinds     []string `yaml:"kinds"`
	Forms     []string `yaml:"forms"`
	Stages    []string `yaml:"stages"`
	Orgs      []string `yaml:"orgs"`
	Places    []string `yaml:"places"`
	MinAmount float64  `yaml:"min_amount"`
	NoAmount  *bool    `yaml:"no_amount"` // default true
	MinDays   int      `yaml:"min_days"`
	Sources   []string `yaml:"sources"` // names
	Notify    string   `yaml:"notify"`  // default summary
}

// secretRef is a value that names one environment variable.
var secretRef = regexp.MustCompile(`^\$\{[A-Za-z_][A-Za-z0-9_]*\}$`)

// Parse reads a pack for an app with flavour f and checks all of it: every
// field is known, names are there and differ, words and choices are valid,
// and no source runs a command or holds a password. Errors never show a
// source's URL.
func Parse(data []byte, f *core.Flavour) (*Pack, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var in file
	if err := dec.Decode(&in); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, errors.New("the pack is empty")
		}
		return nil, err
	}
	if err := dec.Decode(new(yaml.Node)); !errors.Is(err, io.EOF) {
		return nil, errors.New("a pack is one YAML document")
	}
	if len(in.Searches)+len(in.Sources) == 0 {
		return nil, errors.New("the pack has no searches and no sources")
	}
	p := &Pack{Name: strings.TrimSpace(in.Name), Sources: in.Sources}
	names := map[string]bool{}
	for i, s := range in.Searches {
		sr, err := s.search(f)
		if err == nil && names[strings.ToLower(sr.Name)] {
			err = fmt.Errorf("a search named %q comes twice", sr.Name)
		}
		if err != nil {
			return nil, fmt.Errorf("search %d: %w", i+1, err)
		}
		names[strings.ToLower(sr.Name)] = true
		p.Searches = append(p.Searches, sr)
	}
	for i, s := range p.Sources {
		if s.User != "" && !secretRef.MatchString(s.User) || s.Password != "" && !secretRef.MatchString(s.Password) {
			return nil, fmt.Errorf("source %d: user and password must each be one ${NAME}", i+1)
		}
		if u, err := url.Parse(s.URL); err == nil && u.User != nil {
			return nil, fmt.Errorf("source %d: the url must not hold a user or password", i+1)
		}
	}
	if err := config.CheckSources(p.Sources, false, f.Kinds); err != nil {
		return nil, err
	}
	return p, nil
}

func (s search) search(f *core.Flavour) (core.Search, error) {
	sr := core.Search{Name: strings.TrimSpace(s.Name), Words: s.Words, Not: s.Not, Codes: s.Codes, Kinds: s.Kinds, Forms: s.Forms, Stages: s.Stages,
		Orgs: s.Orgs, Places: s.Places, MinAmount: s.MinAmount, NoAmount: s.NoAmount == nil || *s.NoAmount, MinDays: s.MinDays,
		Sources: s.Sources, Notify: core.Notify(s.Notify)}
	if sr.Name == "" {
		return sr, errors.New("it needs a name")
	}
	if s.Notify != "" && !sr.Notify.Valid() {
		return sr, fmt.Errorf("notify %q: want now, summary or never", s.Notify)
	}
	if s.MinAmount < 0 || s.MinDays < 0 {
		return sr, errors.New("min_amount and min_days must not be negative")
	}
	for _, c := range []struct {
		field  string
		values []string
		known  []core.Choice
	}{{"kinds", s.Kinds, f.Kinds}, {"forms", s.Forms, f.Forms}, {"stages", s.Stages, f.Stages}} {
		for _, v := range c.values {
			if !slices.ContainsFunc(c.known, func(k core.Choice) bool { return k.Value == v }) {
				return sr, fmt.Errorf("%s: unknown value %q", c.field, v)
			}
		}
	}
	sr.Clean()
	return sr, match.Check(sr)
}

// Read returns the pack named arg: a built-in one (the file <arg>.yaml of
// builtin), or else the file at arg, read with readFile.
func Read(builtin fs.FS, arg string, readFile func(string) ([]byte, error)) ([]byte, error) {
	if fs.ValidPath(arg) && !strings.Contains(arg, "/") {
		if data, err := fs.ReadFile(builtin, arg+".yaml"); err == nil {
			return data, nil
		}
	}
	return readFile(arg)
}

// Names lists the built-in packs, for Read.
func Names(builtin fs.FS) ([]string, error) {
	files, err := fs.Glob(builtin, "*.yaml")
	for i, f := range files {
		files[i] = strings.TrimSuffix(path.Base(f), ".yaml")
	}
	return files, err
}
