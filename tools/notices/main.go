// Command notices collects the licence texts of everything compiled into the
// binaries: the Go standard library, every linked module, and embedded fonts
// and scripts. It fails when a licence is missing or not on the allow list.
//
//	go run ./tools/notices          # write THIRD_PARTY_NOTICES.md
//	go run ./tools/notices -check   # fail when the file is out of date
//
// A product in its own module runs it from there. The engine's own licence
// is then a matter between its owner and the product, so the product names it:
//
//	go run github.com/0xandi/foghorn/tools/notices -own github.com/0xandi/foghorn
//
// The output depends only on go.mod and the packages, never on the machine.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// targets are the platforms releases are built for. Some modules are linked
// on one of them only.
var targets = []string{"linux/amd64", "linux/arm64", "darwin/amd64", "darwin/arm64", "windows/amd64", "windows/arm64"}

// chosen names the licence file to use for a module that offers a choice.
var chosen = map[string]string{
	// "EPL-2.0 OR BSD-3-Clause", as its source files say. The Eclipse
	// Distribution License is that BSD licence. The EPL is not used: it does
	// not fit the AGPL, nor a closed product.
	"github.com/eclipse/paho.golang": "edl-v10",
}

// reviewed lists files a person has read because the rules below refuse them.
// Such a file is accepted while it still contains the value, a phrase as
// normalize returns it; an empty value leaves the file out.
var reviewed = map[string]string{
	// Quotes the MPL-2.0 for a module that is compiled into nothing.
	"modernc.org/sqlite/LICENSE-3RD-PARTY.md": "no package of theirs is compiled into the library or into its tests they are listed for completeness because tools that read go sum or an sbom generated from the module graph will report them note in particular that the only copyleft adjacent license anywhere in this project mpl 2 0 appears here and only here",
	// The address of a logo that is not in the binary.
	"modernc.org/memory/LICENSE-LOGO": "",
}

// allowed are the licences that fit both the AGPL and a closed product, by a
// phrase of their text as normalize returns it.
var allowed = []struct{ name, phrase string }{
	{"MIT", "permission is hereby granted free of charge to any person obtaining a copy of this software"},
	{"Apache-2.0", "apache license version 2 0"},
	{"BSD-3-Clause", "to endorse or promote products derived from"},
	{"BSD-2-Clause", "redistribution and use in source and binary forms with or without modification are permitted"},
	{"ISC", "with or without fee is hereby granted provided that the above copyright notice"},
	{"0BSD", "with or without fee is hereby granted the software is provided"},
	{"OFL-1.1", "sil open font license version 1 1"},
	{"CC0-1.0", "cc0 1 0 universal"},
	{"Public domain", "dedicated to the public domain"},
	{"Unlicense", "released into the public domain"},
}

// refused are phrases of licences that do not fit one of the two, or need a
// person to read them.
var refused = []struct{ name, phrase string }{
	{"AGPL", "gnu affero general public license"},
	{"GPL", "gnu general public license"},
	{"LGPL", "gnu lesser general public license"},
	{"LGPL", "gnu library general public license"},
	{"MPL-2.0", "mozilla public license"},
	{"EPL", "eclipse public license"},
	{"CDDL", "common development and distribution license"},
	{"EUPL", "european union public licence"},
	{"SSPL", "server side public license"},
	{"BUSL", "business source license"},
	{"Elastic", "elastic license"},
	{"Commons Clause", "commons clause"},
	{"BSD-4-Clause", "all advertising materials mentioning"},
	{"CC BY-NC", "attribution noncommercial"},
	{"CC BY-SA", "attribution sharealike"},
}

var (
	licenceFile = regexp.MustCompile(`(?i)^(un)?(licen[sc]e|copying|copyright|notice|ofl)`)
	noticeFile  = regexp.MustCompile(`(?i)^(copyright|notice)`)
	assetFile   = regexp.MustCompile(`(?i)\.(woff2?|ttf|otf|min\.js|min\.css)$`)
	notAlnum    = regexp.MustCompile(`[^a-z0-9]+`)
)

// pkg is what `go list -json` tells about one package.
type pkg struct {
	ImportPath string
	Dir        string
	Standard   bool
	EmbedFiles []string
	Module     *struct {
		Path, Version, Dir string
		Main               bool
	}
}

// component is one entry of the file: a module or an embedded asset.
type component struct {
	name, version string
	files         map[string]string // name to text
	licences      []string
}

func main() {
	out := flag.String("o", "THIRD_PARTY_NOTICES.md", "the file to write or check")
	check := flag.Bool("check", false, "compare with the file instead of writing it")
	own := flag.String("own", "", "comma-separated modules that belong to the product's owner")
	flag.Parse()
	if err := run(*out, *check, strings.Split(*own, ","), flag.Args()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(out string, check bool, own, patterns []string) error {
	text, err := generate(".", own, patterns)
	if err != nil {
		return err
	}
	if !check {
		return os.WriteFile(out, text, 0o644)
	}
	old, err := os.ReadFile(out)
	if err != nil {
		return err
	}
	if string(text) != unix(old) {
		return fmt.Errorf("%s is out of date: run the command again without -check", out)
	}
	return nil
}

// generate returns the file for the packages patterns name (default ./...)
// in the module at dir.
func generate(dir string, own, patterns []string) ([]byte, error) {
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	var pkgs []pkg
	for _, t := range targets {
		list, err := goList(dir, t, patterns)
		if err != nil {
			return nil, err
		}
		pkgs = append(pkgs, list...)
	}
	std, err := goLicence(dir)
	if err != nil {
		return nil, err
	}
	comps, err := collect(pkgs, own)
	comps = append([]*component{std}, comps...)
	for _, c := range comps {
		err = errors.Join(err, c.classify())
	}
	if err != nil {
		return nil, err
	}
	return render(comps), nil
}

func goList(dir, target string, patterns []string) ([]pkg, error) {
	goos, goarch, _ := strings.Cut(target, "/")
	cmd := exec.Command("go", append([]string{"list", "-deps", "-json=ImportPath,Dir,Standard,EmbedFiles,Module", "--"}, patterns...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+goarch, "CGO_ENABLED=0")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	body, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list for %s: %w\n%s", target, err, stderr.String())
	}
	var list []pkg
	for dec := json.NewDecoder(bytes.NewReader(body)); ; {
		var p pkg
		if err := dec.Decode(&p); err == io.EOF {
			return list, nil
		} else if err != nil {
			return nil, err
		}
		list = append(list, p)
	}
}

// goLicence is the entry of Go itself, whose runtime and standard library are
// in every binary.
func goLicence(dir string) (*component, error) {
	cmd := exec.Command("go", "env", "GOROOT")
	cmd.Dir = dir
	root, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go env GOROOT: %w", err)
	}
	goroot := strings.TrimSpace(string(root))
	body, err := os.ReadFile(filepath.Join(goroot, "LICENSE"))
	if errors.Is(err, os.ErrNotExist) { // Homebrew keeps it one level up
		body, err = os.ReadFile(filepath.Join(goroot, "..", "LICENSE"))
	}
	if err != nil {
		return nil, fmt.Errorf("the licence of Go: %w", err)
	}
	return &component{name: "Go standard library and runtime", files: map[string]string{"LICENSE": unix(body)}}, nil
}

// collect finds the licence files of the modules and embedded assets in pkgs,
// sorted by name. Own modules add only their assets.
func collect(pkgs []pkg, own []string) ([]*component, error) {
	comps := map[string]*component{}
	add := func(name, version, file, from string) error {
		c := comps[name]
		if c == nil {
			c = &component{name: name, version: version, files: map[string]string{}}
			comps[name] = c
		}
		if file == "" || c.files[file] != "" {
			return nil
		}
		body, err := os.ReadFile(from)
		c.files[file] = unix(body)
		return err
	}
	var errs []error
	for _, p := range pkgs {
		if p.Standard || p.Module == nil {
			continue
		}
		for _, f := range p.EmbedFiles {
			if licenceFile.MatchString(path.Base(f)) {
				errs = append(errs, add(p.ImportPath+"/"+path.Dir(f), "", path.Base(f), filepath.Join(p.Dir, f)))
			} else if assetFile.MatchString(f) && !covered(f, p.EmbedFiles) {
				errs = append(errs, fmt.Errorf("%s/%s: no licence file beside it", p.ImportPath, f))
			}
		}
		m := p.Module
		if m.Main || slices.Contains(own, m.Path) {
			continue
		}
		errs = append(errs, add(m.Path, m.Version, "", ""))
		if file := chosen[m.Path]; file != "" {
			errs = append(errs, add(m.Path, m.Version, file, filepath.Join(m.Dir, file)))
			continue
		}
		// A package copied from elsewhere has its licence in its own directory.
		for dir := p.Dir; ; dir = filepath.Dir(dir) {
			entries, err := os.ReadDir(dir)
			errs = append(errs, err)
			rel, err := filepath.Rel(m.Dir, dir)
			errs = append(errs, err)
			for _, e := range entries {
				name := path.Join(filepath.ToSlash(rel), e.Name())
				phrase, known := reviewed[m.Path+"/"+name]
				if e.IsDir() || !licenceFile.MatchString(e.Name()) || strings.HasSuffix(name, ".go") || known && phrase == "" {
					continue
				}
				errs = append(errs, add(m.Path, m.Version, name, filepath.Join(dir, e.Name())))
			}
			if rel == "." || err != nil {
				break
			}
		}
	}
	var list []*component
	for _, name := range sortedKeys(comps) {
		list = append(list, comps[name])
	}
	return list, errors.Join(errs...)
}

// covered reports whether an embedded asset has a licence file in its own
// directory or in the one named after it (htmx.min.js, htmx/LICENSE.txt).
func covered(asset string, files []string) bool {
	stem, _, _ := strings.Cut(path.Base(asset), ".")
	return slices.ContainsFunc(files, func(f string) bool {
		dir := path.Dir(f)
		return licenceFile.MatchString(path.Base(f)) && (dir == path.Dir(asset) || dir == path.Join(path.Dir(asset), stem))
	})
}

// classify names the licences of c, or says why it cannot be shipped.
func (c *component) classify() error {
	var errs []error
	for _, file := range sortedKeys(c.files) {
		text := normalize(c.files[file])
		phrase := reviewed[c.name+"/"+file]
		accepted := phrase != "" && strings.Contains(text, phrase)
		for _, l := range refused {
			if !accepted && strings.Contains(text, l.phrase) {
				errs = append(errs, fmt.Errorf("%s: %s names the %s licence, which is not allowed", c.name, file, l.name))
			}
		}
		var found []string
		for _, l := range allowed {
			// The BSD phrases overlap: the third clause makes it BSD-3-Clause.
			if strings.Contains(text, l.phrase) && !(l.name == "BSD-2-Clause" && slices.Contains(found, "BSD-3-Clause")) {
				found = append(found, l.name)
			}
		}
		if len(found) == 0 && !noticeFile.MatchString(path.Base(file)) {
			errs = append(errs, fmt.Errorf("%s: the licence in %s is not known", c.name, file))
		}
		for _, l := range found {
			if !slices.Contains(c.licences, l) {
				c.licences = append(c.licences, l)
			}
		}
	}
	if len(c.licences) == 0 && len(errs) == 0 {
		errs = append(errs, fmt.Errorf("%s: no licence found", c.name))
	}
	slices.Sort(c.licences)
	return errors.Join(errs...)
}

func render(comps []*component) []byte {
	var b bytes.Buffer
	b.WriteString("# Third-party notices\n\n" +
		"The binaries contain the software below, each part under its own licence. " +
		"Generated by `tools/notices` from the licence files themselves; do not edit.\n\n" +
		"| Component | Version | Licences found |\n|---|---|---|\n")
	for _, c := range comps {
		fmt.Fprintf(&b, "| %s | %s | %s |\n", c.name, c.version, c.label())
	}
	for _, c := range comps {
		fmt.Fprintf(&b, "\n## %s\n", strings.TrimSpace(c.name+" "+c.version))
		for _, file := range sortedKeys(c.files) {
			// Longer than any fence in the texts.
			fmt.Fprintf(&b, "\n%s:\n\n~~~~~~~~text\n%s\n~~~~~~~~\n", file, strings.Trim(c.files[file], "\n"))
		}
	}
	return b.Bytes()
}

func (c *component) label() string {
	if file := chosen[c.name]; file != "" {
		return strings.Join(c.licences, ", ") + " (chosen: " + file + ")"
	}
	return strings.Join(c.licences, ", ")
}

// normalize lowers text and turns everything but letters and digits into
// single spaces, so line breaks, quotes and list marks do not matter.
func normalize(text string) string {
	return notAlnum.ReplaceAllString(strings.ToLower(text), " ")
}

func unix(body []byte) string { return strings.ReplaceAll(string(body), "\r\n", "\n") }

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
