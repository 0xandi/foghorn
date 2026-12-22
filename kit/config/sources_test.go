package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/0xandi/foghorn/kit/core"
)

// appConfig is the file of a made-up app that lists sources of its own.
type appConfig struct {
	Settings `yaml:",inline"`
	Sources  `yaml:",inline"`
}

func mailSrc(from ...string) core.Source {
	return core.Source{Type: "mail", Name: "Alerts " + strings.Join(from, ""), URL: "imaps://mail.example.net/INBOX", User: "${MAIL_USER}", Password: "${MAIL_PASSWORD}", From: from}
}

func TestCheckSources(t *testing.T) {
	page := core.Source{Type: "page", Name: "Example Org", Scope: core.ScopeOrganisation, URL: "https://example.org/calls/"}
	feed := core.Source{Type: "rss", URL: "https://board.example/feed.xml"}
	ok := []core.Source{page, feed, mailSrc("a@board.example"), mailSrc("b@board.example")}
	if err := CheckSources(ok, false, nil); err != nil {
		t.Fatal(err)
	}
	exec := core.Source{Type: "exec", Command: []string{"/bin/true"}}
	if err := CheckSources([]core.Source{exec}, true, nil); err != nil {
		t.Errorf("exec allowed: %v", err)
	}
	for name, tc := range map[string]struct {
		srcs []core.Source
		want string
	}{
		"exec":         {[]core.Source{exec}, "source 1: command sources are not allowed here"},
		"invalid":      {[]core.Source{feed, {Type: "page", URL: "ftp://x.example/"}}, "source 2: page needs an http(s) url"},
		"same key":     {[]core.Source{feed, {Type: "rss", Name: "Other", URL: feed.URL}}, "source 2 is the same as source 1"},
		"same from":    {[]core.Source{mailSrc("b@x.example", "a@x.example"), {Type: "mail", Name: "Other", URL: "imaps://mail.example.net/INBOX", User: "${MAIL_USER}", Password: "${P}", From: []string{"A@x.example", "b@x.example"}}}, "source 2 is the same as source 1"},
		"same name":    {[]core.Source{page, {Type: "rss", Name: "example org", URL: "https://other.example/feed"}}, `sources 1 and 2 are both named "example org"`},
		"same host":    {[]core.Source{feed, {Type: "page", URL: "https://board.example/list/"}}, `both named "board.example"`},
		"bad password": {[]core.Source{{Type: "mail", URL: "imaps://m.example/INBOX", User: "u", Password: "plain", From: []string{"a@b.example"}}}, "password must be one ${NAME}"},
	} {
		err := CheckSources(tc.srcs, false, nil)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
		if err != nil && strings.Contains(err.Error(), "https://") {
			t.Errorf("%s: error shows a URL: %v", name, err)
		}
	}
}

func TestExpandSource(t *testing.T) {
	t.Setenv("MAIL_USER", "me@example.net")
	t.Setenv("MAIL_PASSWORD", "s3cret")
	s, err := ExpandSource(mailSrc("a@board.example"))
	if err != nil || s.User != "me@example.net" || s.Password != "s3cret" {
		t.Errorf("ExpandSource = %+v, %v", s, err)
	}
	src := mailSrc("a@board.example")
	src.Password = "${NOT_SET_ANYWHERE}"
	_, err = ExpandSource(src)
	if err == nil || err.Error() != "the environment variable NOT_SET_ANYWHERE is not set" {
		t.Errorf("unset: %v", err)
	}
	plain := core.Source{Type: "mail", User: "plain-user"}
	if s, err := ExpandSource(plain); err != nil || s.User != "plain-user" {
		t.Errorf("plain user: %+v, %v", s, err)
	}
}

func TestAddSource(t *testing.T) {
	path := write(t, `# my sources
sources:
  - type: rss # the board
    name: Example Board
    url: https://board.example/feed.xml

  # more below
`)
	page := core.Source{Type: "page", Name: "Example Org", Scope: core.ScopeOrganisation, URL: "https://example.org/calls/"}
	if err := AddSource(path, page, nil); err != nil {
		t.Fatal(err)
	}
	got := read(t, path)
	want := `# my sources
sources:
  - type: rss # the board
    name: Example Board
    url: https://board.example/feed.xml

  - type: page
    name: Example Org
    scope: organisation
    url: https://example.org/calls/
# more below
`
	if got != want {
		t.Errorf("file:\n%s\nwant:\n%s", got, want)
	}
	c := &appConfig{}
	if err := Load(path, testApp, c); err != nil {
		t.Fatal(err)
	}
	if n := len(c.Sources.Sources); n != 2 || c.Sources.Sources[1].Key("x") != page.Key("x") || c.Sources.Sources[1].Scope != page.Scope {
		t.Errorf("loaded %+v", c.Sources.Sources)
	}
	if err := CheckSources(c.Sources.Sources, false, nil); err != nil {
		t.Error(err)
	}

	for name, tc := range map[string]struct {
		src  core.Source
		want string
	}{
		"same address": {core.Source{Type: "page", Name: "Again", URL: "https://example.org/calls/"}, "Example Org reads this address already"},
		"same name":    {core.Source{Type: "rss", Name: "example board", URL: "https://x.example/feed"}, "a source named Example Board exists already"},
		"invalid":      {core.Source{Type: "page", Name: "Bad", URL: "not a url"}, "page needs an http(s) url"},
		"exec":         {core.Source{Type: "exec", Command: []string{"/bin/true"}}, "config file only"},
	} {
		if err := AddSource(path, tc.src, nil); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
	if read(t, path) != want {
		t.Error("a refused source changed the file")
	}

	// A file without sources gets the list.
	path = write(t, "interval: 1h\n")
	if err := AddSource(path, mailSrc("a@board.example"), nil); err != nil {
		t.Fatal(err)
	}
	if got, want := read(t, path), `interval: 1h
sources:
  - type: mail
    name: Alerts a@board.example
    url: imaps://mail.example.net/INBOX
    user: ${MAIL_USER}
    password: ${MAIL_PASSWORD}
    from: [a@board.example]
`; got != want {
		t.Errorf("file:\n%s\nwant:\n%s", got, want)
	}
}

func TestSourceKind(t *testing.T) {
	kinds := []core.Choice{{Value: "gig"}, {Value: "residency"}}
	src := core.Source{Type: "rss", Name: "Board", Kind: "gig", URL: "https://board.example/feed"}
	if err := CheckSources([]core.Source{src}, false, kinds); err != nil {
		t.Error(err)
	}
	for want, ks := range map[string][]core.Choice{"sources have no kind here": nil, `unknown kind "gig" (want one of: job)`: {{Value: "job"}}} {
		if err := CheckSources([]core.Source{src}, false, ks); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("CheckSources: %v, want %q", err, want)
		}
		if err := AddSource("nowhere.yaml", src, ks); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("AddSource: %v, want %q", err, want)
		}
	}
	path := write(t, "sources: [] # mine\n")
	if err := AddSource(path, src, kinds); err != nil {
		t.Fatal(err)
	}
	if got := read(t, path); !strings.Contains(got, "type: rss") || !strings.Contains(got, "kind: gig") || strings.Index(got, "type:") > strings.Index(got, "kind:") || strings.Index(got, "kind:") > strings.Index(got, "name:") {
		t.Errorf("file:\n%s", got)
	}

	// Several are added together or not at all.
	before := read(t, path)
	other := core.Source{Type: "rss", Name: "Other", URL: "https://other.example/feed"}
	if err := AddSources(path, []core.Source{other, src}, kinds); err == nil || read(t, path) != before {
		t.Errorf("err %v, file:\n%s", err, read(t, path))
	}
}

// The database is named after Base, or after OldBase when only that file is
// there; the config file has the last word.
func TestDatabaseOldBase(t *testing.T) {
	app := core.App{Name: "Testapp", Command: "testapp-cmd", Base: "testapp", OldBase: "older"}
	for _, tc := range []struct {
		files      []string
		yaml, want string
	}{
		{nil, "", "testapp.db"},
		{[]string{"older.db"}, "", "older.db"},
		{[]string{"older.db", "testapp.db"}, "", "testapp.db"},
		{[]string{"older.db"}, "database: mine.db\n", "mine.db"},
	} {
		dir := t.TempDir()
		for name, data := range map[string]string{"c.yaml": "interval: 1h\n" + tc.yaml} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		for _, f := range tc.files {
			if err := os.WriteFile(filepath.Join(dir, f), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		c := &Config{}
		if err := Load(filepath.Join(dir, "c.yaml"), app, c); err != nil {
			t.Fatal(err)
		}
		if got := c.DatabasePath(); got != filepath.Join(dir, tc.want) {
			t.Errorf("%v %q: database %s, want %s", tc.files, tc.yaml, got, tc.want)
		}
	}
}
