// Package registry holds the curated technology entries, one YAML file per
// technology in entries/, embedded into the binary.
package registry

import (
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"

	"go.yaml.in/yaml/v3"

	"github.com/0xandi/foghorn/internal/security"
)

//go:embed entries/*.yaml
var files embed.FS

// all parses the embedded entries once and caches the result.
var all = sync.OnceValues(func() ([]security.Technology, error) { return load(files) })

// All parses every embedded entry with strict decoding (unknown fields are
// errors), validates it with security.Technology.Validate(false), checks that the
// id equals the file name without .yaml, and returns them sorted by id.
func All() ([]security.Technology, error) {
	techs, err := all()
	return slices.Clone(techs), err
}

// Get returns the registry entry with the given id.
func Get(id string) (security.Technology, bool) {
	techs, _ := all()
	for _, t := range techs {
		if t.ID == id {
			return t, true
		}
	}
	return security.Technology{}, false
}

// Shorthand turns a watch-list shorthand into a technology without a
// registry entry:
//
//	"npm:next"        -> {ID: "npm:next", Name: "next (npm)", Packages: ["npm:next"]}
//	"vendor:Fortinet" -> {ID: "vendor:Fortinet", Name: "Fortinet", KEV: ["Fortinet"]}
//	"vendor:Fortinet/FortiOS" -> {ID: "vendor:Fortinet/FortiOS", Name: "Fortinet FortiOS", KEV: ["Fortinet/FortiOS"]}
//
// ok is false when s has no known prefix. Package ids use the canonical
// shorthand from security.Package.String.
func Shorthand(s string) (t security.Technology, ok bool, err error) {
	prefix, rest, found := strings.Cut(s, ":")
	switch {
	case security.IsPackageShorthand(s):
		p, err := security.ParsePackage(s)
		if err != nil {
			return t, true, err
		}
		id := p.String()
		return security.Technology{ID: id, Name: p.Name + " (" + p.Ecosystem + ")", Packages: []string{id}}, true, nil
	case found && strings.EqualFold(prefix, "vendor"):
		vendor, product, hasProduct := strings.Cut(rest, "/")
		vendor, product = strings.TrimSpace(vendor), strings.TrimSpace(product)
		if vendor == "" || (hasProduct && product == "") {
			return t, true, fmt.Errorf("%q: want vendor:<Vendor> or vendor:<Vendor>/<Product> as written in CISA KEV", s)
		}
		kev, name := vendor, vendor
		if hasProduct {
			kev, name = vendor+"/"+product, vendor+" "+product
		}
		return security.Technology{ID: "vendor:" + kev, Name: name, KEV: []string{kev}}, true, nil
	}
	return t, false, nil
}

// Resolve maps watch-list ids to technologies. Lookup order: own
// technologies (from foghorn.yaml) by id, registry entries by id, then
// shorthands. Unknown ids are reported in errs (one error per id, naming
// it); duplicates are returned once. Order follows the watch list.
func Resolve(watch []string, custom []security.Technology) (techs []security.Technology, errs []error) {
	if _, err := all(); err != nil {
		errs = append(errs, err) // otherwise every registry id would look unknown
	}
	asked := map[string]bool{} // watch ids already handled
	added := map[string]bool{} // technology ids already returned
	for _, id := range watch {
		if asked[id] {
			continue
		}
		asked[id] = true
		t, err := lookup(id, custom)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !added[t.ID] {
			added[t.ID] = true
			techs = append(techs, t)
		}
	}
	return techs, errs
}

func lookup(id string, custom []security.Technology) (security.Technology, error) {
	for _, t := range custom {
		if t.ID == id {
			return t, nil
		}
	}
	if t, ok := Get(id); ok {
		return t, nil
	}
	t, ok, err := Shorthand(id)
	if err != nil {
		return t, err
	}
	if !ok {
		return t, fmt.Errorf("unknown technology %q: not in the registry or your own technologies, and not a shorthand like npm:next or vendor:Fortinet", id)
	}
	return t, nil
}

// load reads and checks every entries/*.yaml file in fsys.
func load(fsys fs.FS) ([]security.Technology, error) {
	names, err := fs.Glob(fsys, "entries/*.yaml")
	if err != nil {
		return nil, err
	}
	var techs []security.Technology
	for _, name := range names {
		t, err := parse(fsys, name)
		if err != nil {
			return nil, fmt.Errorf("registry entry %s: %w", path.Base(name), err)
		}
		techs = append(techs, t)
	}
	slices.SortFunc(techs, func(a, b security.Technology) int { return strings.Compare(a.ID, b.ID) })
	return techs, nil
}

func parse(fsys fs.FS, name string) (security.Technology, error) {
	var t security.Technology
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		return t, err
	}
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&t); err != nil {
		return t, err
	}
	if err := t.Validate(false); err != nil {
		return t, err
	}
	if want := strings.TrimSuffix(path.Base(name), ".yaml"); t.ID != want {
		return t, fmt.Errorf("id %q must match the file name %s.yaml", t.ID, want)
	}
	return t, nil
}
