package registry

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/0xandi/foghorn/internal/security"
)

func TestAllLoadsEmbeddedEntries(t *testing.T) {
	techs, err := All()
	if err != nil {
		t.Fatal(err)
	}
	if len(techs) == 0 {
		t.Fatal("no registry entries")
	}
	if !slices.IsSortedFunc(techs, func(a, b security.Technology) int { return strings.Compare(a.ID, b.ID) }) {
		t.Error("entries are not sorted by id")
	}
	if _, ok := Get("railway"); !ok {
		t.Error(`Get("railway") found nothing`)
	}
	if _, ok := Get("no-such-thing"); ok {
		t.Error(`Get("no-such-thing") found something`)
	}
}

func TestLoadRejectsBadEntries(t *testing.T) {
	tests := []struct {
		name, file, data, want string
	}{
		{"unknown field", "a.yaml", "id: a\nname: A\nkev: [A]\nhomepage: x\n", "homepage"},
		{"exec source", "a.yaml", "id: a\nname: A\nsources:\n  - type: exec\n    command: [echo]\n", "exec"},
		{"id differs from file", "b.yaml", "id: a\nname: A\nkev: [A]\n", "file name"},
		{"no sources", "a.yaml", "id: a\nname: A\n", "at least one"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := fstest.MapFS{"entries/" + tt.file: {Data: []byte(tt.data)}}
			_, err := load(fsys)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tt.want)
			}
		})
	}
}

func TestShorthand(t *testing.T) {
	tests := []struct {
		in      string
		want    security.Technology
		ok, err bool
	}{
		{"npm:next", security.Technology{ID: "npm:next", Name: "next (npm)", Packages: []string{"npm:next"}}, true, false},
		{"pypi:Django_Rest", security.Technology{ID: "pypi:django-rest", Name: "django-rest (PyPI)", Packages: []string{"pypi:django-rest"}}, true, false},
		{"crates:serde", security.Technology{ID: "cargo:serde", Name: "serde (crates.io)", Packages: []string{"cargo:serde"}}, true, false},
		{"maven:org.apache:log4j", security.Technology{ID: "maven:org.apache:log4j", Name: "org.apache:log4j (Maven)", Packages: []string{"maven:org.apache:log4j"}}, true, false},
		{"vendor:Fortinet", security.Technology{ID: "vendor:Fortinet", Name: "Fortinet", KEV: []string{"Fortinet"}}, true, false},
		{"vendor:Fortinet/FortiOS", security.Technology{ID: "vendor:Fortinet/FortiOS", Name: "Fortinet FortiOS", KEV: []string{"Fortinet/FortiOS"}}, true, false},
		{"npm:", security.Technology{}, true, true},
		{"vendor:", security.Technology{}, true, true},
		{"vendor:Fortinet/", security.Technology{}, true, true},
		{"railway", security.Technology{}, false, false},
		{"vendor", security.Technology{}, false, false},
		{"debian:openssl", security.Technology{}, false, false},
	}
	for _, tt := range tests {
		t.Run(tt.in, func(t *testing.T) {
			got, ok, err := Shorthand(tt.in)
			if ok != tt.ok || (err != nil) != tt.err {
				t.Fatalf("ok, err = %v, %v; want ok %v, error %v", ok, err, tt.ok, tt.err)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestResolve(t *testing.T) {
	own := []security.Technology{
		{ID: "railway", Name: "My Railway", KEV: []string{"Railway"}}, // overrides the registry entry
		{ID: "acme", Name: "Acme", KEV: []string{"Acme"}},
	}
	watch := []string{"acme", "npm:next", "railway", "nope", "vendor:Fortinet", "npm:Next", "acme", "nope", "npm:"}
	techs, errs := Resolve(watch, own)

	var ids []string
	for _, tt := range techs {
		ids = append(ids, tt.ID)
	}
	wantIDs := []string{"acme", "npm:next", "railway", "vendor:Fortinet"}
	if !slices.Equal(ids, wantIDs) {
		t.Errorf("ids = %v, want %v", ids, wantIDs)
	}
	if techs[2].Name != "My Railway" {
		t.Errorf("railway resolved to %q, want the own technology", techs[2].Name)
	}
	if len(errs) != 2 {
		t.Fatalf("errs = %v, want one for nope and one for npm:", errs)
	}
	if !strings.Contains(errs[0].Error(), `"nope"`) || !strings.Contains(errs[1].Error(), `"npm:"`) {
		t.Errorf("errs = %v, want them to name the ids", errs)
	}
}

func TestResolveUsesRegistry(t *testing.T) {
	techs, errs := Resolve([]string{"railway"}, nil)
	if len(errs) != 0 || len(techs) != 1 {
		t.Fatalf("techs %v, errs %v", techs, errs)
	}
	if want, _ := Get("railway"); !reflect.DeepEqual(techs[0], want) {
		t.Errorf("got %+v, want the registry entry", techs[0])
	}
}
