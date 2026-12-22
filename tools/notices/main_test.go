package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const root = "../.."

// TestNoticesCurrent is the licence check of CI: it fails on a missing or
// unsuitable licence and when THIRD_PARTY_NOTICES.md is out of date.
func TestNoticesCurrent(t *testing.T) {
	// Read here so that a cached result ends with a change of the modules.
	for _, f := range []string{"go.mod", "go.sum"} {
		if _, err := os.ReadFile(filepath.Join(root, f)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := generate(root, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile(filepath.Join(root, "THIRD_PARTY_NOTICES.md"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != unix(want) {
		t.Error("THIRD_PARTY_NOTICES.md is out of date: go run ./tools/notices")
	}
	for _, s := range []string{
		"| Go standard library and runtime |  | BSD-3-Clause |",
		"kit/web/static/fonts |  | OFL-1.1 |",
		"kit/web/static/htmx |  | 0BSD |",
		"BSD-3-Clause (chosen: edl-v10) |",
		"github.com/inconshreveable/mousetrap", // linked on Windows only
	} {
		if !strings.Contains(string(got), s) {
			t.Errorf("no %q", s)
		}
	}
	if strings.Contains(string(got), "Eclipse Public License") {
		t.Error("the EPL is in the file, though the EDL is chosen")
	}
}

func TestClassify(t *testing.T) {
	const (
		mit = "Permission is hereby granted, free of charge, to any person obtaining a\ncopy of this software"
		bsd = "Redistribution and use in source and binary forms, with or without\nmodification, are permitted"
	)
	for _, c := range []struct{ name, file, text, want, err string }{
		{"m", "LICENSE", mit, "MIT", ""},
		{"m", "LICENSE", bsd, "BSD-2-Clause", ""},
		{"m", "LICENSE", bsd + " ... to endorse or promote products derived from", "BSD-3-Clause", ""},
		{"m", "LICENSE", bsd + " All advertising materials mentioning features", "", "BSD-4-Clause"},
		{"m", "LICENSE", "GNU AFFERO GENERAL PUBLIC LICENSE", "", "AGPL"},
		{"m", "LICENSE", mit + " Mozilla Public License", "", "MPL-2.0"},
		{"m", "LICENSE", "All rights reserved.", "", "not known"},
		{"m", "NOTICE", "Copyright 2020 Somebody", "", "no licence found"},
		{"modernc.org/sqlite", "LICENSE-3RD-PARTY.md", mit + " Mozilla Public License", "", "MPL-2.0"},
		{"m", "", "", "", "no licence found"},
	} {
		comp := &component{name: c.name, files: map[string]string{}}
		if c.file != "" {
			comp.files[c.file] = c.text
		}
		err := comp.classify()
		if c.err == "" && (err != nil || strings.Join(comp.licences, ",") != c.want) {
			t.Errorf("%q: got %v, %v, want %s", c.text, comp.licences, err, c.want)
		}
		if c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)) {
			t.Errorf("%q: got error %v, want %s", c.text, err, c.err)
		}
	}
}

func TestCovered(t *testing.T) {
	files := []string{"static/fonts/a.woff2", "static/fonts/OFL.txt", "static/htmx.min.js", "static/htmx/LICENSE.txt", "static/other.min.js"}
	for asset, want := range map[string]bool{files[0]: true, files[2]: true, files[4]: false} {
		if covered(asset, files) != want {
			t.Errorf("covered(%s) = %v", asset, !want)
		}
	}
}
