package web

import (
	"cmp"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/match"
	"github.com/0xandi/foghorn/kit/store"
)

// The Searches page shows one card per search, with its numbers, a menu to
// pause or delete it and a button to its settings. The search modal edits a
// new or stored search on top of the cards. Its state lives in the form
// (hidden inputs), so every change also works without JavaScript: a pill or
// a word button posts the draft with one operation and gets the modal back.
// With JavaScript, htmx asks for a new preview on every change.

// previewLimit is how many items the preview lists.
const previewLimit = 20

// searchesView is the Searches page, with the modal when Modal is set.
type searchesView struct {
	View
	Cards []qCard
	Focus string // id of the element that gets autofocus
	Undo  *Undo
	Modal *qModal
}

// qCard is one search's card.
type qCard struct {
	core.Search
	Count store.SearchCount
	Tell  string // the footer line
	Menu  bool   // its menu is open
	Focus string // id of the element that gets autofocus on the page
	URL   string // of a managed search: the page where it is edited, or ""
}

// qModal is the search modal.
type qModal struct {
	Heading string // "New search" or "Search settings"
	ID      int64  // 0 for a new search
	Opener  string // id of the element Cancel goes back to
	Focus   string // id of the element that gets autofocus
	Name    string

	Choices       []qGroup // Look for, Form of support, Stage
	Words, Not    []string
	WordsNew      string
	NotNew        string
	WordsErr      string
	NotErr        string
	Codes         *qGroup
	OrgLabel      string
	Org           string   // the first organisation part, in the text field
	OrgMore       []string // further parts (set elsewhere), kept as hidden fields
	Places        *qGroup
	Amounts, Days []qOption
	AmountLabel   string
	DaysLabel     string
	HasAmount     bool
	NoAmount      bool
	Platforms     *qGroup
	Organisations *qGroup
	SourcesErr    string
	Tell          qGroup
	Preview       qPreview
}

// qGroup is a group of pills. Each pressed pill keeps its value in a hidden
// field named List.
type qGroup struct {
	Label string
	List  string // form field and list of the operation: kinds, codes, sources, notify, ...
	Op    string // "flip" or "set"
	Pills []qPill
	Note  string // muted line under the pills
	Err   string
}

// qPill is one pill of a group.
type qPill struct {
	ID, Value, Label string
	On, Focus        bool
}

// qOption is an option of a select.
type qOption struct {
	Value, Label string
	On           bool
}

// qPreview is the preview section.
type qPreview struct {
	View
	Count, Open int
	Hits        []engine.PreviewHit
	More        int
	Err         string
}

// qFuncs are the template funcs of the Searches page; keys start with "q"
// and a capital.
func (s *Server) qFuncs() template.FuncMap {
	return template.FuncMap{
		// qDrop says whether the preview offers to remove the hit's word.
		"qDrop": func(h core.Hit) bool { return h.Where == core.HitTitle || h.Where == core.HitText },
	}
}

// draft is a search being edited, as the modal's form holds it: every
// pressed pill listed, "all" not yet stored as empty.
type draft struct {
	core.Search
	opener           string
	wordsNew, notNew string
	errs             qErrs  // shown next to their fields
	focus            string // what the operation came from: "words", "not_", "<list>:<value>"
}

// tell is the footer line of a card.
func tell(sr core.Search) string {
	switch {
	case sr.Paused:
		return "Paused"
	case sr.AsRated:
		return "Alerts at once, the rest daily"
	case sr.Notify == core.NotifyNow:
		return "Tells you at once"
	case sr.Notify == core.NotifyNever:
		return "Does not tell you"
	}
	return "Daily summary"
}

// cards loads the cards of every search not deleted; menu is the id of the
// card whose menu is open, focus the id of the element with autofocus.
func (s *Server) cards(menu int64, focus string) ([]qCard, error) {
	list, err := s.Store.Searches()
	if err != nil {
		return nil, err
	}
	now := s.now()
	counts, err := s.Store.SearchCounts(s.Flavour.Deadline, now, engine.Today(now, s.Flavour.Loc()))
	if err != nil {
		return nil, err
	}
	out := make([]qCard, len(list))
	for i, sr := range list {
		out[i] = qCard{Search: sr, Count: counts[sr.ID], Tell: tell(sr), Menu: sr.ID == menu, Focus: focus}
		if sr.Managed != "" && s.ManagedURL != nil {
			out[i].URL = s.ManagedURL(sr)
		}
	}
	return out, nil
}

// searches renders GET /searches.
func (s *Server) searches(w http.ResponseWriter, r *http.Request) {
	v := &searchesView{View: View{Page: "searches", Title: "Searches"}, Focus: r.URL.Query().Get("focus")}
	menu, _ := strconv.ParseInt(Last(r, "menu"), 10, 64)
	var err error
	if v.Cards, err = s.cards(menu, v.Focus); err != nil {
		v.Err = err.Error()
	}
	if id, err := strconv.ParseInt(r.URL.Query().Get("undo"), 10, 64); err == nil {
		if sr, err := s.Store.Search(id); err == nil && !sr.DeletedAt.IsZero() {
			v.Undo = &Undo{Text: "“" + sr.Name + "” deleted.", Action: "/searches/restore", Fields: []Field{{"id", strconv.FormatInt(id, 10)}}}
		}
	}
	s.Render(w, r, http.StatusOK, v)
}

// searchNew renders GET /searches/new: the modal with a new draft that
// presses every kind and source (all, including those added later).
func (s *Server) searchNew(w http.ResponseWriter, r *http.Request) {
	d := &draft{Search: core.Search{NoAmount: true, Notify: core.NotifySummary}, opener: "new-search"}
	s.expand(&d.Search, s.infos())
	s.renderModal(w, r, http.StatusOK, d)
}

// searchEdit renders GET /searches/edit?id=: the modal with a stored search.
func (s *Server) searchEdit(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	sr, err := s.Store.Search(id)
	if err != nil || !sr.DeletedAt.IsZero() {
		http.Error(w, "No such search.", http.StatusNotFound)
		return
	}
	if sr.Managed != "" {
		Redirect(w, r, "/searches", "", store.ErrManaged)
		return
	}
	d := &draft{Search: *sr, opener: fmt.Sprintf("settings-%d", id)}
	s.expand(&d.Search, s.infos())
	s.renderModal(w, r, http.StatusOK, d)
}

// searchDraft handles POST /searches/draft: one operation on the posted
// draft, then the modal again. It saves nothing.
func (s *Server) searchDraft(w http.ResponseWriter, r *http.Request) {
	if !ParseForm(w, r) {
		return
	}
	infos := s.infos()
	d := s.parseDraft(r, infos)
	op := r.PostFormValue("op")
	switch {
	case op == "add":
		d.add()
	default:
		verb, rest, _ := strings.Cut(op, ":")
		list, value, _ := strings.Cut(rest, ":")
		switch verb {
		case "drop":
			d.drop(list, value)
		case "flip":
			d.flip(list, value, infos)
		case "set":
			if list == "notify" {
				d.Notify = core.Notify(value)
				d.focus = "notify:" + value
			}
		}
	}
	s.renderModal(w, r, http.StatusOK, d)
}

// searchPreview handles POST /searches/preview: only the preview section of
// the posted draft, for htmx.
func (s *Server) searchPreview(w http.ResponseWriter, r *http.Request) {
	if !ParseForm(w, r) {
		return
	}
	d := s.parseDraft(r, s.infos())
	d.addQuietly()
	p := s.preview(d)
	p.View = View{Page: "q-preview"}
	s.Render(w, r, http.StatusOK, &p)
}

// searchSave handles POST /searches/save: it checks the draft, saves it and
// rebuilds its matches (never notifying), or shows the modal with what is
// wrong.
func (s *Server) searchSave(w http.ResponseWriter, r *http.Request) {
	if !ParseForm(w, r) {
		return
	}
	infos := s.infos()
	d := s.parseDraft(r, infos)
	d.add()
	sr, errs := s.final(d, infos)
	d.errs.Words, d.errs.Not = cmp.Or(d.errs.Words, errs.Words), cmp.Or(d.errs.Not, errs.Not)
	d.errs.Choices, d.errs.Sources = errs.Choices, errs.Sources
	if d.errs.any() {
		d.focus = ""
		s.renderModal(w, r, http.StatusUnprocessableEntity, d)
		return
	}
	now := s.now()
	if sr.ID != 0 {
		stored, err := s.Store.Search(sr.ID)
		if err != nil || !stored.DeletedAt.IsZero() {
			http.Error(w, "No such search.", http.StatusNotFound)
			return
		}
		sr.Paused, sr.Subjects, sr.AsRated = stored.Paused, stored.Subjects, stored.AsRated // not in the form
		if infos == nil {
			sr.Sources = stored.Sources
		}
	}
	if err := s.Store.SaveSearch(&sr, now); err != nil {
		Redirect(w, r, "/searches", "", err)
		return
	}
	if _, err := engine.Rematch(s.Store, s.Flavour, sr.ID, now); err != nil {
		Redirect(w, r, fmt.Sprintf("/searches?focus=settings-%d", sr.ID), "", err)
		return
	}
	http.Redirect(w, r, fmt.Sprintf("/searches?focus=settings-%d", sr.ID), http.StatusSeeOther)
}

// searchID reads the posted id of a search.
func (s *Server) searchID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	if err != nil {
		return 0, errors.New("No such search.")
	}
	return id, nil
}

// searchPause handles POST /searches/pause: paused 1 pauses, else it
// resumes and rebuilds the matches.
func (s *Server) searchPause(w http.ResponseWriter, r *http.Request) {
	s.Post(func(r *http.Request) (string, string, error) {
		id, err := s.searchID(r)
		if err != nil {
			return "", "/searches", err
		}
		to := fmt.Sprintf("/searches?focus=menu-%d", id)
		paused := r.PostFormValue("paused") == "1"
		now := s.now()
		if err := s.Store.PauseSearch(id, paused, now); err != nil {
			return "", "/searches", err
		}
		if !paused {
			if _, err := engine.Rematch(s.Store, s.Flavour, id, now); err != nil {
				return "", to, err
			}
		}
		return "", to, nil
	}).ServeHTTP(w, r)
}

// searchDelete handles POST /searches/delete: it deletes at once and offers
// Undo.
func (s *Server) searchDelete(w http.ResponseWriter, r *http.Request) {
	s.Post(func(r *http.Request) (string, string, error) {
		id, err := s.searchID(r)
		if err != nil {
			return "", "/searches", err
		}
		if err := s.Store.DeleteSearch(id, s.now()); err != nil {
			return "", "/searches", err
		}
		return "", fmt.Sprintf("/searches?undo=%d", id), nil
	}).ServeHTTP(w, r)
}

// searchRestore handles POST /searches/restore: Undo of a delete.
func (s *Server) searchRestore(w http.ResponseWriter, r *http.Request) {
	s.Post(func(r *http.Request) (string, string, error) {
		id, err := s.searchID(r)
		if err != nil {
			return "", "/searches", err
		}
		now := s.now()
		if err := s.Store.RestoreSearch(id, now); err != nil {
			return "", "/searches", err
		}
		to := fmt.Sprintf("/searches?focus=menu-%d", id)
		if _, err := engine.Rematch(s.Store, s.Flavour, id, now); err != nil {
			return "", to, err
		}
		return "", to, nil
	}).ServeHTTP(w, r)
}

// infos are the sources the editor offers, nil when the app does not
// describe them or has none (then a search keeps the sources it has).
func (s *Server) infos() []core.SourceInfo {
	if s.Describe == nil {
		return nil
	}
	infos, err := s.Describe()
	if err != nil {
		s.Logger().Error("web: describe sources", "err", err)
		return nil
	}
	if len(infos) == 0 {
		return nil
	}
	return infos
}

// qChoices is a choice group of the editor and the draft's list of it.
type qChoices struct {
	label, list string
	choices     []core.Choice
	values      *[]string
}

// choiceLists are the flavour's choice groups the editor shows (two or
// more choices each) over the lists of sr.
func (s *Server) choiceLists(sr *core.Search) []qChoices {
	f := s.Flavour
	var out []qChoices
	for _, c := range []qChoices{
		{f.KindLabelWord(), "kinds", f.Kinds, &sr.Kinds},
		{f.FormLabelWord(), "forms", f.Forms, &sr.Forms},
		{f.StageLabelWord(), "stages", f.Stages, &sr.Stages},
	} {
		if len(c.choices) >= 2 {
			out = append(out, c)
		}
	}
	return out
}

// expand turns a stored search into a draft: an empty choice or source
// list (all) presses every pill.
func (s *Server) expand(sr *core.Search, infos []core.SourceInfo) {
	for _, c := range s.choiceLists(sr) {
		if len(*c.values) == 0 {
			for _, ch := range c.choices {
				*c.values = append(*c.values, ch.Value)
			}
		}
	}
	if len(sr.Sources) == 0 {
		for _, in := range infos {
			sr.Sources = append(sr.Sources, in.Key)
		}
	}
}

// parseDraft reads the modal's form. Sources come as SourceIDs and are
// mapped back to keys through infos; unknown ones are dropped.
func (s *Server) parseDraft(r *http.Request, infos []core.SourceInfo) *draft {
	f := r.PostForm
	d := &draft{opener: f.Get("opener"), wordsNew: f.Get("words_new"), notNew: f.Get("not_new")}
	d.ID, _ = strconv.ParseInt(f.Get("id"), 10, 64)
	d.Name = f.Get("name")
	d.Words, d.Not = f["words"], f["not"]
	d.Kinds, d.Forms, d.Stages = f["kinds"], f["forms"], f["stages"]
	d.Codes, d.Places = f["codes"], f["places"]
	for _, o := range f["orgs"] {
		if o = strings.TrimSpace(o); o != "" {
			d.Orgs = append(d.Orgs, o)
		}
	}
	d.MinAmount, _ = strconv.ParseFloat(f.Get("min_amount"), 64)
	d.MinDays, _ = strconv.Atoi(f.Get("min_days"))
	d.NoAmount = s.Flavour.Amount == "" || f.Get("no_amount_set") != "1" || f.Get("no_amount") == "1"
	for _, sid := range f["sources"] {
		if i := slices.IndexFunc(infos, func(in core.SourceInfo) bool { return SourceID(in.Key) == sid }); i >= 0 {
			d.Sources = append(d.Sources, infos[i].Key)
		}
	}
	d.Notify = core.Notify(f.Get("notify"))
	return d
}

// add adds the typed words to their lists; a word that is not valid stays
// in its field with the error under it.
func (d *draft) add() {
	if t := strings.TrimSpace(d.wordsNew); t != "" {
		d.focus = "words"
		if err := match.Valid(t); err != nil {
			d.errs.Words = err.Error()
		} else {
			d.Words, d.wordsNew = addWord(d.Words, t), ""
		}
	}
	if t := strings.TrimSpace(d.notNew); t != "" {
		if d.focus == "" {
			d.focus = "not_"
		}
		if err := match.Valid(t); err != nil {
			d.errs.Not = err.Error()
		} else {
			d.Not, d.notNew = addWord(d.Not, t), ""
		}
	}
}

// addQuietly adds the typed words that are valid, for the preview.
func (d *draft) addQuietly() {
	if t := strings.TrimSpace(d.wordsNew); match.Valid(t) == nil {
		d.Words = addWord(d.Words, t)
	}
	if t := strings.TrimSpace(d.notNew); match.Valid(t) == nil {
		d.Not = addWord(d.Not, t)
	}
}

// addWord appends w unless the list has it in any case.
func addWord(list []string, w string) []string {
	if slices.ContainsFunc(list, func(have string) bool { return strings.EqualFold(have, w) }) {
		return list
	}
	return append(list, w)
}

// drop removes value from the words or the excluded words.
func (d *draft) drop(list, value string) {
	switch list {
	case "words":
		d.Words, d.focus = slices.DeleteFunc(d.Words, func(w string) bool { return w == value }), "words"
	case "not":
		d.Not, d.focus = slices.DeleteFunc(d.Not, func(w string) bool { return w == value }), "not_"
	}
}

// flip presses or releases one pill. For sources value is a SourceID.
func (d *draft) flip(list, value string, infos []core.SourceInfo) {
	var values *[]string
	switch list {
	case "kinds":
		values = &d.Kinds
	case "forms":
		values = &d.Forms
	case "stages":
		values = &d.Stages
	case "codes":
		values = &d.Codes
	case "places":
		values = &d.Places
	case "sources":
		i := slices.IndexFunc(infos, func(in core.SourceInfo) bool { return SourceID(in.Key) == value })
		if i < 0 {
			return
		}
		values = &d.Sources
		d.focus = "sources:" + value
		value = infos[i].Key
	default:
		return
	}
	if d.focus == "" {
		d.focus = list + ":" + value
	}
	if slices.Contains(*values, value) {
		*values = slices.DeleteFunc(*values, func(v string) bool { return v == value })
	} else {
		*values = append(*values, value)
	}
}

// noneSource is a source key no item has: a search limited to it finds
// nothing. The preview uses it while a group that needs a pressed pill has
// none.
const noneSource = ""

// qErrs are the problems of a draft, each shown next to its field.
type qErrs struct {
	Words, Not string
	Choices    map[string]string // by list: kinds, forms, stages
	Sources    string
}

func (e qErrs) any() bool {
	return e.Words != "" || e.Not != "" || len(e.Choices) > 0 || e.Sources != ""
}

// final returns the search a draft saves, cleaned, with every fully pressed
// group stored as empty (all), and what is wrong with it: words that are
// not valid, a choice group or the sources with no pressed pill.
func (s *Server) final(d *draft, infos []core.SourceInfo) (core.Search, qErrs) {
	sr, errs := d.Search, qErrs{}
	for _, c := range s.choiceLists(&sr) {
		switch {
		case len(*c.values) == 0:
			if errs.Choices == nil {
				errs.Choices = map[string]string{}
			}
			errs.Choices[c.list] = "Pick at least one."
		case allOf(*c.values, c.choices):
			*c.values = nil
		}
	}
	if infos != nil {
		switch {
		case len(sr.Sources) == 0:
			errs.Sources = "Pick at least one source."
		case !slices.ContainsFunc(infos, func(in core.SourceInfo) bool { return !slices.Contains(sr.Sources, in.Key) }):
			sr.Sources = nil // every source pressed: all, also those added later
		}
	}
	errs.Words, errs.Not = firstInvalid(sr.Words), firstInvalid(sr.Not)
	if !sr.Notify.Valid() {
		sr.Notify = core.NotifySummary
	}
	sr.Clean()
	return sr, errs
}

// firstInvalid is the error of the first word that is not valid, or "".
func firstInvalid(words []string) string {
	for _, w := range words {
		if err := match.Valid(w); err != nil {
			return err.Error()
		}
	}
	return ""
}

// allOf reports whether values holds every choice.
func allOf(values []string, choices []core.Choice) bool {
	for _, c := range choices {
		if !slices.Contains(values, c.Value) {
			return false
		}
	}
	return true
}

// preview runs the draft over the open items. Words that are not valid
// are left out; a group without a pressed pill finds nothing.
func (s *Server) preview(d *draft) qPreview {
	sr, errs := s.final(d, s.infos())
	if len(errs.Choices) > 0 || errs.Sources != "" {
		sr.Sources = []string{noneSource}
	}
	valid := func(w string) bool { return match.Valid(w) != nil }
	sr.Words = slices.DeleteFunc(slices.Clone(sr.Words), valid)
	sr.Not = slices.DeleteFunc(slices.Clone(sr.Not), valid)
	res, err := engine.Preview(s.Store, s.Flavour, sr, s.now(), previewLimit)
	p := qPreview{Count: res.Count, Open: res.Open, Hits: res.Hits, More: res.Count - len(res.Hits)}
	if err != nil {
		p.Err = err.Error()
	}
	return p
}

// renderModal renders the Searches page with the modal of draft d.
func (s *Server) renderModal(w http.ResponseWriter, r *http.Request, code int, d *draft) {
	m := s.modal(d)
	v := &searchesView{View: View{Page: "searches", Title: m.Heading, Stack: true}, Modal: m}
	var err error
	if v.Cards, err = s.cards(0, ""); err != nil {
		v.Err = err.Error()
	}
	s.Render(w, r, code, v)
}

// modal builds the modal's view of draft d.
func (s *Server) modal(d *draft) *qModal {
	f := s.Flavour
	m := &qModal{Heading: "New search", ID: d.ID, Opener: cmp.Or(d.opener, "new-search"), Name: d.Name,
		Words: d.Words, Not: d.Not, WordsNew: d.wordsNew, NotNew: d.notNew,
		NoAmount: d.NoAmount, HasAmount: f.Amount != "",
		WordsErr: d.errs.Words, NotErr: d.errs.Not, SourcesErr: d.errs.Sources}
	if d.ID != 0 {
		m.Heading = "Search settings"
	}
	if f.HasOrgs() || len(d.Orgs) > 0 {
		m.OrgLabel = f.OrgLabelWord()
	}
	for _, c := range s.choiceLists(&d.Search) {
		g := pills(c.label, c.list, "flip", 0, *c.values, c.choices, d.focus)
		for i := range g.Pills {
			g.Pills[i].Label = cmp.Or(c.choices[i].Plural, c.choices[i].Name)
		}
		g.Err = d.errs.Choices[c.list]
		m.Choices = append(m.Choices, *g)
	}
	m.Codes = pills(f.CodesLabelWord(), "codes", "flip", 0, d.Codes, f.Codes, d.focus)
	if len(d.Orgs) > 0 {
		m.Org, m.OrgMore = d.Orgs[0], d.Orgs[1:]
	}
	if f.Place != "" {
		codes, err := s.Store.PlaceCounts(f.Place, 8)
		if err != nil {
			s.Logger().Error("web: place counts", "err", err)
		}
		for _, p := range d.Places {
			if i := slices.IndexFunc(codes, func(c string) bool { return strings.EqualFold(c, p) }); i >= 0 {
				codes[i] = p // as the search spells it, so its pill is pressed
			} else {
				codes = append(codes, p)
			}
		}
		var choices []core.Choice
		for _, c := range codes {
			choices = append(choices, core.Choice{Value: c, Name: core.PlaceName(c)})
		}
		m.Places = pills("Place, none means everywhere", "places", "flip", 0, d.Places, choices, d.focus)
	}
	if f.Amount != "" {
		m.AmountLabel, m.Amounts = upperFirst(f.AmountWord())+" at least", amountOptions(f, d.MinAmount)
	}
	if f.Deadline != "" {
		m.DaysLabel, m.Days = f.DaysLabelWord(), dayOptions(f, d.MinDays)
	}
	// Sources are named by SourceID in the form: keys may hold tokens.
	var platforms, orgs []core.Choice
	for _, in := range s.infos() {
		ch := core.Choice{Value: SourceID(in.Key), Name: in.Name}
		if in.Scope == core.ScopeOrganisation {
			orgs = append(orgs, ch)
		} else {
			platforms = append(platforms, ch)
		}
	}
	pressed := make([]string, len(d.Sources))
	for i, k := range d.Sources {
		pressed[i] = SourceID(k)
	}
	m.Platforms = pills("Platforms to read", "sources", "flip", 0, pressed, platforms, d.focus)
	m.Organisations = pills("Individual "+f.OrgNounsWord()+" to read", "sources", "flip", len(platforms), pressed, orgs, d.focus)
	notify := d.Notify
	if !notify.Valid() {
		notify = core.NotifySummary
	}
	m.Tell = *pills("Tell me", "notify", "set", 0, []string{string(notify)}, []core.Choice{
		{Value: string(core.NotifyNow), Name: "At once"},
		{Value: string(core.NotifySummary), Name: "In the daily summary"},
		{Value: string(core.NotifyNever), Name: "Never"},
	}, d.focus)
	if notify == core.NotifyNow {
		m.Tell.Note = f.NowNote
	}

	// Focus stays where the operation came from: a pill, a word field, or
	// the first field with an error; else the name.
	switch {
	case strings.Contains(d.focus, ":"): // a pill has it
	case d.focus == "words" || d.focus == "not_":
		m.Focus = d.focus
	case m.WordsErr != "":
		m.Focus = "words"
	case m.NotErr != "":
		m.Focus = "not_"
	default:
		m.Focus = "nm"
	}
	cp := *d
	cp.Words, cp.Not = slices.Clone(d.Words), slices.Clone(d.Not)
	cp.addQuietly()
	m.Preview = s.preview(&cp)
	return m
}

// pills builds a group of pills, nil without choices. Pill ids are
// "p-<list>-<n>", n counting from first; the pill named by focus
// ("<list>:<value>") gets autofocus.
func pills(label, list, op string, first int, pressed []string, choices []core.Choice, focus string) *qGroup {
	if len(choices) == 0 {
		return nil
	}
	g := &qGroup{Label: label, List: list, Op: op}
	for i, c := range choices {
		g.Pills = append(g.Pills, qPill{ID: fmt.Sprintf("p-%s-%d", list, first+i), Value: c.Value, Label: c.Name,
			On: slices.Contains(pressed, c.Value), Focus: focus == list+":"+c.Value})
	}
	return g
}

// amountOptions are "Any amount", with the flavour's word for it, and the flavour's amounts ("50k EUR"),
// plus the search's own when it is not among them.
func amountOptions(f *core.Flavour, have float64) []qOption {
	amounts := slices.Clone(f.Amounts)
	if have > 0 && !slices.Contains(amounts, have) {
		amounts = append(amounts, have)
		slices.Sort(amounts)
	}
	out := []qOption{{Value: "0", Label: "Any " + f.AmountWord(), On: have <= 0}}
	for _, a := range amounts {
		num, _ := core.MoneyShort(core.Money{Amount: a})
		out = append(out, qOption{Value: strconv.FormatFloat(a, 'f', -1, 64), Label: strings.TrimSpace(num + " " + f.Currency), On: a == have})
	}
	return out
}

// dayOptions are "Any time left" and "At least 7 days" for the flavour's
// days, plus the search's own when it is not among them.
func dayOptions(f *core.Flavour, have int) []qOption {
	days := slices.Clone(f.Days)
	if have > 0 && !slices.Contains(days, have) {
		days = append(days, have)
		slices.Sort(days)
	}
	out := []qOption{{Value: "0", Label: "Any time left", On: have <= 0}}
	for _, n := range days {
		out = append(out, qOption{Value: strconv.Itoa(n), Label: "At least " + core.Count(n, "day", "days"), On: n == have})
	}
	return out
}
