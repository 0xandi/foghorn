package web

import (
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func sum(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func staticFile(t *testing.T, name string) []byte {
	t.Helper()
	b, err := static.ReadFile("static/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// normalised drops carriage returns, trailing spaces and blank lines at the
// end, so an editor's line endings do not count as a change.
func normalised(b []byte) []byte {
	lines := strings.Split(strings.ReplaceAll(string(b), "\r\n", "\n"), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " \t")
	}
	return []byte(strings.TrimRight(strings.Join(lines, "\n"), "\n") + "\n")
}

func TestStylesheetIsTheDesign(t *testing.T) {
	// The design's stylesheet plus the page block. A change here changes the
	// design: make it in the design first.
	const want = "02d487d074b394f18a3b6e064e6d890f7fd878c1f940da7d5e63970acd9caa96"
	if got := sum(normalised(staticFile(t, "foghorn.css"))); got != want {
		t.Errorf("foghorn.css SHA-256 %s, want %s", got, want)
	}
}

// subjectClasses returns the classes that the selectors of a stylesheet
// style: those of the last compound selector of each, after declaration
// blocks and comments are removed.
func subjectClasses(css string) (all, subjects []string) {
	css = regexp.MustCompile(`(?s)/\*.*?\*/`).ReplaceAllString(css, "")
	// Declaration blocks hold no braces; then only @media wrappers are left.
	css = regexp.MustCompile(`\{[^{}]*\}`).ReplaceAllString(css, "\n")
	css = regexp.MustCompile(`@[^{]*\{|\}`).ReplaceAllString(css, "\n")
	class := regexp.MustCompile(`\.([A-Za-z_][\w-]*)`)
	for line := range strings.SplitSeq(css, "\n") {
		for sel := range strings.SplitSeq(line, ",") {
			sel = strings.TrimSpace(regexp.MustCompile(`\s*[>+~]\s*`).ReplaceAllString(sel, " "))
			if sel == "" {
				continue
			}
			for _, m := range class.FindAllStringSubmatch(sel, -1) {
				all = append(all, m[1])
			}
			parts := strings.Fields(sel)
			for _, m := range class.FindAllStringSubmatch(parts[len(parts)-1], -1) {
				subjects = append(subjects, m[1])
			}
		}
	}
	return all, subjects
}

func TestKitCSSOnlyAdds(t *testing.T) {
	design, _ := subjectClasses(string(staticFile(t, "foghorn.css")))
	for _, c := range []string{"fh", "rail", "list", "pill", "star", "note", "tag", "modal"} {
		if !slices.Contains(design, c) {
			t.Fatalf("class %q not found in foghorn.css: the parser is broken", c)
		}
	}
	kit := string(staticFile(t, "kit.css"))
	_, styled := subjectClasses(kit)
	if !slices.Contains(styled, "c2") || !slices.Contains(styled, "lg-meta") {
		t.Fatalf("kit.css styles %v: the parser is broken", styled)
	}
	for _, c := range styled {
		if slices.Contains(design, c) {
			t.Errorf("kit.css styles .%s, a class of the design", c)
		}
		if c != "vh" && c != "c2" && !strings.HasPrefix(c, "lg-") {
			t.Errorf("kit.css class .%s lacks the lg- prefix", c)
		}
	}
	if n := strings.Count(kit, "\n"); n >= 120 {
		t.Errorf("kit.css has %d lines, want under 120", n)
	}
}

func TestFontsAreEmbedded(t *testing.T) {
	css := string(staticFile(t, "fonts/fonts.css"))
	urls := regexp.MustCompile(`url\(([^)]*)\)`).FindAllStringSubmatch(css, -1)
	if len(urls) != 20 || strings.Count(css, "@font-face") != 20 || strings.Count(css, "font-display: swap") != 20 {
		t.Errorf("fonts.css has %d urls, want 20 @font-face blocks with font-display swap", len(urls))
	}
	for _, u := range urls {
		if _, err := fs.Stat(static, "static/fonts/"+u[1]); err != nil || strings.Contains(u[1], "/") {
			t.Errorf("fonts.css names %s, not a file next to it", u[1])
		}
	}
	// SHA-256 of the files published as @fontsource/sofia-sans and
	// @fontsource/sofia-sans-extra-condensed 5.3.1 on npm (OFL-1.1).
	want := map[string]string{
		"sofia-sans-cyrillic-400-normal.woff2":                     "9d287b626587cdab7c06ea8b5daf5a8a7263fd12c5c4ef007feebce528b0ab95",
		"sofia-sans-cyrillic-600-normal.woff2":                     "0f53a664407cd696719ca4dc3aef8a1cf164f645b96f700fcbd3a9c231cd8d87",
		"sofia-sans-cyrillic-700-normal.woff2":                     "00dfc4b7efac31e7b3c99dbcce603469f5b24e2f5955ce2ee06ce8741a78c226",
		"sofia-sans-cyrillic-ext-400-normal.woff2":                 "95eaee0cb4a0cc1bb2f7b0cb8cd5c80c4fd30d79d3ff743dd251f8ec82ed68be",
		"sofia-sans-cyrillic-ext-600-normal.woff2":                 "3f645d636a9fa0ddeea2f6e0210d6bda3f6de31824ad6016f32268b3d3786f1c",
		"sofia-sans-cyrillic-ext-700-normal.woff2":                 "e831b3946435cefe836922eddfc119b82e0ff786fd2e2e4822d0040d98bc7ed4",
		"sofia-sans-extra-condensed-cyrillic-800-normal.woff2":     "5a842e96159337e7e5f9d17da489eb8c39621e7a2eef9937e9593d213be53f75",
		"sofia-sans-extra-condensed-cyrillic-ext-800-normal.woff2": "43cbcfc25fc7a69cdd6689813bba9a74e0a62eb6af348dac69d0403a6599ad3f",
		"sofia-sans-extra-condensed-greek-800-normal.woff2":        "f9d0c1f11bfe8e229e47d3a8b603c5bb794348820f8a2c98c59f17fb7a2af19c",
		"sofia-sans-extra-condensed-latin-800-normal.woff2":        "9e26fb6773ddf155505d66c4d4c08b3e8b37d86f3178671ebe75913256c2030b",
		"sofia-sans-extra-condensed-latin-ext-800-normal.woff2":    "8ef92447c3502bf98bacf3247e006ee957b461a7fad28c00b5812c1c2652d9a0",
		"sofia-sans-greek-400-normal.woff2":                        "4f997180fe2bfdbd78bb5636995513f6b6f4289b9d90f11e39633f4ec231a0c9",
		"sofia-sans-greek-600-normal.woff2":                        "38fb99248998cf3a7497d81de3c225588c920ac19c9bc5fc07f1660207660487",
		"sofia-sans-greek-700-normal.woff2":                        "83e1e67c6d22c8101b1658878f4ae5ab5db0ca55d2ad0b0e9c38e4cde730665b",
		"sofia-sans-latin-400-normal.woff2":                        "530c2b2550749d670a2f0cff1250452abdcd0c32659edb13a4645fdd81ab6fc2",
		"sofia-sans-latin-600-normal.woff2":                        "205a358fc68ef9223241c9b799b3e4736302f6f44789063ba6f587c987185ae6",
		"sofia-sans-latin-700-normal.woff2":                        "c89cc7fc829444744c08bbcec0d5372c5647daa35736c9a5cb400717d0e241ff",
		"sofia-sans-latin-ext-400-normal.woff2":                    "bb5d8634f36eb59b87d8e0292d10567fd62c3477c17417eec69510749ed71da5",
		"sofia-sans-latin-ext-600-normal.woff2":                    "7109c9f5a7065991a55e51151fecf6d7f40d8fe7f9a5e52b2aa9b64dcff6f4a9",
		"sofia-sans-latin-ext-700-normal.woff2":                    "e0f89acf334a6dd63eca0d5aea030b6728f475803991ca4d1ea67bcab904197b",
		"OFL.txt":                                                  "062921eb9bbe83c9a28723b6a4b642da6f4b5c1b9789bd28fbe0c2c249b11365",
	}
	files, err := fs.ReadDir(static, "static/fonts")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if f.Name() == "fonts.css" {
			continue
		}
		if w, ok := want[f.Name()]; !ok {
			t.Errorf("unexpected file fonts/%s", f.Name())
		} else if got := sum(staticFile(t, "fonts/"+f.Name())); got != w {
			t.Errorf("fonts/%s: SHA-256 %s, want %s", f.Name(), got, w)
		}
	}
	if len(files) != len(want)+1 {
		t.Errorf("%d files in fonts/, want %d", len(files), len(want)+1)
	}
}

func TestHtmxPinned(t *testing.T) {
	// htmx.org 2.0.11 from npm (0BSD), dist/htmx.min.js.
	const want = "d6fdc75f204e6bdefa99b69bf1e6d4ac69b8a364f77929f45c13476b4000f717"
	b := staticFile(t, "htmx.min.js")
	if got := sum(b); got != want || len(b) != 52182 {
		t.Errorf("htmx.min.js: SHA-256 %s and %d bytes, want %s and 52182", got, len(b), want)
	}
	if !strings.Contains(string(staticFile(t, "htmx/LICENSE.txt")), "Zero-Clause BSD") {
		t.Error("htmx/LICENSE.txt is not the 0BSD licence")
	}
}

func TestAppScriptStaysSmall(t *testing.T) {
	js := string(staticFile(t, "app.js"))
	if n := strings.Count(js, "\n"); n >= 80 {
		t.Errorf("app.js has %d lines, want under 80", n)
	}
	for _, bad := range []string{"eval(", "Function(", "innerHTML", "setTimeout(\"", "onclick", "onkeydown"} {
		if strings.Contains(js, bad) {
			t.Errorf("app.js uses %s", bad)
		}
	}
}

func TestStaticFiles(t *testing.T) {
	s := newServer(t)
	for name, ctype := range map[string]string{
		"foghorn.css":     "text/css; charset=utf-8",
		"kit.css":         "text/css; charset=utf-8",
		"fonts/fonts.css": "text/css; charset=utf-8",
		"fonts/sofia-sans-latin-400-normal.woff2": "font/woff2",
		"fonts/OFL.txt":    "text/plain; charset=utf-8",
		"htmx.min.js":      "text/javascript; charset=utf-8",
		"htmx/LICENSE.txt": "text/plain; charset=utf-8",
		"app.js":           "text/javascript; charset=utf-8",
	} {
		body := staticFile(t, name)
		rec := serve(s, request(s, "GET", "/static/"+name, nil))
		h := rec.Header()
		etag := `"` + sum(body)[:16] + `"`
		if rec.Code != http.StatusOK || rec.Body.String() != string(body) || h.Get("Content-Type") != ctype ||
			h.Get("Cache-Control") != "no-cache" || h.Get("ETag") != etag || h.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("GET %s: status %d, headers %v", name, rec.Code, h)
		}
		req := request(s, "GET", "/static/"+name, nil)
		req.Header.Set("If-None-Match", `W/"0000000000000000", `+etag)
		if rec := serve(s, req); rec.Code != http.StatusNotModified || rec.Body.Len() != 0 {
			t.Errorf("GET %s with its ETag: status %d", name, rec.Code)
		}
		req.Header.Set("If-None-Match", `"0000000000000000"`)
		if rec := serve(s, req); rec.Code != http.StatusOK {
			t.Errorf("GET %s with another ETag: status %d", name, rec.Code)
		}
		if rec := serve(s, request(s, "HEAD", "/static/"+name, nil)); rec.Code != http.StatusOK || rec.Body.Len() != 0 || rec.Header().Get("ETag") != etag {
			t.Errorf("HEAD %s: status %d, %d bytes", name, rec.Code, rec.Body.Len())
		}
	}
	for _, p := range []string{"/static/", "/static/fonts", "/static/fonts/", "/static/nope.css", "/static/static/kit.css", "/static/../web.go"} {
		if rec := serve(s, request(s, "GET", p, nil)); rec.Code == http.StatusOK {
			t.Errorf("GET %s: status 200, want not found", p)
		}
	}
	if rec := serve(s, request(s, "POST", "/static/kit.css", url.Values{})); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST /static/kit.css: status %d, want 405", rec.Code)
	}
}

// Static files load without the session cookie, so the login page has its
// stylesheet; nothing else does.
func TestStaticGuard(t *testing.T) {
	s := newServer(t)
	s.Token = "s3cret-s3cret-s3cret"
	routes := s.Routes
	s.Routes = func(mux *http.ServeMux) {
		routes(mux)
		// A wildcard route: an escaped "/" must not make it look static.
		mux.HandleFunc("GET /things/{id}", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("private")) })
	}
	for _, method := range []string{"GET", "HEAD"} {
		req := request(s, method, "/static/foghorn.css", nil)
		req.Host = "foghorn.example.org"
		if rec := serve(s, req); rec.Code != http.StatusOK {
			t.Errorf("%s /static/foghorn.css without a cookie: status %d, want 200", method, rec.Code)
		}
	}
	if rec := serve(s, request(s, "POST", "/static/foghorn.css", url.Values{})); rec.Code != http.StatusUnauthorized {
		t.Errorf("POST /static/foghorn.css without a cookie: status %d, want 401", rec.Code)
	}
	for _, p := range []string{"/results", "/", "/hello", "/static/../hello", "/static/%2e%2e/hello", "/things/1",
		"/things/x%2F..%2F..%2Fstatic%2Fy", "/static/x%2F..%2F..%2Fhello"} {
		if rec := serve(s, request(s, "GET", p, nil)); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login" {
			t.Errorf("GET %s without a cookie: status %d to %q, want 303 to /login", p, rec.Code, rec.Header().Get("Location"))
		}
	}

	// Without a token the Host check still applies (DNS rebinding).
	s = newServer(t)
	req := request(s, "GET", "/static/foghorn.css", nil)
	req.Host = "evil.example"
	if rec := serve(s, req); rec.Code != http.StatusForbidden {
		t.Errorf("Host evil.example: status %d, want 403", rec.Code)
	}
}
