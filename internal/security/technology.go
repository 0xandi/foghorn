package security

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/0xandi/foghorn/kit/core"
)

// Technology is something the user watches. Registry entries and the
// `technologies` section of foghorn.yaml share this shape.
type Technology struct {
	ID       string        `yaml:"id" json:"id"`
	Name     string        `yaml:"name" json:"name"`
	Sources  []core.Source `yaml:"sources,omitempty" json:"sources,omitempty"`
	Packages []string      `yaml:"packages,omitempty" json:"packages,omitempty"` // OSV packages, e.g. "npm:next"
	KEV      []string      `yaml:"kev,omitempty" json:"kev,omitempty"`           // "Vendor" or "Vendor/Product" as written in CISA KEV
}

// Subject returns the part of t that is polled as feeds.
func (t Technology) Subject() core.Subject {
	return core.Subject{ID: t.ID, Name: t.Name, Sources: t.Sources}
}

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

// Validate checks a technology definition. allowExec is false for registry
// entries: a registry entry must never be able to run a command.
func (t Technology) Validate(allowExec bool) error {
	if !idPattern.MatchString(t.ID) {
		return fmt.Errorf("technology id %q: use lowercase letters, digits and dashes", t.ID)
	}
	if strings.TrimSpace(t.Name) == "" {
		return fmt.Errorf("technology %s: name is required", t.ID)
	}
	if len(t.Sources) == 0 && len(t.Packages) == 0 && len(t.KEV) == 0 {
		return fmt.Errorf("technology %s: needs at least one of sources, packages or kev", t.ID)
	}
	for i, s := range t.Sources {
		if s.Type != "rss" && s.Type != "exec" {
			return fmt.Errorf("technology %s: source %d: technologies take rss or exec sources", t.ID, i+1)
		}
		if s.Type == "exec" && !allowExec {
			return fmt.Errorf("technology %s: source %d: exec sources are only allowed in your own foghorn.yaml", t.ID, i+1)
		}
		if err := s.Validate(); err != nil {
			return fmt.Errorf("technology %s: source %d: %w", t.ID, i+1, err)
		}
	}
	for _, p := range t.Packages {
		if _, err := ParsePackage(p); err != nil {
			return fmt.Errorf("technology %s: %w", t.ID, err)
		}
	}
	for _, k := range t.KEV {
		if strings.TrimSpace(k) == "" {
			return fmt.Errorf("technology %s: empty kev entry", t.ID)
		}
	}
	return nil
}

// Package is a package in an OSV ecosystem.
type Package struct {
	Ecosystem string // OSV ecosystem name, e.g. "npm", "PyPI", "crates.io"
	Name      string // normalised with NormalizePackageName
}

// shorthand prefix -> OSV ecosystem name
var ecosystems = map[string]string{
	"npm":       "npm",
	"pypi":      "PyPI",
	"go":        "Go",
	"cargo":     "crates.io",
	"crates":    "crates.io",
	"maven":     "Maven",
	"nuget":     "NuGet",
	"composer":  "Packagist",
	"packagist": "Packagist",
	"gem":       "RubyGems",
	"rubygems":  "RubyGems",
}

// OSV ecosystem name -> canonical shorthand prefix
var prefixes = map[string]string{
	"npm": "npm", "PyPI": "pypi", "Go": "go", "crates.io": "cargo",
	"Maven": "maven", "NuGet": "nuget", "Packagist": "composer", "RubyGems": "gem",
}

// IsPackageShorthand reports whether s starts with a known package prefix
// such as "npm:".
func IsPackageShorthand(s string) bool {
	prefix, _, ok := strings.Cut(s, ":")
	_, known := ecosystems[strings.ToLower(prefix)]
	return ok && known
}

// ParsePackage parses "npm:next", "pypi:Django" or "maven:group:artifact".
// Only the first colon separates prefix and name.
func ParsePackage(s string) (Package, error) {
	prefix, name, ok := strings.Cut(strings.TrimSpace(s), ":")
	eco, known := ecosystems[strings.ToLower(prefix)]
	if !ok || !known {
		return Package{}, fmt.Errorf("package %q: want <ecosystem>:<name>, ecosystem one of npm, pypi, go, cargo, maven, nuget, composer, gem", s)
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return Package{}, fmt.Errorf("package %q: missing name", s)
	}
	return Package{Ecosystem: eco, Name: NormalizePackageName(eco, name)}, nil
}

// String returns the shorthand form, e.g. "npm:next".
func (p Package) String() string {
	prefix, ok := prefixes[p.Ecosystem]
	if !ok {
		prefix = strings.ToLower(p.Ecosystem)
	}
	return prefix + ":" + p.Name
}

var pypiSeparators = regexp.MustCompile(`[-_.]+`)

// NormalizePackageName makes names comparable with OSV records: PyPI names
// follow PEP 503 (lowercase, runs of -_. become -); npm, NuGet and Packagist
// names are case-insensitive and lowercased; other ecosystems are
// case-sensitive and kept as they are.
func NormalizePackageName(ecosystem, name string) string {
	name = strings.TrimSpace(name)
	switch ecosystem {
	case "PyPI":
		return pypiSeparators.ReplaceAllString(strings.ToLower(name), "-")
	case "npm", "NuGet", "Packagist":
		return strings.ToLower(name)
	}
	return name
}

// KEVMatch reports whether a KEV identifier ("Vendor" or "Vendor/Product")
// matches a KEV entry's vendorProject and product. Case-insensitive, exact.
func KEVMatch(ident, vendor, product string) bool {
	v, p, hasProduct := strings.Cut(ident, "/")
	if !strings.EqualFold(strings.TrimSpace(v), strings.TrimSpace(vendor)) {
		return false
	}
	return !hasProduct || strings.EqualFold(strings.TrimSpace(p), strings.TrimSpace(product))
}
