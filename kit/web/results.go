package web

import (
	"cmp"
	"errors"
	"fmt"
	"html/template"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/store"
)

// rLimit is how many rows Results shows.
const rLimit = 300

// rView is the page of Results or of Favourites.
type rView struct {
	View
	Q, Show, Type, Order string
	Subject              string // subject id, "" for all
	Subjects             []core.Subject
	Search               int64
	Open                 int64
	Placeholder          string
	Searches             []core.Search
	Orders               []rOption
	Shows, Types         []rPill
	Judged               string // "J of N judged"
	Table                rTable
	Closed               *rTable // Favourites: expired favourites
	Empty                template.HTML
	Nothing              bool // nothing is stored and there is no search yet: the template "nothing"
	More                 bool // more than rLimit rows
	Undo                 *Undo
}

// rOption is an option of a select.
type rOption struct {
	Value, Text string
	On          bool
}

// rPill is a filter pill with its count.
type rPill struct {
	ID, Name, Value, Text string
	N                     int
	On                    bool
}

// rTable is the list of items: its head and rows.
type rTable struct {
	Fav        bool // Favourites: no judgement column, no split
	TitleHead  string
	TitleWidth string
	Heads      []rHead
	Rows       []rRow
}

// rHead is the head of a fact column.
type rHead struct {
	Label, Width string
	Right        bool
}

// rRow is an item of the list.
type rRow struct {
	core.Item
	Fav                bool   // on Favourites
	Form               string // the GET form the title button belongs to
	Back               string // the page to return to after a change
	Hit                core.Hit
	Sub                string        // organisations under the title
	Date               template.HTML // when it was published, or else seen; without a Deadline
	Dates              template.HTML // both, in the opened item
	Tag                string        // its kind, or its level in an app without kinds
	Sources            int           // how many sources it came from
	Disagree           bool          // they disagree
	Cells              []rCell
	Opened             bool
	Focus              string        // id of the page's button to autofocus: ttl-, star-, rel- or irr-<id>
	Summary            template.HTML // the amount and the deadline in full
	Diffs              []core.Diff
	Links              []rLink
	SubjectURL, Status string // the subject's page, and what happened to the item
	Keys               string
	Facts              []rFact // those not in Summary, only the known ones
	Posts              []rLink // later posts of its own source
	Reports            []rLink // other sources' reports of the same matter
	Split              bool    // can be separated
	Merge              bool    // was separated: can be merged again
}

// rCell is a fact cell of a row.
type rCell struct {
	Label, Class string
	HTML         template.HTML
}

// rLink links to a source's own page of the item. Title is set for a report,
// and for a further record of the same source; URL is "" without a web page.
type rLink struct{ Name, Title, URL string }

// rFact is a known fact of the opened item.
type rFact struct {
	Label string
	HTML  template.HTML
}

// rShow is a Show pill: its value and label.
type rShow struct{ value, text string }

// rShows are the Show pills. The first four show items the searches found
// (rShowTest); the others, rStored, everything stored: by level, which only an
// app without kinds shows in the list, and all of it.
func (s *Server) rShows() []rShow {
	shows := []rShow{{"all", "All"}, {"new", "New"}, {"judge", "To judge"}, {"fav", "Favourites"}}
	if len(s.Flavour.Kinds) == 0 {
		shows = append(shows, rShow{"alert", "Alerts"}, rShow{"digest", "Digest"})
	}
	return append(shows, rShow{"dropped", "Dropped"}, rShow{"stored", "Everything stored"})
}

// rStored is the filter of the Show views that are not limited to what is
// open and what a search found: every item of a level, and every stored one.
func rStored(show string) (f store.ItemFilter, ok bool) {
	switch show {
	case "alert", "digest":
		return store.ItemFilter{Level: core.Level(show)}, true
	case "dropped":
		return store.ItemFilter{MinLevel: core.LevelDrop, Level: core.LevelDrop}, true
	case "stored":
		return store.ItemFilter{MinLevel: core.LevelDrop}, true
	}
	return f, false
}

// rShowTest reports whether it belongs to the Show view show.
func rShowTest(show string, it core.Item, now time.Time) bool {
	switch show {
	case "new":
		return !it.SeenAt.Before(now.Add(-24 * time.Hour))
	case "judge":
		return it.Verdict == ""
	case "fav":
		return it.Favourite
	}
	return true
}

// rBase is the filter of the items the pages show: open ones of any level
// matched by a search not deleted, or every open item when there is no
// search. hasSearch says whether there is one.
func (s *Server) rBase(now time.Time) (f store.ItemFilter, hasSearch bool, err error) {
	fl := s.Flavour
	f = store.ItemFilter{MinLevel: core.LevelDrop}
	if fl.Deadline != "" {
		f.DeadlineKey, f.Open, f.Now, f.Today = fl.Deadline, true, now, engine.Today(now, fl.Loc())
	}
	searches, err := s.Store.Searches()
	if err != nil {
		return f, false, err
	}
	if len(searches) > 0 {
		f.SearchID = store.AnySearch
	}
	return f, len(searches) > 0, nil
}

// rHit is the hit to mark in a title: that of search searchID when it is
// set, else the first title hit (matches are in search order).
func rHit(ms []core.Match, searchID int64) core.Hit {
	for _, m := range ms {
		if searchID > 0 {
			if m.SearchID == searchID {
				return m.Hit
			}
			continue
		}
		if m.Where == core.HitTitle {
			return m.Hit
		}
	}
	return core.Hit{}
}

// rSourceNames names source keys for people: as Describe names them, else
// as sourceName does.
func (s *Server) rSourceNames() func(string) string {
	names := map[string]string{}
	if s.Describe != nil {
		if infos, err := s.Describe(); err == nil {
			for _, in := range infos {
				if in.Name != "" {
					names[in.Key] = in.Name
				}
			}
		}
	}
	return func(key string) string {
		if n, ok := names[key]; ok {
			return n
		}
		if n, ok := names[s.Flavour.SourceKey(key)]; ok {
			return n
		}
		return s.sourceName(key)
	}
}

// rID parses an item id; 0 when it is none.
func rID(v string) int64 {
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id < 0 {
		return 0
	}
	return id
}

// rHeads returns the fact columns' heads and the title column's width:
// what is left of 100% after the columns, the star (5%) and, unless fav,
// the judgement (12%).
func (s *Server) rHeads(fav bool) ([]rHead, string) {
	f := s.Flavour
	left := 100.0 - 5
	if !fav {
		left -= 12
	}
	var heads []rHead
	for _, key := range f.Columns {
		fa, ok := f.Fact(key)
		if !ok {
			continue
		}
		w, _ := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(fa.Width), "%"), 64)
		left -= w
		heads = append(heads, rHead{Label: fa.Label, Width: fa.Width, Right: fa.Type == core.FactMoney || fa.Type == core.FactDate})
	}
	return heads, strconv.FormatFloat(left, 'f', -1, 64) + "%"
}

// rRows prepares items as rows of the list. open is the opened item, back
// the page to return to, form the GET form of the title buttons, focus the id
// of the button that gets the focus.
func (s *Server) rRows(items []core.Item, fav bool, form, back string, open, searchID int64, focus string) ([]rRow, error) {
	if len(items) == 0 {
		return nil, nil
	}
	f := s.Flavour
	ids := make([]int64, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	matches, err := s.Store.MatchesOf(ids)
	if err != nil {
		return nil, err
	}
	ents, err := s.Store.ItemEntitiesOf(ids)
	if err != nil {
		return nil, err
	}
	recs, err := s.Store.RecordsOf(ids)
	if err != nil {
		return nil, err
	}
	names := s.rSourceNames()
	rows := make([]rRow, len(items))
	for i, it := range items {
		it.Matches = matches[it.ID]
		row := rRow{Item: it, Fav: fav, Form: form, Back: back, Focus: focus, Hit: rHit(it.Matches, searchID), Sub: s.sublineOf(ents[it.ID], it)}
		row.Sub = cmp.Or(row.Sub, names(it.SourceKey)) // no organisation known
		if k, ok := f.Kind(it.Kind); ok {
			row.Tag = k.Tag
		} else if len(f.Kinds) == 0 && it.Level != core.LevelDrop {
			row.Tag = upperFirst(string(it.Level)) // else the list could not tell an alert
		}
		seen := s.timeText(it.SeenAt)
		if it.Published.IsZero() {
			row.Date, row.Dates = "seen "+seen, "Seen: "+seen
		} else {
			row.Date = s.timeText(it.Published)
			row.Dates = "Published: " + row.Date + ". Seen: " + seen
		}
		if f.Deadline != "" {
			row.Date = "" // the list is about when things close
		}
		var keys []string
		for _, rc := range recs[it.ID] {
			if !slices.Contains(keys, rc.SourceKey) {
				keys = append(keys, rc.SourceKey)
			}
		}
		row.Sources = max(len(keys), 1)
		cp := it
		cp.Extra = append([]byte(nil), it.Extra...)
		row.Diffs = f.Resolve(&cp, recs[it.ID], names)
		row.Disagree = len(row.Diffs) > 0
		for n, key := range f.Columns {
			fa, ok := f.Fact(key)
			if !ok {
				continue
			}
			var class []string
			if fa.Type == core.FactMoney || fa.Type == core.FactDate {
				class = append(class, "r")
			}
			if n%2 == 0 {
				class = append(class, "c2")
			}
			row.Cells = append(row.Cells, rCell{Label: fa.Label, Class: strings.Join(class, " "), HTML: s.factCell(key, it)})
		}
		if it.ID == open {
			row.Opened = true
			var parts []string
			for _, key := range []string{f.Amount, f.Deadline} {
				if key != "" {
					parts = append(parts, string(s.factFull(key, it)))
				}
			}
			row.Summary = template.HTML(strings.Join(parts, ". "))
			for _, key := range keys {
				title := false
				for _, rc := range recs[it.ID] {
					if rc.SourceKey != key || !webURL(rc.URL) {
						continue
					}
					l := rLink{Name: names(key), URL: rc.URL}
					if title {
						l.Title = rc.Title
					}
					row.Links, title = append(row.Links, l), true
				}
			}
			if len(keys) == 0 && webURL(it.URL) {
				row.Links = []rLink{{Name: names(it.SourceKey), URL: it.URL}}
			}
			if s.SubjectURL != nil {
				row.SubjectURL = s.SubjectURL(it.SubjectID)
			}
			row.Status, row.Keys = status(it), strings.Join(it.Keys, ", ")
			for _, fa := range f.Facts {
				if _, ok := f.FactText(fa.Key, it); !ok || fa.Key == f.Amount || fa.Key == f.Deadline {
					continue
				}
				row.Facts = append(row.Facts, rFact{Label: fa.FullLabel(), HTML: s.factCell(fa.Key, it)})
			}
			posts, reports := it.SplitReports()
			row.Posts, row.Reports = reportLinks(posts, names), reportLinks(reports, names)
			if !fav {
				partners, err := s.Store.SplitPartners(it.ID)
				if err != nil {
					return nil, err
				}
				row.Merge = len(partners) > 0
				row.Split = !row.Merge && len(keys) >= 2
			}
		}
		rows[i] = row
	}
	return rows, nil
}

// reportLinks are the reports of an item as links.
func reportLinks(rs []core.Report, names func(string) string) []rLink {
	var out []rLink
	for _, r := range rs {
		l := rLink{Name: names(r.Source), Title: cmp.Or(r.Title, "(no title)")}
		if webURL(r.URL) {
			l.URL = r.URL
		}
		out = append(out, l)
	}
	return out
}

// hasShow reports whether show is one of the Show views.
func (s *Server) hasShow(show string) bool {
	return slices.ContainsFunc(s.rShows(), func(sh rShow) bool { return sh.value == show })
}

// oldInbox returns where GET / with the parameters of the former first page,
// level and the subject, leads now; "" without them.
func (s *Server) oldInbox(q url.Values) string {
	param := s.App.SubjectParam()
	if !q.Has("level") && !q.Has(param) {
		return ""
	}
	show := map[string]string{"alert": "alert", "digest": "digest", "drop": "dropped", "all": "stored"}[q.Get("level")]
	if !s.hasShow(show) {
		show = "all"
	}
	return (&rView{Show: show, Subject: q.Get(param)}).back(param)
}

// results renders GET /results: the items the searches found, or everything
// stored, filtered, counted and judged.
func (s *Server) results(w http.ResponseWriter, r *http.Request) {
	f := s.Flavour
	now := s.now()
	v := &rView{View: View{Page: "results", Title: f.ResultsWord()}, Placeholder: "Find a title"}
	if f.HasOrgs() {
		v.Placeholder += " or " + f.OrgNounWord()
	}
	v.Table.TitleHead = f.TitleHeadWord()
	v.Table.Heads, v.Table.TitleWidth = s.rHeads(false)
	fail := func(err error) {
		if err != nil && v.Err == "" {
			v.Err = err.Error()
		}
	}
	v.Q = Last(r, "q")
	v.Search = rID(Last(r, "search"))
	v.Open = rID(Last(r, "open"))
	param := s.App.SubjectParam()
	v.Subject = Last(r, param)
	v.Show = Last(r, "show")
	if !s.hasShow(v.Show) {
		v.Show = "all"
	}
	if len(f.Kinds) >= 2 {
		if t := Last(r, "type"); slices.ContainsFunc(f.Kinds, func(c core.Choice) bool { return c.Value == t }) {
			v.Type = t
		}
	}
	if f.Deadline != "" {
		v.Orders = append(v.Orders, rOption{Value: "closing", Text: upperFirst(dashWord(f.Closing, "closing")) + " first"})
	}
	if f.Amount != "" {
		v.Orders = append(v.Orders, rOption{Value: "amount", Text: "Highest " + f.AmountWord()})
	}
	if len(v.Orders) > 0 {
		v.Order = v.Orders[0].Value
		o := Last(r, "order")
		for i := range v.Orders {
			if v.Orders[i].Value == o {
				v.Order = o
			}
		}
		for i := range v.Orders {
			v.Orders[i].On = v.Orders[i].Value == v.Order
		}
	}

	var err error
	v.Searches, err = s.Store.Searches()
	fail(err)
	v.Subjects, err = s.Store.Subjects()
	fail(err)
	if len(v.Subjects) < 2 && v.Subject == "" {
		v.Subjects = nil // nothing to choose
	}
	base, hasSearch, err := s.rBase(now)
	fail(err)
	all, err := s.Store.Count(base)
	fail(err)
	unjudged := base
	unjudged.Verdict = "none"
	none, err := s.Store.Count(unjudged)
	fail(err)
	v.Judged = fmt.Sprintf("%d of %d judged", all-none, all)

	narrow := func(fl store.ItemFilter) store.ItemFilter {
		fl.Query, fl.SubjectID = v.Q, v.Subject
		if v.Search > 0 {
			fl.SearchID = v.Search
		}
		fl.Order, fl.DeadlineKey = v.Order, f.Deadline
		fl.AmountKey, fl.AmountCurrency = f.Amount, f.Currency
		return fl
	}
	var items []core.Item
	if v.Err == "" {
		items, err = s.Store.Items(narrow(base))
		fail(err)
	}
	// The stored views may hold years of items: the store counts them.
	stored := func(show, kind string) (store.ItemFilter, bool) {
		fl, ok := rStored(show)
		fl = narrow(fl)
		fl.RatedDrops, fl.Kind = true, kind
		return fl, ok
	}
	count := func(fl store.ItemFilter) int {
		n, err := s.Store.Count(fl)
		fail(err)
		return n
	}
	typeOK := func(it core.Item) bool { return v.Type == "" || it.Kind == v.Type }
	for _, sh := range s.rShows() {
		p := rPill{ID: "show-" + sh.value, Name: "show", Value: sh.value, Text: sh.text, On: sh.value == v.Show}
		if fl, ok := stored(sh.value, v.Type); ok {
			p.N = count(fl)
			v.Shows = append(v.Shows, p)
			continue
		}
		for _, it := range items {
			if typeOK(it) && rShowTest(sh.value, it, now) {
				p.N++
			}
		}
		v.Shows = append(v.Shows, p)
	}
	if len(f.Kinds) >= 2 {
		for _, k := range f.Kinds {
			p := rPill{ID: "type-" + k.Value, Name: "type", Value: k.Value, Text: cmp.Or(k.Plural, k.Name), On: k.Value == v.Type}
			if p.On {
				p.Value = ""
			}
			if fl, ok := stored(v.Show, k.Value); ok {
				p.N = count(fl)
				v.Types = append(v.Types, p)
				continue
			}
			for _, it := range items {
				if it.Kind == k.Value && rShowTest(v.Show, it, now) {
					p.N++
				}
			}
			v.Types = append(v.Types, p)
		}
	}
	var list []core.Item
	if fl, ok := stored(v.Show, v.Type); ok {
		fl.Limit = rLimit + 1
		list, err = s.Store.Items(fl)
		fail(err)
	} else {
		for _, it := range items {
			if typeOK(it) && rShowTest(v.Show, it, now) {
				list = append(list, it)
			}
		}
	}
	if len(list) > rLimit {
		list, v.More = list[:rLimit], true
	}
	v.Table.Rows, err = s.rRows(list, false, "rf", v.back(param), v.Open, v.Search, rFocus(r, v.Open))
	fail(err)
	if len(list) == 0 {
		switch {
		case !hasSearch && all == 0:
			v.Nothing = true
		case v.Show == "judge" && len(items) > 0:
			v.Empty = "You have judged everything here."
		case v.Show == "fav" && v.Q == "":
			v.Empty = "No favourites here yet. Press the star next to an item to keep it."
		default:
			v.Empty = "Nothing fits. Change the filters above."
		}
	}
	s.Render(w, r, http.StatusOK, v)
}

// back is the address of the results page as it is shown now; param names the
// subject in it.
func (v *rView) back(param string) string {
	q := url.Values{}
	set := func(k, val string) {
		if val != "" {
			q.Set(k, val)
		}
	}
	set("q", v.Q)
	if v.Search > 0 {
		set("search", strconv.FormatInt(v.Search, 10))
	}
	set("order", v.Order)
	if v.Show != "all" {
		set("show", v.Show)
	}
	set("type", v.Type)
	set(param, v.Subject)
	if v.Open > 0 {
		set("open", strconv.FormatInt(v.Open, 10))
	}
	if len(q) == 0 {
		return "/results"
	}
	return "/results?" + q.Encode()
}

// favourites renders GET /favourites: the open favourites, next deadline
// first, and those closed in the last 30 days.
func (s *Server) favourites(w http.ResponseWriter, r *http.Request) {
	f := s.Flavour
	now := s.now()
	v := &rView{View: View{Page: "favourites", Title: "Favourites"}}
	v.Table.Fav, v.Table.TitleHead = true, f.TitleHeadWord()
	v.Table.Heads, v.Table.TitleWidth = s.rHeads(true)
	fail := func(err error) {
		if err != nil && v.Err == "" {
			v.Err = err.Error()
		}
	}
	v.Open = rID(Last(r, "open"))
	back := "/favourites"
	if v.Open > 0 {
		back += "?open=" + strconv.FormatInt(v.Open, 10)
	}
	open := store.ItemFilter{MinLevel: core.LevelDrop, Favourite: true}
	if f.Deadline != "" {
		open.DeadlineKey, open.Open, open.Now, open.Today, open.Order = f.Deadline, true, now, engine.Today(now, f.Loc()), "closing"
	}
	items, err := s.Store.Items(open)
	fail(err)
	v.Table.Rows, err = s.rRows(items, true, "ff", back, v.Open, 0, rFocus(r, v.Open))
	fail(err)
	closedN := 0
	if f.Deadline != "" {
		closed := open
		closed.Open, closed.Closed, closed.Order = false, true, "latest"
		closed.ClosedFrom = open.Today.AddDate(0, 0, -30)
		items, err := s.Store.Items(closed)
		fail(err)
		if closedN = len(items); closedN > 0 {
			t := v.Table
			t.Rows, err = s.rRows(items, true, "ff", back, v.Open, 0, rFocus(r, v.Open))
			fail(err)
			v.Closed = &t
		}
	}
	if len(v.Table.Rows) == 0 && closedN == 0 {
		v.Empty = `No favourites yet. Press the star next to an item in <a href="/results">` + template.HTML(esc(f.ResultsWord())) + `</a> to keep it here.`
	}
	if id := rID(Last(r, "undo")); id > 0 {
		if it, err := s.Store.Item(id); err == nil && !it.Favourite {
			v.Undo = &Undo{Text: "Removed from favourites.", Action: "/favourite", Fields: []Field{
				{"id", strconv.FormatInt(id, 10)}, {"on", "1"}, {"back", "/favourites?focus=star-" + strconv.FormatInt(id, 10)}}}
		}
	}
	s.Render(w, r, http.StatusOK, v)
}

// rItem reads the posted item id and checks that the item exists.
func (s *Server) rItem(r *http.Request) (int64, error) {
	id := rID(r.PostFormValue("id"))
	if id == 0 {
		return 0, errors.New("missing or invalid item id")
	}
	if _, err := s.Store.Item(id); errors.Is(err, store.ErrNotFound) {
		return 0, fmt.Errorf("item %d does not exist", id)
	} else if err != nil {
		return 0, err
	}
	return id, nil
}

// verdict handles POST /verdict: id, verdict (relevant, irrelevant, or ""
// to clear) and back.
func (s *Server) verdict(w http.ResponseWriter, r *http.Request) {
	s.Post(func(r *http.Request) (string, string, error) {
		back := r.PostFormValue("back")
		id, err := s.rItem(r)
		if err != nil {
			return "", back, err
		}
		v := r.PostFormValue("verdict")
		if v != "" && v != core.VerdictRelevant && v != core.VerdictIrrelevant {
			return "", back, fmt.Errorf("unknown verdict %q", v)
		}
		it, err := s.Store.Item(id)
		if err != nil {
			return "", back, err
		}
		if err := s.Store.SetVerdictAt(id, v, s.now()); err != nil {
			return "", back, err
		}
		button := "rel-"
		if v == core.VerdictIrrelevant || v == "" && it.Verdict == core.VerdictIrrelevant {
			button = "irr-"
		}
		return "", focusBack(r, back, button+strconv.FormatInt(id, 10)), nil
	}).ServeHTTP(w, r)
}

// favourite handles POST /favourite: id, on (1 or 0) and back. Removing a
// favourite on the Favourites page offers Undo.
func (s *Server) favourite(w http.ResponseWriter, r *http.Request) {
	s.Post(func(r *http.Request) (string, string, error) {
		back := r.PostFormValue("back")
		id, err := s.rItem(r)
		if err != nil {
			return "", back, err
		}
		on := r.PostFormValue("on") == "1"
		if err := s.Store.SetFavourite(id, on, s.now()); err != nil {
			return "", back, err
		}
		if u, err := url.Parse(back); err == nil && u.Path == "/favourites" && !on {
			return "", "/favourites?undo=" + strconv.FormatInt(id, 10), nil
		}
		return "", focusBack(r, back, "star-"+strconv.FormatInt(id, 10)), nil
	}).ServeHTTP(w, r)
}

// split handles POST /split: id and back. It separates the item by source
// and returns to back with the first resulting item open.
func (s *Server) split(w http.ResponseWriter, r *http.Request) {
	s.Post(func(r *http.Request) (string, string, error) {
		back := r.PostFormValue("back")
		id, err := s.rItem(r)
		if err != nil {
			return "", back, err
		}
		ids, err := engine.Split(s.Store, s.Flavour, id, s.now())
		if err != nil {
			return "", back, err
		}
		return "", rOpen(back, ids[0]), nil
	}).ServeHTTP(w, r)
}

// merge handles POST /merge: id and back. It merges a separated item again
// and returns to back with the merged item open.
func (s *Server) merge(w http.ResponseWriter, r *http.Request) {
	s.Post(func(r *http.Request) (string, string, error) {
		back := r.PostFormValue("back")
		id, err := s.rItem(r)
		if err != nil {
			return "", back, err
		}
		merged, err := engine.Unsplit(s.Store, s.Flavour, id, s.now())
		if err != nil {
			return "", back, err
		}
		return "", rOpen(back, merged), nil
	}).ServeHTTP(w, r)
}

// rFocus is the id of the button that gets the focus: the one the parameter
// focus names (focusBack, rOpen, Undo on Favourites). Else, on a whole page
// load (a link or a plain form), the title of the opened item, or of the one
// just closed: the form then sends open twice, what was open and "". When a
// filter changes in place it is none, so typing in the search box keeps the
// focus there.
func rFocus(r *http.Request, open int64) string {
	if focus := Last(r, "focus"); focus != "" || r.Header.Get("HX-Request") != "" {
		return focus
	}
	if open == 0 {
		open = rID(r.URL.Query().Get("open"))
	}
	if open == 0 {
		return ""
	}
	return "ttl-" + strconv.FormatInt(open, 10)
}

// focusBack is the page back with the focus on the pressed button, named by
// its id. With JavaScript the page is swapped in place and keeps the focus.
func focusBack(r *http.Request, back, id string) string {
	u, err := url.Parse(back)
	if err != nil || strings.Contains(back, `\`) || r.Header.Get("HX-Request") != "" {
		return back // Redirect judges it
	}
	q := u.Query()
	q.Set("focus", id)
	u.RawQuery = q.Encode()
	return u.String()
}

// rOpen is the page back with item id open and its title focused.
func rOpen(back string, id int64) string {
	u, err := url.Parse(back)
	if err != nil {
		return back
	}
	q := u.Query()
	q.Set("open", strconv.FormatInt(id, 10))
	q.Set("focus", "ttl-"+strconv.FormatInt(id, 10))
	u.RawQuery = q.Encode()
	return u.String()
}

// rFuncs are the template funcs of Results and Favourites; keys start with
// "r" and a capital.
func (s *Server) rFuncs() template.FuncMap { return nil }
