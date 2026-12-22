package security

import (
	"testing"

	"github.com/0xandi/foghorn/kit/core"
)

func TestParsePackage(t *testing.T) {
	cases := map[string]string{
		"npm:next":                             "npm:next",
		"npm:@Railway/CLI":                     "npm:@railway/cli",
		"pypi:Matrix_Synapse":                  "pypi:matrix-synapse",
		"PyPI:django":                          "pypi:django",
		"crates:tokio":                         "cargo:tokio",
		"nuget:Microsoft.NETCore.App":          "nuget:microsoft.netcore.app",
		"composer:Laravel/Framework":           "composer:laravel/framework",
		"maven:org.apache.logging.log4j:log4j": "maven:org.apache.logging.log4j:log4j",
		"go:github.com/livekit/protocol":       "go:github.com/livekit/protocol",
	}
	for in, want := range cases {
		p, err := ParsePackage(in)
		if err != nil {
			t.Fatalf("%s: %v", in, err)
		}
		if p.String() != want {
			t.Errorf("%s: got %s, want %s", in, p.String(), want)
		}
	}
	for _, bad := range []string{"next", "foo:bar", "npm:", ""} {
		if _, err := ParsePackage(bad); err == nil {
			t.Errorf("%q: expected error", bad)
		}
	}
}

func TestValidate(t *testing.T) {
	ok := Technology{ID: "railway", Name: "Railway", Sources: []core.Source{{Type: "rss", URL: "https://blog.railway.com/rss.xml"}}}
	if err := ok.Validate(false); err != nil {
		t.Fatal(err)
	}
	exec := Technology{ID: "x", Name: "X", Sources: []core.Source{{Type: "exec", Command: []string{"/bin/true"}}}}
	if err := exec.Validate(false); err == nil {
		t.Error("exec must be rejected for registry entries")
	}
	if err := exec.Validate(true); err != nil {
		t.Errorf("exec allowed in local config: %v", err)
	}
	for _, bad := range []Technology{
		{ID: "Bad", Name: "x", KEV: []string{"x"}},
		{ID: "x", KEV: []string{"x"}},
		{ID: "x", Name: "X"},
		{ID: "x", Name: "X", Sources: []core.Source{{Type: "rss", URL: "file:///etc/passwd"}}},
		{ID: "x", Name: "X", Packages: []string{"nope"}},
		{ID: "x", Name: "X", Sources: []core.Source{{Type: "page", URL: "https://x.example/news/"}}},
		{ID: "x", Name: "X", Sources: []core.Source{{Type: "mail", URL: "imaps://mail.x.example/INBOX", User: "u", Password: "${P}", From: []string{"a@x.example"}}}},
	} {
		if err := bad.Validate(true); err == nil {
			t.Errorf("%+v: expected error", bad)
		}
	}
}

func TestValidateRefusesPageAndMail(t *testing.T) {
	tech := Technology{ID: "x", Name: "X", Sources: []core.Source{{Type: "page", URL: "https://x.example/news/"}}}
	if err := tech.Validate(true); err == nil || err.Error() != "technology x: source 1: technologies take rss or exec sources" {
		t.Errorf("err = %v", err)
	}
}

func TestKEVMatch(t *testing.T) {
	if !KEVMatch("fortinet", "Fortinet", "FortiOS") || !KEVMatch("Fortinet/FortiOS", "Fortinet", "fortios") {
		t.Error("expected match")
	}
	if KEVMatch("Fortinet/FortiWeb", "Fortinet", "FortiOS") || KEVMatch("Forti", "Fortinet", "FortiOS") {
		t.Error("unexpected match")
	}
}
