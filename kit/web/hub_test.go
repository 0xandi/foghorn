package web

import (
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Behind a hub every address on a page starts with the product's path.
func TestHubPath(t *testing.T) {
	s := newServer(t)
	s.Token = "a-token-the-hub-replaces"
	s.Hub = Hub{Socket: "x", Path: "/security", Many: true}
	local := regexp.MustCompile(`\s[a-z-]+="(/[^"]*)"`)
	for _, path := range []string{"/", "/results?show=stored", "/favourites", "/searches", "/searches/new", "/sources"} {
		w := serve(s, httptest.NewRequest("GET", "http://foghorn.example"+path, nil))
		if w.Code != 200 {
			t.Fatalf("GET %s: %d", path, w.Code)
		}
		page := w.Body.String()
		for _, m := range local.FindAllStringSubmatch(page, -1) {
			if !strings.HasPrefix(m[1], "/security/") && m[1] != "/" && m[1] != "/logout" && !strings.HasPrefix(m[0], ` value="`) {
				t.Errorf("GET %s: address without the path:%s", path, m[0])
			}
		}
		for _, want := range []string{`href="/" hx-boost="false">All products`, `action="/logout"`, `href="/security/"`, `src="/security/static/app.js"`} {
			if !strings.Contains(page, want) {
				t.Errorf("GET %s lacks %s", path, want)
			}
		}
	}
	r := httptest.NewRequest("POST", "http://foghorn.example/searches/delete", strings.NewReader(url.Values{"id": {"99"}}.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if w := serve(s, r); w.Code != 303 || !strings.HasPrefix(w.Header().Get("Location"), "/security/searches") {
		t.Errorf("redirect: %d %q", w.Code, w.Header().Get("Location"))
	}
	if w := serve(s, httptest.NewRequest("GET", "http://foghorn.example/hub.json", nil)); w.Code != 200 || !strings.Contains(w.Body.String(), `"alerts":`) {
		t.Errorf("status: %d %s", w.Code, w.Body)
	}
	s.Hub = Hub{}
	s.Token = ""
	if w := serve(s, httptest.NewRequest("GET", "http://"+s.Listen+"/hub.json", nil)); w.Code != 404 {
		t.Errorf("status without a hub: %d", w.Code)
	}
}

func TestHubSocket(t *testing.T) {
	dir, err := os.MkdirTemp("", "hub")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	h := Hub{Socket: filepath.Join(dir, "s")}
	ln, err := h.listen()
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if fi, err := os.Stat(h.Socket); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("socket: %v, %v", fi, err)
	}
	ln2, err := h.listen() // one left behind is replaced
	if err != nil {
		t.Fatal(err)
	}
	ln2.Close()
	if err := os.WriteFile(h.Socket, []byte("a file"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.listen(); err == nil {
		t.Error("a file that is no socket was replaced")
	}
}
