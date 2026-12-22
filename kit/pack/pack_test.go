package pack

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/0xandi/foghorn/kit/core"
)

var flavour = &core.Flavour{Kinds: []core.Choice{{Value: "gig"}, {Value: "residency"}}}

func TestParse(t *testing.T) {
	p, err := Parse([]byte(`name: Example pack
searches:
  - name: " Storm notices "
    words: [storm*, storm*]
    kinds: [gig]
    sources: [Example board]
  - {name: Quiet, words: [calm], no_amount: false, notify: never}
sources:
  - {type: rss, name: Example board, url: "https://board.example/feed", kind: gig}
  - {type: mail, name: Mail, url: "imaps://mail.example/INBOX", user: "${U}", password: "${P}", from: [a@b.example]}
`), flavour)
	if err != nil {
		t.Fatal(err)
	}
	s := p.Searches[0]
	if p.Name != "Example pack" || len(p.Sources) != 2 || s.Name != "Storm notices" || !slices.Equal(s.Words, []string{"storm*"}) ||
		!s.NoAmount || s.Notify != core.NotifySummary || !slices.Equal(s.Sources, []string{"Example board"}) {
		t.Errorf("pack %+v", p)
	}
	if q := p.Searches[1]; q.NoAmount || q.Notify != core.NotifyNever {
		t.Errorf("second search %+v", q)
	}
}

func TestParseRefuses(t *testing.T) {
	for in, want := range map[string]string{
		"":                                                             "empty",
		"name: x":                                                      "no searches and no sources",
		"nmae: x":                                                      "nmae",
		"searches: [{name: a, wrods: []}]":                             "wrods",
		"searches: [{name: a, managed: x}]":                            "managed",
		"searches: [{name: a, as_rated: true}]":                        "as_rated",
		"searches: [{name: a, subjects: [x]}]":                         "subjects",
		"searches: [{words: [a]}]":                                     "needs a name",
		"searches: [{name: a}, {name: A}]":                             "comes twice",
		"searches: [{name: a, notify: loud}]":                          `notify "loud"`,
		"searches: [{name: a, kinds: [job]}]":                          `unknown value "job"`,
		"searches: [{name: a, stages: [open]}]":                        `unknown value "open"`,
		"searches: [{name: a, min_days: -1}]":                          "negative",
		"searches: [{name: a, words: ['*']}]":                          "search 1",
		"searches: [{name: a}]\n---\nname: b":                          "one YAML document",
		"sources: [{type: exec, command: [ls]}]":                       "command sources are not allowed",
		"sources: [{type: rss, url: 'https://b.example/', kind: job}]": `unknown kind "job"`,
		"sources: [{type: rss, url: 'https://me:hidden@b.example/'}]":  "must not hold a user",
		"sources: [{type: mail, url: 'imaps://m.example/INBOX', user: '${U}', password: hidden, from: [a@b.example]}]": "one ${NAME}",
		"sources: [{type: mail, url: 'imaps://m.example/INBOX', user: hidden, password: '${P}', from: [a@b.example]}]": "one ${NAME}",
	} {
		_, err := Parse([]byte(in), flavour)
		if err == nil || !strings.Contains(err.Error(), want) || strings.Contains(err.Error(), "hidden") {
			t.Errorf("%s: %v, want %q", in, err, want)
		}
	}
}

func TestBuiltin(t *testing.T) {
	fsys := fstest.MapFS{"storms.yaml": {Data: []byte("built-in")}, "README.md": {}}
	if names, err := Names(fsys); err != nil || !slices.Equal(names, []string{"storms"}) {
		t.Errorf("Names = %v, %v", names, err)
	}
	file := func(name string) ([]byte, error) { return nil, errors.New("file " + name) }
	if data, err := Read(fsys, "storms", file); err != nil || string(data) != "built-in" {
		t.Errorf("built-in: %q, %v", data, err)
	}
	for _, name := range []string{"storms.yaml", "../storms", "other"} {
		if _, err := Read(fsys, name, file); err == nil || err.Error() != "file "+name {
			t.Errorf("%s: %v", name, err)
		}
	}
}
