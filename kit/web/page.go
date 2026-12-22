package web

import (
	"bytes"
	"embed"
	"html/template"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

//go:embed tmpl/*.html
var tmplFS embed.FS

// tmpl returns the templates, parsed once.
func (s *Server) tmpl() (*template.Template, error) {
	p := &s.parsed
	p.once.Do(func() { p.tmpl, p.err = s.parse() })
	return p.tmpl, p.err
}

// parse parses tmpl/*.html and then the app's own. The app's Funcs may
// replace kit's.
func (s *Server) parse() (*template.Template, error) {
	funcs := s.allFuncs()
	maps.Copy(funcs, s.Funcs)
	t, err := template.New("").Funcs(funcs).ParseFS(tmplFS, "tmpl/*.html")
	if err != nil {
		return nil, err
	}
	return t.Parse(s.Templates)
}

// CSP is the Content-Security-Policy of every page.
const CSP = "default-src 'none'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data:; connect-src 'self'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'"

// When formats t in local time, "" for the zero time.
func When(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Local().Format("2 Jan 15:04")
}

// View is what every page has. Embed it in the struct of a page of your own,
// and pass a pointer to that to Render. The page's template starts with
// {{template "top" .}}, shows its own heading and {{template "status" .}}, and
// ends with {{template "bottom" .}}.
type View struct {
	Page     string // the template to render
	Title    string
	Msg, Err string // shown in the status line
	Auth     bool   // a token is set: show "Log out"; Render sets it
	Stack    bool   // a modal page: the page under the modal is inert
}

func (v *View) view() *View { return v }

// Page is a pointer to a struct that embeds View.
type Page interface{ view() *View }

// Render writes page p. The status line shows msg or err from the query
// string only after the page's own redirects (same-origin).
func (s *Server) Render(w http.ResponseWriter, r *http.Request, code int, p Page) {
	v := p.view()
	v.Auth = s.Token != "" && s.Hub.Socket == ""
	if v.Msg == "" && v.Err == "" && r.Header.Get("Sec-Fetch-Site") == "same-origin" {
		v.Msg, v.Err = r.URL.Query().Get("msg"), r.URL.Query().Get("err")
	}
	var buf bytes.Buffer
	tmpl, err := s.tmpl()
	if err == nil {
		err = tmpl.ExecuteTemplate(&buf, v.Page, p)
	}
	if err != nil {
		s.Logger().Error("web: render page", "page", v.Page, "err", err)
		http.Error(w, "could not render the page", http.StatusInternalServerError)
		return
	}
	page := s.Hub.addresses(buf.Bytes())
	h := w.Header()
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", CSP)
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	w.Write(page)
}

// sourceName names a source for people; see Server.SourceName.
func (s *Server) sourceName(key string) string {
	if s.SourceName != nil {
		if name := s.SourceName(key); name != "" {
			return name
		}
	}
	typ, rest, _ := strings.Cut(key, ":")
	_, target, _ := strings.Cut(rest, ":")
	if typ == "exec" {
		prog, _, _ := strings.Cut(target, " ")
		return "command " + prog
	}
	if u, err := url.Parse(target); err == nil && u.Host != "" {
		return u.Host
	}
	return core.SourceLabel(key)
}

// status says what happened to an item.
func status(it core.Item) string {
	switch {
	case it.Level == core.LevelAlert && !it.SentAt.IsZero():
		return "sent as an alert"
	case it.Level == core.LevelAlert:
		return "alert not sent"
	case it.Level == core.LevelDigest:
		return "in the daily digest"
	}
	return "not sent"
}
