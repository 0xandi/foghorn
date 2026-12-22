// Package config reads and edits foghorn.yaml: the settings every app has
// (kit/config) and what to watch.
package config

import (
	"fmt"

	"github.com/0xandi/foghorn/internal/security"
	"github.com/0xandi/foghorn/kit/config"
	"github.com/0xandi/foghorn/kit/core"
)

// Config mirrors foghorn.yaml.
type Config struct {
	config.Settings `yaml:",inline"`
	Watch           []string              `yaml:"watch"`                  // registry ids, own technology ids, or shorthands (npm:next, vendor:Fortinet)
	Technologies    []security.Technology `yaml:"technologies,omitempty"` // own entries; override registry entries with the same id
}

// Load reads the file at path like config.Load, and validates the own
// technologies: security.Technology.Validate(true) and unique ids. It does
// not check watch ids against the registry; the registry package does that.
func Load(path string) (*Config, error) {
	c := &Config{}
	if err := config.Load(path, security.App, c); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, t := range c.Technologies {
		if err := t.Validate(true); err != nil {
			return nil, fmt.Errorf("%s: technologies: %w", path, err)
		}
		if seen[t.ID] {
			return nil, fmt.Errorf("%s: technologies: id %q is defined more than once", path, t.ID)
		}
		seen[t.ID] = true
	}
	return c, nil
}

// CheckExecPermissions is Settings.CheckExecPermissions for the sources of
// the file's own technologies.
func (c *Config) CheckExecPermissions() error {
	var srcs []core.Source
	for _, t := range c.Technologies {
		srcs = append(srcs, t.Sources...)
	}
	return c.Settings.CheckExecPermissions(srcs...)
}
