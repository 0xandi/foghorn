// Package config reads and edits an app's YAML file, the only file a user
// edits. Settings are the keys every app has; an app embeds them in a struct
// with its own keys. Edits made by the CLI and web page keep the user's
// comments.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"go.yaml.in/yaml/v3"

	"github.com/0xandi/foghorn/kit/core"
)

// Defaults applied by Load when a field is empty.
const (
	DefaultInterval = 30 * time.Minute
	DefaultDigestAt = "08:00"
	DefaultListen   = "127.0.0.1:8484"
)

// Settings are the keys every app's file has. The database defaults to
// "<base>.db" (core.App.BaseName), or to "<old base>.db" beside the config file
// when only that one exists. Embed Settings in a struct with the app's own keys and load
// that with Load:
//
//	type Config struct {
//		config.Settings `yaml:",inline"`
//		Watch           []string `yaml:"watch"`
//	}
type Settings struct {
	Path     string        `yaml:"-"`                   // file it was loaded from
	Database string        `yaml:"database,omitempty"`  // relative to the config file's directory
	Interval time.Duration `yaml:"interval,omitempty"`  // poll interval, minimum 1m
	DigestAt string        `yaml:"digest_at,omitempty"` // local "HH:MM"; "off" disables the digest
	PingURL  string        `yaml:"ping_url,omitempty"`  // http(s) URL requested after every poll (dead man's switch); ${ENV_VAR} expanded by ExpandEnv
	Notify   Notify        `yaml:"notify"`
	Web      Web           `yaml:"web"`

	command string // core.App.Command, for messages
}

// File is a pointer to a struct that embeds Settings.
type File interface{ settings() *Settings }

func (c *Settings) settings() *Settings { return c }

// Notify lists notification URLs per level. http(s) URLs receive JSON; all
// other URLs are Shoutrrr URLs. ${ENV_VAR} references are expanded by
// ExpandEnv.
type Notify struct {
	Alert  []string `yaml:"alert,omitempty"`
	Digest []string `yaml:"digest,omitempty"`
}

// Web configures the web page that the serve command serves.
type Web struct {
	Listen string `yaml:"listen,omitempty"` // "off" disables the page
	Token  string `yaml:"token,omitempty"`  // required when Listen is not a loopback address; ${ENV_VAR} expanded by ExpandEnv
}

// Load reads the file at path into c, applies defaults, and validates the
// Settings: Interval >= 1m, DigestAt is "HH:MM" or "off", Web.Listen is
// host:port or "off" and has a token unless it is a loopback address. Keys
// that c does not have are errors that name the key. It does not expand
// ${ENV_VAR} (see ExpandEnv), so commands that send nothing work without the
// secrets. The app checks its own keys afterwards.
func Load(path string, app core.App, c File) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(c); err != nil && !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s: %w", path, err)
	}
	s := c.settings()
	s.Path, s.command = path, app.Command
	s.applyDefaults(app)
	if err := s.validate(); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// DatabasePath returns Database resolved against the config file's directory.
func (c *Settings) DatabasePath() string {
	if filepath.IsAbs(c.Database) {
		return c.Database
	}
	return filepath.Join(filepath.Dir(c.Path), c.Database)
}

func (c *Settings) applyDefaults(app core.App) {
	if c.Database == "" {
		c.Database = app.BaseName() + ".db"
		if old := app.OldBase + ".db"; app.OldBase != "" && c.beside(old) && !c.beside(c.Database) {
			c.Database = old
		}
	}
	if c.Interval == 0 {
		c.Interval = DefaultInterval
	}
	if c.DigestAt == "" {
		c.DigestAt = DefaultDigestAt
	}
	if c.Web.Listen == "" {
		c.Web.Listen = DefaultListen
	}
}

// beside reports whether there is a file name in the config file's directory.
func (c *Settings) beside(name string) bool {
	_, err := os.Stat(filepath.Join(filepath.Dir(c.Path), name))
	return err == nil
}

func (c *Settings) validate() error {
	if c.Interval < time.Minute {
		return fmt.Errorf("interval %s is too short (minimum 1m)", c.Interval)
	}
	if c.DigestAt != "off" {
		if _, err := time.Parse("15:04", c.DigestAt); err != nil {
			return fmt.Errorf("digest_at %q: want HH:MM (24-hour) or off", c.DigestAt)
		}
	}
	if c.Web.Listen != "off" {
		host, _, err := net.SplitHostPort(c.Web.Listen)
		if err != nil {
			return fmt.Errorf("web.listen %q: want host:port or off", c.Web.Listen)
		}
		if !IsLoopback(host) && c.Web.Token == "" {
			return fmt.Errorf("web.listen %q is reachable from other machines: set web.token", c.Web.Listen)
		}
	}
	return nil
}

// IsLoopback reports whether host (no port) is localhost, in any case, or a
// loopback IP address.
func IsLoopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// ExpandEnv expands ${VAR} in the notify URLs, ping_url and the web token,
// then checks that ping_url, if set, is an http or https URL. Only the
// commands that use them call it (serve, poll, test-notify). An unset
// variable is an error naming the file and the variable, never a value; a
// bad ping_url is an error that does not show the URL.
func (c *Settings) ExpandEnv() (err error) {
	for i := range c.Notify.Alert {
		if c.Notify.Alert[i], err = expand(c.Notify.Alert[i]); err != nil {
			return fmt.Errorf("%s: notify.alert entry %d: %w", c.Path, i+1, err)
		}
	}
	for i := range c.Notify.Digest {
		if c.Notify.Digest[i], err = expand(c.Notify.Digest[i]); err != nil {
			return fmt.Errorf("%s: notify.digest entry %d: %w", c.Path, i+1, err)
		}
	}
	if c.Web.Token, err = expand(c.Web.Token); err != nil {
		return fmt.Errorf("%s: web.token: %w", c.Path, err)
	}
	if c.PingURL, err = expand(c.PingURL); err != nil {
		return fmt.Errorf("%s: ping_url: %w", c.Path, err)
	}
	if c.PingURL != "" {
		u, err := url.Parse(c.PingURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("%s: ping_url: want an http or https URL", c.Path)
		}
	}
	return nil
}

// MinTokenLength is the shortest web.token accepted, in characters.
const MinTokenLength = 16

// CheckToken returns an error when token is set but shorter than
// MinTokenLength characters. An empty token is fine: the page then listens
// on loopback only. The error never contains the token.
func CheckToken(token string) error {
	if token != "" && utf8.RuneCountInString(token) < MinTokenLength {
		return fmt.Errorf("web.token is shorter than %d characters: use a long random value, for example the output of openssl rand -hex 16", MinTokenLength)
	}
	return nil
}

// CheckExecPermissions returns an error when one of the sources is an exec
// source and users other than the app's could change the file: the file is
// writable by group or others, or its directory is and has no sticky bit,
// or the file or its directory belongs to another user than the one
// running the app and root. Commands run as that user, so whoever can edit
// the file can run commands. Symlinks are followed; the directories of the
// link and of its target are both checked. Windows has no such mode bits
// and is not checked.
func (c *Settings) CheckExecPermissions(srcs ...core.Source) error {
	if runtime.GOOS == "windows" || !slices.ContainsFunc(srcs, func(s core.Source) bool { return s.Type == "exec" }) {
		return nil
	}
	target, err := filepath.EvalSymlinks(c.Path)
	if err != nil {
		return err
	}
	for _, p := range []string{c.Path, filepath.Dir(c.Path), filepath.Dir(target)} {
		info, err := os.Stat(p)
		if err != nil {
			return err
		}
		mode := info.Mode()
		if mode.Perm()&0o022 != 0 && !(mode.IsDir() && mode&os.ModeSticky != 0) {
			return fmt.Errorf("%s has command sources and other users can change it: run chmod go-w %s", c.Path, p)
		}
		if foreignOwner(info) {
			return fmt.Errorf("%s has command sources and %s belongs to another user: chown it to the user that runs %s", c.Path, p, c.command)
		}
	}
	return nil
}

var envRef = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// expand replaces each ${VAR} in s with the variable's value. An unset
// variable is an error that names the variable, never a value.
func expand(s string) (string, error) {
	var missing string
	out := envRef.ReplaceAllStringFunc(s, func(ref string) string {
		name := ref[2 : len(ref)-1]
		v, ok := os.LookupEnv(name)
		if !ok && missing == "" {
			missing = name
		}
		return v
	})
	if missing != "" {
		return "", fmt.Errorf("environment variable %s is not set", missing)
	}
	return out, nil
}
