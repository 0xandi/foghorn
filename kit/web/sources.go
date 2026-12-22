package web

import (
	"context"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/0xandi/foghorn/kit/config"
	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/sources"
	"github.com/0xandi/foghorn/kit/store"
)

// sourcesView is the Sources page: the sources by group, a notice for each
// failing one, adding a source and the settings of one source.
type sourcesView struct {
	View
	Back     string // this page's address, for the pause forms
	Notices  []sNotice
	Groups   []sGroup
	None     bool // no source at all
	Add      *sAdd
	Settings *sSettings
}

// sNotice is the notice of a source that fails.
type sNotice struct {
	SID, Name, Back string
	Kind            string // "auth", "robots" or "" (other)
	Day             string // the day it started failing, "18 December"
	LastError       string
}

// sGroup is one table of sources: platforms or individual organisations.
type sGroup struct {
	Title, Note string
	Rows        []sRow
}

// sRow is one source in a table.
type sRow struct {
	SID, Name, Note    string
	Back               string // the page, for the pause form
	Status             string // "running", "paused", "auth", "robots" or "other"
	Last, Next         string
	Delivered, Matched int
	Paused             bool
	Focus              bool // autofocus its Pause or Start button (focus=pause-<sid>)
}

// sAdd is the sheet "Add a source", with the result of a test.
type sAdd struct {
	Scope, Name, URL, Arrival string
	Kind                      string // with kinds: what its entries are, "" = not set
	Err                       string // a field is missing or wrong (422)
	Tested                    bool
	Found                     int
	Entries                   []sFound // at most 5
	Fail                      string   // why nothing could be read
}

// sFound is one entry a test found.
type sFound struct{ Title, Host string }

// sSettings is the sheet "<Name> settings".
type sSettings struct {
	SID, Name, Back      string
	Every                []sOption
	Asks                 bool
	Ask                  string // "searches" or "all"
	ItemWord             string
	Delivered, Unmatched int
	Config, ReadNow      bool
}

// sOption is one choice of "Read it".
type sOption struct {
	Value, Text string
	Selected    bool
}

// sourceIntervals are the choices of "Read it" besides the app's interval.
var sourceIntervals = []time.Duration{6 * time.Hour, time.Hour, 24 * time.Hour}

// sourceEvery words an interval for "Read it": "Every hour", "Every 6
// hours", "Once a day", "Every 30 minutes".
func sourceEvery(d time.Duration) string {
	switch {
	case d == 24*time.Hour:
		return "Once a day"
	case d == time.Hour:
		return "Every hour"
	case d%time.Hour == 0:
		return fmt.Sprintf("Every %d hours", d/time.Hour)
	case d%time.Minute == 0:
		return "Every " + core.Count(int(d/time.Minute), "minute", "minutes")
	}
	return "Every " + d.String()
}

// sourceInfos lists the app's sources; none when Describe is not set.
func (s *Server) sourceInfos() ([]core.SourceInfo, error) {
	if s.Describe == nil {
		return nil, nil
	}
	return s.Describe()
}

// sourceBySID finds the source of a form's sid among the sources the app
// has now (D20: never one that is no longer configured).
func (s *Server) sourceBySID(sid string) (core.SourceInfo, bool, error) {
	infos, err := s.sourceInfos()
	if err != nil {
		return core.SourceInfo{}, false, err
	}
	i := slices.IndexFunc(infos, func(in core.SourceInfo) bool { return SourceID(in.Key) == sid })
	if i < 0 {
		return core.SourceInfo{}, false, nil
	}
	return infos[i], true, nil
}

// sources renders GET /sources.
func (s *Server) sources(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	add := &sAdd{Scope: q.Get("scope"), Arrival: q.Get("arrival")}
	s.renderSources(w, r, http.StatusOK, add, q.Get("settings"))
}

// renderSources renders the page with the add sheet as add and the
// settings of the source with id settings (default the first).
func (s *Server) renderSources(w http.ResponseWriter, r *http.Request, code int, add *sAdd, settings string) {
	v := &sourcesView{View: View{Page: "sources", Title: "Sources"}, Back: r.URL.RequestURI()}
	if r.Method != http.MethodGet {
		v.Back = "/sources"
	}
	focus := r.URL.Query().Get("focus")
	if focus != "" { // of this page load only
		q := r.URL.Query()
		q.Del("focus")
		v.Back = (&url.URL{Path: "/sources", RawQuery: q.Encode()}).String()
	}
	if err := s.fillSources(v, settings, focus); err != nil {
		v.Err = err.Error()
	}
	if s.AddSources {
		if add.Scope != string(core.ScopeOrganisation) {
			add.Scope = string(core.ScopePlatform)
		}
		if add.Arrival != string(core.ArrivalFeed) {
			add.Arrival = string(core.ArrivalPage)
		}
		v.Add = add
	}
	s.Render(w, r, code, v)
}

func (s *Server) fillSources(v *sourcesView, settings, focus string) error {
	infos, err := s.sourceInfos()
	if err != nil {
		return err
	}
	v.None = len(infos) == 0
	states, err := s.Store.SourceStates()
	if err != nil {
		return err
	}
	byKey := map[string]core.SourceState{}
	for _, st := range states {
		byKey[st.Key] = st
	}
	now := s.now()
	counts, err := s.Store.SourceCounts(now.Add(-30*24*time.Hour), s.Flavour.SourceKey)
	if err != nil {
		return err
	}
	f := s.Flavour
	loc := f.Loc()
	day := func(t time.Time) string { return core.DateDay(core.Date{At: t, Time: true}, loc) }
	platforms := sGroup{Title: "Platforms", Note: f.PlatformNoteWord()}
	orgs := sGroup{Title: "Individual " + f.OrgNounsWord(), Note: f.OrgNoteWord()}
	for _, in := range infos {
		st := byKey[in.Key]
		c := counts[in.Key]
		row := sRow{SID: SourceID(in.Key), Name: in.Name, Note: in.Note, Back: v.Back, Status: "running", Paused: st.Paused,
			Last: core.Relative(st.LastSuccess, now, loc), Next: "Not planned", Delivered: c.Delivered, Matched: c.Matched,
			Focus: focus == "pause-"+SourceID(in.Key)}
		switch {
		case st.Paused:
			row.Status = "paused"
		case st.Failures > 0:
			row.Status = "other"
			if st.ErrorKind == "auth" || st.ErrorKind == "robots" {
				row.Status = st.ErrorKind
			}
			v.Notices = append(v.Notices, sNotice{SID: row.SID, Name: in.Name, Back: v.Back, Kind: st.ErrorKind, Day: day(st.FailingSince), LastError: st.LastError})
		default:
			every := st.Every
			if every == 0 {
				every = s.Interval
			}
			next := now
			if !st.LastSuccess.IsZero() {
				next = st.LastSuccess.Add(every)
			}
			if st.SkipUntil.After(next) {
				next = st.SkipUntil
			}
			if next.Before(now) {
				next = now // overdue: the next poll reads it
			}
			row.Next = core.Relative(next, now, loc)
		}
		if in.Scope == core.ScopeOrganisation {
			orgs.Rows = append(orgs.Rows, row)
		} else {
			platforms.Rows = append(platforms.Rows, row)
		}
		if v.Settings == nil || settings == row.SID {
			v.Settings = s.sourceSettingsOf(in, st, c)
		}
	}
	for _, g := range []sGroup{platforms, orgs} {
		if len(g.Rows) > 0 {
			v.Groups = append(v.Groups, g)
		}
	}
	return nil
}

// sourceSettingsOf returns the settings sheet of in.
func (s *Server) sourceSettingsOf(in core.SourceInfo, st core.SourceState, c store.SourceCount) *sSettings {
	set := &sSettings{SID: SourceID(in.Key), Name: in.Name, Back: "/sources?settings=" + SourceID(in.Key) + "#settings",
		Asks: in.Asks, Ask: "searches", ItemWord: s.Flavour.ItemWord(), Delivered: c.Delivered, Unmatched: c.Delivered - c.Matched,
		Config: in.Config, ReadNow: s.ReadNow != nil}
	if st.Ask == "all" {
		set.Ask = "all"
	}
	every := st.Every
	if every == 0 {
		every = s.Interval
	}
	choices := slices.Clone(sourceIntervals)
	if s.Interval > 0 && !slices.Contains(choices, s.Interval) {
		choices = append(choices, s.Interval)
	}
	if every > 0 && !slices.Contains(choices, every) {
		choices = append(choices, every)
	}
	for _, d := range choices {
		set.Every = append(set.Every, sOption{Value: d.String(), Text: sourceEvery(d), Selected: d == every})
	}
	return set
}

// sourceForm parses a POST of the Sources page and finds its source.
func (s *Server) sourceForm(w http.ResponseWriter, r *http.Request) (core.SourceInfo, bool) {
	if !ParseForm(w, r) {
		return core.SourceInfo{}, false
	}
	in, ok, err := s.sourceBySID(r.PostFormValue("sid"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return in, false
	}
	if !ok {
		http.Error(w, "No such source.", http.StatusNotFound) // not, or no longer, one of the app's
		return in, false
	}
	return in, true
}

// sourceBack is the local page a form returns to, by default the Sources page.
func sourceBack(r *http.Request) string {
	if b := r.PostFormValue("back"); strings.HasPrefix(b, "/") {
		return b
	}
	return "/sources"
}

// sourcePause handles POST /sources/pause: sid, paused ("1" pauses), back.
func (s *Server) sourcePause(w http.ResponseWriter, r *http.Request) {
	in, ok := s.sourceForm(w, r)
	if !ok {
		return
	}
	paused := r.PostFormValue("paused") == "1"
	err := s.Store.SetSourcePaused(in.Key, paused)
	Redirect(w, r, focusBack(r, sourceBack(r), "pause-"+SourceID(in.Key)), "", err)
}

// sourceSettings handles POST /sources/settings: sid, every, ask.
func (s *Server) sourceSettings(w http.ResponseWriter, r *http.Request) {
	in, ok := s.sourceForm(w, r)
	if !ok {
		return
	}
	to := "/sources?settings=" + SourceID(in.Key) + "#settings"
	every, err := time.ParseDuration(r.PostFormValue("every"))
	if err != nil || every <= 0 {
		Redirect(w, r, to, "", errors.New("Pick how often to read it."))
		return
	}
	if every == s.Interval {
		every = 0 // follows the app's interval
	}
	ask := ""
	if in.Asks && r.PostFormValue("ask") == "all" {
		ask = "all"
	}
	if err := s.Store.SetSourceSettings(in.Key, every, ask); err != nil {
		Redirect(w, r, to, "", err)
		return
	}
	Redirect(w, r, to, in.Name+" settings saved.", nil)
}

// sourceRead handles POST /sources/read: sid, back. "Read X now", "Sign
// in again" and "Try again" all read the source at the next poll.
func (s *Server) sourceRead(w http.ResponseWriter, r *http.Request) {
	in, ok := s.sourceForm(w, r)
	if !ok {
		return
	}
	if s.ReadNow == nil {
		http.Error(w, "Reading now is not available here.", http.StatusNotFound)
		return
	}
	if err := s.ReadNow(in.Key); err != nil {
		Redirect(w, r, sourceBack(r), "", err)
		return
	}
	Redirect(w, r, sourceBack(r), in.Name+" will be read within a minute.", nil)
}

// sourceAddForm reads the fields of "Add a source" and checks them; a problem
// is set as Err.
func sourceAddForm(r *http.Request) *sAdd {
	a := &sAdd{Scope: r.PostFormValue("scope"), Name: strings.TrimSpace(r.PostFormValue("name")),
		URL: strings.TrimSpace(r.PostFormValue("url")), Arrival: r.PostFormValue("arrival"), Kind: r.PostFormValue("kind")}
	if a.Scope != string(core.ScopeOrganisation) {
		a.Scope = string(core.ScopePlatform)
	}
	u, err := url.Parse(a.URL)
	switch {
	case a.Name == "":
		a.Err = "Give it a name."
	case err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Host == "":
		a.Err = "Enter a web address that starts with https://."
	case a.Arrival != string(core.ArrivalPage) && a.Arrival != string(core.ArrivalFeed):
		a.Err = "Pick a web page with a list or a feed."
	}
	return a
}

// source is the config entry of the added source.
func (a *sAdd) source() core.Source {
	src := core.Source{Type: "rss", Kind: a.Kind, Name: a.Name, URL: a.URL}
	if a.Arrival == string(core.ArrivalPage) {
		src.Type = "page"
	}
	if a.Scope == string(core.ScopeOrganisation) {
		src.Scope = core.ScopeOrganisation
	}
	return src
}

// sourceTestTimeout limits "Test this address".
const sourceTestTimeout = 30 * time.Second

// sourceTest handles POST /sources/test: name, url, scope, arrival, kind. It
// reads the address once and shows what it found; nothing is saved.
func (s *Server) sourceTest(w http.ResponseWriter, r *http.Request) {
	if !s.AddSources {
		http.NotFound(w, r)
		return
	}
	if !ParseForm(w, r) {
		return
	}
	a := sourceAddForm(r)
	if a.Err != "" {
		s.renderSources(w, r, http.StatusUnprocessableEntity, a, "")
		return
	}
	a.Tested = true
	client := s.Client
	if client == nil {
		client = sources.NewClient(s.App)
	}
	ctx, cancel := context.WithTimeout(r.Context(), sourceTestTimeout)
	defer cancel()
	src := a.source()
	var res sources.Result
	var err error
	if src.Type == "page" {
		res, err = client.FetchPage(ctx, src, "", "")
	} else {
		res, err = client.FetchFeed(ctx, src.URL, "", "")
	}
	switch {
	case errors.Is(err, sources.ErrRobots):
		a.Fail = "The site's robots.txt does not allow reading this address."
	case err != nil && strings.HasPrefix(err.Error(), "parse feed"):
		a.Fail = "This address is not an RSS or Atom feed."
	case err != nil:
		a.Fail = "It could not be read: " + err.Error() + "."
	case len(res.Entries) == 0 && src.Type == "page":
		a.Fail = "Nothing found: the page has no links to pages below it."
	case len(res.Entries) == 0:
		a.Fail = "Nothing found: the feed is empty."
	}
	a.Found = len(res.Entries)
	for _, en := range res.Entries[:min(len(res.Entries), 5)] {
		host := ""
		if u, err := url.Parse(en.URL); err == nil {
			host = u.Hostname()
		}
		a.Entries = append(a.Entries, sFound{Title: en.Title, Host: host})
	}
	s.renderSources(w, r, http.StatusOK, a, "")
}

// sourceAdd handles POST /sources/add: the fields of the test. It adds the
// source to the config file; the next poll reads it.
func (s *Server) sourceAdd(w http.ResponseWriter, r *http.Request) {
	if !s.AddSources {
		http.NotFound(w, r)
		return
	}
	if !ParseForm(w, r) {
		return
	}
	a := sourceAddForm(r)
	if a.Err == "" {
		if err := config.AddSource(s.ConfigPath, a.source(), s.Flavour.Kinds); err != nil {
			a.Err = err.Error()
		}
	}
	if a.Err != "" {
		s.renderSources(w, r, http.StatusUnprocessableEntity, a, "")
		return
	}
	Redirect(w, r, "/sources", "Added "+a.Name+".", nil)
}

// sFuncs are the template funcs of the Sources page; keys start with "s"
// and a capital.
func (s *Server) sFuncs() template.FuncMap { return nil }
