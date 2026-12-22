package config

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/0xandi/foghorn/kit/core"
)

// Sources is embedded by apps whose config file lists sources of its own:
//
//	sources:
//	  - type: page
//	    name: Example Org
//	    scope: organisation
//	    url: https://example.org/calls/
//	  - type: mail
//	    name: Example Alerts
//	    url: imaps://mail.example.net/INBOX
//	    user: ${ALERTS_USER}
//	    password: ${ALERTS_PASSWORD}
//	    from: [alerts@board.example]
type Sources struct {
	Sources []core.Source `yaml:"sources,omitempty"`
}

// SourceName is the name of a source for people: its Name, or the host of
// its URL.
func SourceName(s core.Source) string {
	if s.Name != "" {
		return s.Name
	}
	if u, err := url.Parse(s.URL); err == nil && u.Host != "" {
		return u.Hostname()
	}
	if s.Type == "exec" && len(s.Command) > 0 {
		return "command " + s.Command[0]
	}
	return s.Type
}

// checkKind refuses a kind that is not one of kinds (core.Flavour.Kinds).
func checkKind(s core.Source, kinds []core.Choice) error {
	if s.Kind == "" || slices.ContainsFunc(kinds, func(c core.Choice) bool { return c.Value == s.Kind }) {
		return nil
	}
	if len(kinds) == 0 {
		return errors.New("sources have no kind here")
	}
	names := make([]string, len(kinds))
	for i, c := range kinds {
		names[i] = c.Value
	}
	return fmt.Errorf("unknown kind %q (want one of: %s)", s.Kind, strings.Join(names, ", "))
}

// CheckSources checks the sources of a config file: each is valid, exec
// sources only when allowExec, a kind only when it is one of kinds
// (core.Flavour.Kinds), and no two share a key or a name (Name or
// host, case-insensitive). Errors count sources from 1 and never show a
// URL, which may hold a token.
func CheckSources(srcs []core.Source, allowExec bool, kinds []core.Choice) error {
	keys := map[string]int{}
	names := map[string]int{}
	for i, s := range srcs {
		n := i + 1
		if s.Type == "exec" && !allowExec {
			return fmt.Errorf("source %d: command sources are not allowed here", n)
		}
		if err := s.Validate(); err != nil {
			return fmt.Errorf("source %d: %w", n, err)
		}
		if err := checkKind(s, kinds); err != nil {
			return fmt.Errorf("source %d: %w", n, err)
		}
		key := s.Key("")
		if j, dup := keys[key]; dup {
			return fmt.Errorf("source %d is the same as source %d", n, j)
		}
		keys[key] = n
		name := strings.ToLower(SourceName(s))
		if j, dup := names[name]; dup {
			return fmt.Errorf("sources %d and %d are both named %q: give one a name of its own", j, n, SourceName(s))
		}
		names[name] = n
	}
	return nil
}

// ExpandSource returns s with ${NAME} in User and Password replaced by the
// environment variable's value. An unset variable is an error that names
// the variable, never a value. It runs when the source is read, so one
// missing secret stops only its own source.
func ExpandSource(s core.Source) (core.Source, error) {
	var err error
	if s.User, err = expandSecret(s.User); err != nil {
		return s, err
	}
	if s.Password, err = expandSecret(s.Password); err != nil {
		return s, err
	}
	return s, nil
}

func expandSecret(v string) (string, error) {
	var missing string
	out := envRef.ReplaceAllStringFunc(v, func(ref string) string {
		name := ref[2 : len(ref)-1]
		val, ok := os.LookupEnv(name)
		if !ok && missing == "" {
			missing = name
		}
		return val
	})
	if missing != "" {
		return "", fmt.Errorf("the environment variable %s is not set", missing)
	}
	return out, nil
}

// AddSource appends s to the top-level list "sources" of the file at path,
// keeping its comments. It refuses an invalid source, a command source, a kind
// that is not one of kinds (core.Flavour.Kinds), and one whose key or name a
// listed source has already.
func AddSource(path string, s core.Source, kinds []core.Choice) error {
	return AddSources(path, []core.Source{s}, kinds)
}

// AddSources is AddSource for several: all are added in one edit, or none.
func AddSources(path string, srcs []core.Source, kinds []core.Choice) error {
	for _, s := range srcs {
		if s.Type == "exec" {
			return errors.New("command sources are added in the config file only")
		}
		if err := s.Validate(); err != nil {
			return err
		}
		if err := checkKind(s, kinds); err != nil {
			return err
		}
	}
	return Edit(path, func(root *yaml.Node) error {
		seq, err := List(root, "sources")
		if err != nil {
			return err
		}
		var have []core.Source
		if err := seq.Decode(&have); err != nil {
			return fmt.Errorf("sources: %w", err)
		}
		for _, s := range srcs {
			for _, h := range have {
				if h.Key("") == s.Key("") {
					return fmt.Errorf("%s reads this address already", SourceName(h))
				}
				if strings.EqualFold(SourceName(h), SourceName(s)) {
					return fmt.Errorf("a source named %s exists already", SourceName(h))
				}
			}
			have = append(have, s)
			Append(seq, sourceNode(s))
		}
		return nil
	})
}

// sourceNode is s as a YAML mapping, its keys in the order people read
// them: type, kind, name, note, scope, org, role, url, links, then the rest.
func sourceNode(s core.Source) *yaml.Node {
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	add := func(k, v string) {
		if v != "" {
			m.Content = append(m.Content, String(k), String(v))
		}
	}
	add("type", s.Type)
	add("kind", s.Kind)
	add("name", s.Name)
	add("note", s.Note)
	add("scope", string(s.Scope))
	add("org", s.Org)
	add("role", s.Role)
	add("url", s.URL)
	add("links", s.Links)
	add("user", s.User)
	add("password", s.Password)
	if len(s.From) > 0 {
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
		for _, f := range s.From {
			seq.Content = append(seq.Content, String(f))
		}
		m.Content = append(m.Content, String("from"), seq)
	}
	if len(s.Match) > 0 {
		seq := &yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq", Style: yaml.FlowStyle}
		for _, w := range s.Match {
			seq.Content = append(seq.Content, String(w))
		}
		m.Content = append(m.Content, String("match"), seq)
	}
	return m
}
