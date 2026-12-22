// Package web is Foghorn's web interface: kit/web with pages to see, add and
// edit the watched technologies.
package web

import (
	"cmp"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/0xandi/foghorn/internal/security"
	"github.com/0xandi/foghorn/internal/security/config"
	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/store"
	"github.com/0xandi/foghorn/kit/web"
	"github.com/0xandi/foghorn/registry"
)

// Server is Foghorn's web interface: the shared one, and pages to see, add and
// edit the watched technologies. Settings are read from and written to
// foghorn.yaml on every request, so the page and the CLI never disagree.
type Server struct {
	*web.Server
	ConfigPath string
	Client     *security.Client // checks new feed URLs and KEV names; nil skips the checks

	kev kevCache // the CISA KEV catalogue, for checking KEV names
}

// New returns the web interface for the config file at configPath. Its
// routes, next to those of web.Server.Handler:
//
//	GET  /technologies        watched technologies with health, and ways to add one
//	GET  /technology?id=      one technology: its sources, packages and KEV vendors
//	GET  /technology/new      form for your own technology
//	POST /technology          save a technology (empty id: a new one)
//	POST /technology/reset    field "id": delete your own definition, back to the registry entry
//	POST /watch/add           field "id" (registry id or shorthand)
//	POST /watch/remove        field "id"
func New(configPath string, st *store.Store, client *security.Client) *Server {
	s := &Server{ConfigPath: configPath, Client: client}
	s.Server = &web.Server{
		App: security.App, Mark: "Security", Store: st, Flavour: security.Flavour, SourceName: security.SourceName,
		ManagedURL: func(sr core.Search) string { return techURL(strings.TrimPrefix(sr.Managed, "watch:")) }, SubjectURL: techURL,
		Nav:       []web.Link{{Text: "Technologies", URL: "/technologies", Pages: []string{"techs", "tech"}}},
		Templates: pageHTML,
		Routes: func(mux *http.ServeMux) {
			mux.HandleFunc("GET /technologies", s.technologies)
			mux.HandleFunc("GET /technology", s.technology)
			mux.HandleFunc("GET /technology/new", s.newTechnology)
			mux.HandleFunc("POST /technology", s.saveTechnology)
			mux.Handle("POST /technology/reset", s.Post(s.resetTechnology))
			mux.Handle("POST /watch/add", s.Post(s.addWatch))
			mux.Handle("POST /watch/remove", s.Post(s.removeWatch))
		},
	}
	return s
}

//go:embed page.html
var pageHTML string

// techsView is the page of watched technologies.
type techsView struct {
	web.View
	Watching []techView
	Options  []security.Technology // registry and own entries not watched yet
	Health   string                // one line for all sources
}

// formView is the page of one technology.
type formView struct {
	web.View
	Form *techForm
}

// techView is one watch-list entry.
type techView struct {
	ID, Name string // Name is "" when the id does not resolve
	Summary  string // "2 feeds · 1 package · CISA KEV"
	Own      bool   // defined in foghorn.yaml
	Health   string
	Failing  bool
	Frozen   bool // a feed's newest post is old: it may have moved
}

// techForm is the form for one technology.
type techForm struct {
	ID, Name   string // ID is "" for a new technology
	Shorthand  bool   // npm:next, vendor:Fortinet: nothing to edit
	Own        bool   // defined in foghorn.yaml
	InRegistry bool
	Watched    bool
	Feeds      []feedView
	Execs      []string // programs of the exec sources, kept as they are; the page cannot add them
	Packages   string   // one per line
	KEV        string   // one per line
	OSVHealth  string
	KEVHealth  string
}

type feedView struct {
	URL, Match, Health string
	Failing            bool
	Note               string // the feed may have moved; not a failure
}

// technologies renders GET /technologies.
func (s *Server) technologies(w http.ResponseWriter, r *http.Request) {
	v := &techsView{View: web.View{Page: "techs", Title: "Technologies"}}
	c, err := config.Load(s.ConfigPath)
	if err != nil {
		v.Err = err.Error()
		s.Render(w, r, http.StatusOK, v)
		return
	}
	v.Watching = s.watching(c)
	v.Options = options(c)
	techs, _ := registry.Resolve(c.Watch, c.Technologies)
	if keys := security.PolledSources(techs); len(keys) > 0 {
		v.Health, _ = health(s.states(), keys)
	}
	s.Render(w, r, http.StatusOK, v)
}

// technology renders GET /technology?id=.
func (s *Server) technology(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("id")
	c, err := config.Load(s.ConfigPath)
	if err != nil {
		s.Render(w, r, http.StatusOK, &formView{View: web.View{Page: "tech", Title: id, Err: err.Error()}})
		return
	}
	t, own, ok := find(c, id)
	if !ok {
		s.Render(w, r, http.StatusNotFound, &formView{View: web.View{Page: "tech", Title: id,
			Err: fmt.Sprintf("Foghorn knows no technology %q.", id)}})
		return
	}
	s.Render(w, r, http.StatusOK, &formView{web.View{Page: "tech", Title: t.Name}, s.techPage(c, t, own)})
}

// techPage is the form for t with whether c watches it: the page GET
// /technology shows, and a failed save shows again.
func (s *Server) techPage(c *config.Config, t security.Technology, own bool) *techForm {
	f := s.form(t, own)
	f.Watched = slices.Contains(c.Watch, t.ID)
	return f
}

// newTechnology renders GET /technology/new.
func (s *Server) newTechnology(w http.ResponseWriter, r *http.Request) {
	s.Render(w, r, http.StatusOK, &formView{web.View{Page: "tech", Title: "New technology"}, &techForm{}})
}

// saveTechnology handles POST /technology. A registry entry that is saved
// with changes becomes your own definition in foghorn.yaml. New feed URLs
// are fetched first; a web page address is replaced by the feed it links
// to. On an error the form is shown again with what was typed. New KEV
// names are checked against the CISA KEV catalogue after saving (kevNotes).
func (s *Server) saveTechnology(w http.ResponseWriter, r *http.Request) {
	if !web.ParseForm(w, r) {
		return
	}
	t, old, own, err := s.techFromForm(r)
	if err == nil && old.ID != "" && !own && reflect.DeepEqual(t, old) {
		web.Redirect(w, r, techURL(t.ID), "No changes.", nil)
		return
	}
	var notes string
	if err == nil {
		notes, err = s.checkFeeds(r.Context(), &t, old)
	}
	switch {
	case err == nil && old.ID == "":
		err = config.AddTechnology(s.ConfigPath, t) // refused if another click added it first
	case err == nil:
		err = config.SaveTechnology(s.ConfigPath, t)
	}
	if err != nil {
		f := s.form(t, own)
		if c, cerr := config.Load(s.ConfigPath); cerr == nil && old.ID != "" {
			f = s.techPage(c, t, own)
		}
		if old.ID == "" {
			f.ID = "" // still new
		}
		_, f.InRegistry = registry.Get(old.ID)
		s.Render(w, r, http.StatusUnprocessableEntity, &formView{web.View{Page: "tech", Title: cmp.Or(t.Name, "New technology"), Err: err.Error()}, f})
		return
	}
	notes = strings.TrimSpace(notes + " " + s.kevNotes(r.Context(), t.KEV, old.KEV))
	web.Redirect(w, r, techURL(t.ID), strings.TrimSpace("Saved "+t.Name+". "+notes), nil)
}

// techFromForm builds the technology the form describes. old is the
// definition it changes (zero for a new one) and own tells whether that
// definition is in foghorn.yaml.
func (s *Server) techFromForm(r *http.Request) (t, old security.Technology, own bool, err error) {
	c, err := config.Load(s.ConfigPath)
	if err != nil {
		return t, old, false, err
	}
	id := strings.TrimSpace(r.PostFormValue("id"))
	t.Name = strings.TrimSpace(r.PostFormValue("name"))
	feeds := feedsFromForm(r)
	t.Packages = split(r.PostFormValue("packages"), "\n")
	for i, p := range t.Packages {
		if pkg, err := security.ParsePackage(p); err == nil {
			t.Packages[i] = pkg.String()
		}
	}
	t.KEV = split(r.PostFormValue("kev"), "\n")

	if id == "" {
		t.ID, t.Sources = idFromName(t.Name), feeds
		switch {
		case t.ID == "":
			return t, old, false, errors.New("give the technology a name with at least one letter or digit")
		case slices.ContainsFunc(c.Technologies, func(o security.Technology) bool { return o.ID == t.ID }):
			return t, old, false, fmt.Errorf("you already have a technology %q: edit it instead", t.ID)
		}
		if _, ok := registry.Get(t.ID); ok {
			return t, old, false, fmt.Errorf("%q is in the registry already: watch it from the Technologies page and edit it there", t.ID)
		}
		return t, old, false, nil
	}
	old, own, ok := find(c, id)
	if !ok || strings.Contains(id, ":") {
		return t, old, own, fmt.Errorf("%q cannot be edited here", id)
	}
	t.ID, t.Name = id, cmp.Or(t.Name, old.Name)
	t.Sources = feeds
	for _, src := range old.Sources {
		if src.Type == "exec" {
			t.Sources = append(t.Sources, src) // commands stay; the page cannot add them
		}
	}
	return t, old, own, nil
}

// feedsFromForm reads the feed rows: feed_url and feed_match by index, keep
// (the indexes still ticked), and new_url and new_match for one more feed.
func feedsFromForm(r *http.Request) []core.Source {
	urls, matches := r.PostForm["feed_url"], r.PostForm["feed_match"]
	var feeds []core.Source
	for i, u := range urls {
		if u = strings.TrimSpace(u); u == "" || !slices.Contains(r.PostForm["keep"], strconv.Itoa(i)) {
			continue
		}
		var match []string
		if i < len(matches) {
			match = split(matches[i], ",")
		}
		feeds = append(feeds, core.Source{Type: "rss", URL: u, Match: match})
	}
	if u := strings.TrimSpace(r.PostFormValue("new_url")); u != "" {
		feeds = append(feeds, core.Source{Type: "rss", URL: u, Match: split(r.PostFormValue("new_match"), ",")})
	}
	return feeds
}

// checkFeeds fetches every feed of t that old does not have. A web page that
// links to a feed is replaced by that feed. It returns a note on what it
// found, naming hosts only (the note travels in a URL).
func (s *Server) checkFeeds(ctx context.Context, t *security.Technology, old security.Technology) (string, error) {
	if s.Client == nil {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var notes []string
	for i := range t.Sources {
		src := &t.Sources[i]
		if src.Type != "rss" || slices.ContainsFunc(old.Sources, func(o core.Source) bool { return o.URL == src.URL }) {
			continue
		}
		u, err := url.Parse(src.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return "", fmt.Errorf("%q is not a web address: it must start with https://", src.URL)
		}
		feed, n, err := s.Client.FindFeed(ctx, src.URL)
		if err != nil {
			return "", fmt.Errorf("could not read a feed from %s: %w", u.Host, err)
		}
		if feed != src.URL {
			notes = append(notes, fmt.Sprintf("Found the feed that %s links to (%d posts).", u.Host, n))
			src.URL = feed
		} else {
			notes = append(notes, fmt.Sprintf("The feed on %s has %d posts.", u.Host, n))
		}
	}
	return strings.Join(notes, " "), nil
}

// resetTechnology handles POST /technology/reset.
func (s *Server) resetTechnology(r *http.Request) (string, string, error) {
	id := r.PostFormValue("id")
	if _, ok := registry.Get(id); !ok {
		return "", techURL(id), fmt.Errorf("%s is not in the registry, so there is nothing to go back to", id)
	}
	if err := config.RemoveTechnology(s.ConfigPath, id); err != nil {
		return "", techURL(id), err
	}
	return "Back to the registry's sources.", techURL(id), nil
}

// addWatch handles POST /watch/add. The id is checked with registry.Resolve
// and stored in its canonical form ("NPM:Next" becomes "npm:next"). A
// vendor:X shorthand is checked against the CISA KEV catalogue (kevNotes).
func (s *Server) addWatch(r *http.Request) (string, string, error) {
	id := strings.TrimSpace(r.PostFormValue("id"))
	if id == "" {
		return "", "/technologies", errors.New("type a registry id or a shorthand such as npm:next or vendor:Fortinet")
	}
	c, err := config.Load(s.ConfigPath)
	if err != nil {
		return "", "/technologies", err
	}
	techs, errs := registry.Resolve([]string{id}, c.Technologies)
	if len(techs) != 1 {
		return "", "/technologies", errors.Join(errs...)
	}
	t := techs[0]
	if slices.Contains(c.Watch, t.ID) {
		return "Already watching " + t.Name + ".", techURL(t.ID), nil
	}
	if err := config.AddWatch(s.ConfigPath, t.ID); err != nil {
		return "", "/technologies", err
	}
	if len(t.Sources) > 0 {
		return "Now watching " + t.Name + ". Untick a feed below to stop reading it.", techURL(t.ID), nil
	}
	if strings.HasPrefix(t.ID, "vendor:") {
		return strings.TrimSpace("Now watching " + t.Name + ". " + s.kevNotes(r.Context(), t.KEV, nil)), techURL(t.ID), nil
	}
	return "Now watching " + t.Name + ".", techURL(t.ID), nil
}

// removeWatch handles POST /watch/remove. Your own definition stays in
// foghorn.yaml, so watching it again brings it back.
func (s *Server) removeWatch(r *http.Request) (string, string, error) {
	id := r.PostFormValue("id")
	if err := config.RemoveWatch(s.ConfigPath, id); err != nil {
		return "", "/technologies", err
	}
	return "Stopped watching " + id + ".", "/technologies", nil
}

// find resolves id like the watch list does. own tells whether foghorn.yaml
// defines it.
func find(c *config.Config, id string) (t security.Technology, own, ok bool) {
	techs, _ := registry.Resolve([]string{id}, c.Technologies)
	if len(techs) != 1 {
		return t, false, false
	}
	own = slices.ContainsFunc(c.Technologies, func(o security.Technology) bool { return o.ID == techs[0].ID })
	return techs[0], own, true
}

// form fills the form for t, with each source's health.
func (s *Server) form(t security.Technology, own bool) *techForm {
	states := s.states()
	f := &techForm{ID: t.ID, Name: t.Name, Own: own, Shorthand: strings.Contains(t.ID, ":"),
		Packages: strings.Join(t.Packages, "\n"), KEV: strings.Join(t.KEV, "\n")}
	_, f.InRegistry = registry.Get(t.ID)
	for _, src := range t.Sources {
		if src.Type == "exec" {
			f.Execs = append(f.Execs, src.Command[0]) // the program only: arguments may hold tokens
			continue
		}
		fv := feedView{URL: src.URL, Match: strings.Join(src.Match, ", ")}
		if t.ID != "" {
			fv.Health, fv.Failing = health(states, []string{src.Key(t.ID)})
			fv.Note = frozenNote(states[src.Key(t.ID)])
		}
		f.Feeds = append(f.Feeds, fv)
	}
	var osv []string
	for _, p := range t.Packages {
		if pkg, err := security.ParsePackage(p); err == nil {
			osv = append(osv, "osv:"+pkg.Ecosystem)
		}
	}
	if len(osv) > 0 {
		slices.Sort(osv)
		f.OSVHealth, _ = health(states, slices.Compact(osv))
	}
	if len(t.KEV) > 0 {
		f.KEVHealth, _ = health(states, []string{"kev"})
	}
	return f
}

// watching lists the watch list in file order with summary and health.
func (s *Server) watching(c *config.Config) []techView {
	states := s.states()
	var rows []techView
	for _, id := range c.Watch {
		row := techView{ID: id}
		if t, own, ok := find(c, id); ok {
			row.Name, row.Own, row.Summary = t.Name, own, describe(t)
			row.Health, row.Failing = health(states, healthKeys(t))
			row.Frozen = slices.ContainsFunc(t.Sources, func(src core.Source) bool {
				return src.Type == "rss" && frozenNote(states[src.Key(t.ID)]) != ""
			})
		}
		rows = append(rows, row)
	}
	return rows
}

// options returns the technologies that can still be watched: your own
// first, then the registry.
func options(c *config.Config) []security.Technology {
	skip := map[string]bool{}
	for _, id := range c.Watch {
		if t, _, ok := find(c, id); ok {
			skip[t.ID] = true
		}
	}
	reg, _ := registry.All()
	var out []security.Technology
	for _, t := range slices.Concat(c.Technologies, reg) {
		if !skip[t.ID] {
			skip[t.ID] = true // also hides a registry entry your own entry overrides
			out = append(out, t)
		}
	}
	return out
}

// states returns every stored source state by key.
func (s *Server) states() map[string]core.SourceState {
	all, err := s.Store.SourceStates()
	if err != nil {
		s.Logger().Error("web: source states", "err", err)
	}
	m := make(map[string]core.SourceState, len(all))
	for _, st := range all {
		m[st.Key] = st
	}
	return m
}

// healthKeys returns the state keys that tell whether t's sources work: its
// feeds, the OSV ecosystems of its packages and KEV.
func healthKeys(t security.Technology) []string {
	var keys []string
	for _, src := range t.Sources {
		keys = append(keys, src.Key(t.ID))
	}
	for _, p := range t.Packages {
		if pkg, err := security.ParsePackage(p); err == nil {
			keys = append(keys, "osv:"+pkg.Ecosystem)
		}
	}
	if len(t.KEV) > 0 {
		keys = append(keys, "kev")
	}
	slices.Sort(keys)
	return slices.Compact(keys)
}

// health sums up the states of keys in a few words. failing is true when
// one of them fails.
func health(states map[string]core.SourceState, keys []string) (text string, failing bool) {
	var bad []core.SourceState
	waiting := 0
	var last time.Time
	for _, k := range keys {
		st := states[k]
		switch {
		case st.Failures > 0:
			bad = append(bad, st)
		case st.LastSuccess.IsZero():
			waiting++
		}
		if st.LastSuccess.After(last) {
			last = st.LastSuccess
		}
	}
	switch {
	case len(keys) == 1 && len(bad) == 1:
		return fmt.Sprintf("failing since %s: %s", web.When(bad[0].FailingSince), bad[0].LastError), true
	case len(bad) > 0:
		return fmt.Sprintf("%d of %d sources failing", len(bad), len(keys)), true
	case waiting > 0:
		return "waiting for the first poll", false
	}
	return "OK, checked " + web.When(last), false
}

// frozenNote says when the newest post of the feed with state st was
// published, if that is so long ago that the feed may have moved
// (core.LooksFrozen), else "". Quiet feeds are normal, so it is a note, not
// a failure.
func frozenNote(st core.SourceState) string {
	if !core.LooksFrozen(st.Newest, time.Now()) {
		return ""
	}
	return "Newest post is from " + st.Newest.Local().Format("2 Jan 2006") + ". The feed may have moved."
}

// describe summarises what a technology watches, e.g. "2 feeds · 1 package
// · CISA KEV".
func describe(t security.Technology) string {
	var parts []string
	if n := len(t.Sources); n > 0 {
		parts = append(parts, count(n, "feed", "feeds"))
	}
	if n := len(t.Packages); n > 0 {
		parts = append(parts, count(n, "package", "packages"))
	}
	if len(t.KEV) > 0 {
		parts = append(parts, "CISA KEV")
	}
	return strings.Join(parts, " · ")
}

func count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

func techURL(id string) string { return "/technology?id=" + url.QueryEscape(id) }

// idFromName turns "Acme Cloud!" into "acme-cloud": ASCII letters and digits
// are kept in lower case, each run of other characters becomes one dash, and
// there are no dashes at the ends.
func idFromName(name string) string {
	var b strings.Builder
	gap := false
	for _, r := range strings.ToLower(name) {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') {
			gap = true
			continue
		}
		if gap && b.Len() > 0 {
			b.WriteByte('-')
		}
		b.WriteRune(r)
		gap = false
	}
	return b.String()
}

// split splits s at sep into trimmed, non-empty parts: split("security,
// incident,,", ",") is ["security" "incident"], and sep "\n" gives the lines
// of a textarea.
func split(s, sep string) []string {
	var out []string
	for w := range strings.SplitSeq(s, sep) {
		if w = strings.TrimSpace(w); w != "" {
			out = append(out, w)
		}
	}
	return out
}
