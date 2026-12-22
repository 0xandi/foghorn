package web

import (
	"io/fs"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/0xandi/foghorn/kit/core"
)

// The footer names the product, its version and where its source is; the
// version is not shown to someone who has not logged in.
func TestFooter(t *testing.T) {
	s := newServer(t)
	s.App.Version, s.App.Source = "v1.2.3", "https://testapp.example/src"
	link := ` · <a href="https://testapp.example/src" rel="noreferrer">Source code</a></footer>`
	contains(t, getPage(t, s, "/", http.StatusOK), `Testapp v1.2.3`+link)
	s.Token = "s3cret-s3cret-s3cret"
	contains(t, getPage(t, s, "/login", http.StatusOK), `Testapp`+link)
	s.App.Source, s.App.URL = "", "https://testapp.example"
	if body := getPage(t, s, "/login", http.StatusOK); strings.Contains(body, "Source code") {
		t.Error("a source link without App.Source")
	}
}

// templates returns every embedded template file by name.
func templates(t *testing.T) map[string]string {
	t.Helper()
	names, err := fs.Glob(tmplFS, "tmpl/*.html")
	if err != nil || len(names) == 0 {
		t.Fatalf("templates: %v %v", names, err)
	}
	out := map[string]string{}
	for _, n := range names {
		b, err := tmplFS.ReadFile(n)
		if err != nil {
			t.Fatal(err)
		}
		out[n] = string(b)
	}
	return out
}

// ScriptProblems lists what the content security policy or the htmx rules
// forbid in a template: inline scripts, event handler attributes, javascript:
// and js: values, and htmx attributes other than the allowed ones.
func scriptProblems(tmpl string) []string {
	var bad []string
	for _, m := range regexp.MustCompile(`(?i)<script\b[^>]*>`).FindAllString(tmpl, -1) {
		if !strings.Contains(m, "src=") {
			bad = append(bad, m)
		}
	}
	bad = append(bad, regexp.MustCompile(`(?i)hx-on|hx-vars|hx-vals|javascript:|\bjs:|\son[a-z]+\s*=`).FindAllString(tmpl, -1)...)
	allowed := " hx-boost hx-get hx-post hx-target hx-select hx-swap hx-trigger hx-include hx-sync hx-push-url "
	for _, m := range regexp.MustCompile(`\bhx-[a-z-]+`).FindAllString(tmpl, -1) {
		if !strings.Contains(allowed, " "+m+" ") {
			bad = append(bad, m)
		}
	}
	for _, m := range regexp.MustCompile(`hx-trigger="[^"]*\[`).FindAllString(tmpl, -1) {
		bad = append(bad, m+" (filter)")
	}
	return bad
}

func TestNoInlineScript(t *testing.T) {
	for name, tmpl := range templates(t) {
		if bad := scriptProblems(tmpl); len(bad) > 0 {
			t.Errorf("%s: %q", name, bad)
		}
	}
	if bad := scriptProblems(`<script>x</script><a onclick="x" href="javascript:x" hx-on:click="x" hx-indicator="#x" hx-trigger="click[ctrlKey]">`); len(bad) != 7 {
		t.Errorf("the check finds %q, want 7 problems", bad)
	}
}

func TestNoStyleElement(t *testing.T) {
	for name, tmpl := range templates(t) {
		if strings.Contains(strings.ToLower(tmpl), "<style") {
			t.Errorf("%s has a <style> element: put the rule in kit.css", name)
		}
	}
}

func TestShell(t *testing.T) {
	s := newServer(t)
	rec := serve(s, request(s, "GET", "/hello", nil))
	body := rec.Body.String()
	contains(t, body, "<title>Hello · Testapp</title>",
		`<link rel="stylesheet" href="/static/fonts/fonts.css">`, `<link rel="stylesheet" href="/static/foghorn.css">`, `<link rel="stylesheet" href="/static/kit.css">`,
		`<script src="/static/htmx.min.js" defer></script>`, `<script src="/static/app.js" defer></script>`, `"selfRequestsOnly":true`, `"allowEval":false`,
		`<div class="fh" hx-boost="true">`, `<header class="rail"><p class="mark">Testapp</p>`, `<nav aria-label="Main">`,
		`<a href="/" hx-boost="false">Dashboard</a>`, `<main class="main">`, "</main></div>\n</body>\n</html>")
	lacks(t, body, "<h1", "<style", `class="stack"`, "inert", "Log out")
	if csp := rec.Header().Get("Content-Security-Policy"); csp != "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data:; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'" {
		t.Errorf("CSP %q", csp)
	}
	contains(t, getPage(t, s, "/", http.StatusOK), `<a href="/" hx-boost="false" aria-current="page">Dashboard</a>`)

	// The five pages, the brand and its mark.
	s = newServer(t)
	s.Flavour, s.Brand, s.Mark = &core.Flavour{Results: "Gigs found"}, "Brand", "Gigs"
	body = getPage(t, s, "/hello", http.StatusOK)
	contains(t, body, "<title>Hello · Brand</title>", `<p class="mark">Brand<span>Gigs</span></p>`,
		`<a href="/" hx-boost="false">Dashboard</a>`, `<a href="/results" hx-boost="false">Gigs found</a>`, `<a href="/favourites" hx-boost="false">Favourites</a>`,
		`<a href="/searches" hx-boost="false">Searches</a>`, `<a href="/sources" hx-boost="false">Sources</a>`,
		`<a href="/hello" hx-boost="false" aria-current="page">Hello</a>`)
	if strings.Index(body, "Sources") > strings.Index(body, ">Hello<") {
		t.Error("the app's own pages come before Sources")
	}
}

// A modal page: the page under it is inert, and the modal follows it inside
// .stack.
func TestShellStack(t *testing.T) {
	s := newServer(t)
	s.Templates = `{{define "hello"}}{{template "top" .}}<p>Under</p>{{template "bottom" .}}<div class="veil" role="dialog" aria-modal="true">Modal</div>{{template "end"}}{{end}}`
	body := getPage(t, s, "/hello", http.StatusOK)
	// The route renders Stack false; render with Stack through the template set.
	lacks(t, body, `class="stack"`, "inert")
	contains(t, body, "</main></div>\n</body>\n</html>\n<div class=\"veil\"")

	var b strings.Builder
	tmpl, err := s.tmpl()
	if err != nil {
		t.Fatal(err)
	}
	if err := tmpl.ExecuteTemplate(&b, "hello", &View{Page: "searches", Title: "New search", Stack: true}); err != nil {
		t.Fatal(err)
	}
	body = b.String()
	contains(t, body, "<body>\n<div class=\"stack\">\n<div class=\"fh\" hx-boost=\"true\" inert>",
		`<a href="/searches" hx-boost="false" aria-current="page">Searches</a>`,
		"<p>Under</p>\n<footer class=\"muted\">Testapp</footer>\n</main></div>\n<div class=\"veil\" role=\"dialog\" aria-modal=\"true\">Modal</div></div>\n</body>\n</html>\n")
	if strings.Count(body, "</body>") != 1 {
		t.Errorf("%d </body>, want 1", strings.Count(body, "</body>"))
	}
}

func TestLoginPage(t *testing.T) {
	s := newServer(t)
	s.Token = "s3cret-s3cret-s3cret"
	body := getPage(t, s, "/login", http.StatusOK)
	contains(t, body, "<title>Log in · Testapp</title>", `<div class="fh" hx-boost="true">`+"\n"+`<main class="main">`,
		`<h1 class="h1">Testapp</h1>`, `<form method="post" action="/login" class="sheet" hx-boost="false"`,
		`<label class="lab" for="token">Token</label>`, `<input class="in" id="token" name="token" type="password"`,
		`<button class="btn go" style="align-self: flex-start">Log in</button>`, "testapp.yaml")
	lacks(t, body, `class="rail"`, "Dashboard", "Log out")
	rec := serve(s, request(s, "POST", "/login", nil))
	contains(t, rec.Body.String(), `<p class="alarm" role="alert">That is not the token from testapp.yaml (web.token).`)

	// The file that was loaded, not the default.
	s.ConfigPath = "/etc/testapp/old-name.yaml"
	contains(t, getPage(t, s, "/login", http.StatusOK), "value from old-name.yaml.")
	contains(t, serve(s, request(s, "POST", "/login", nil)).Body.String(), "That is not the token from old-name.yaml (web.token).")
}
