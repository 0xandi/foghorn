package web

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"html/template"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/match"
)

// The helpers here are shared by every page. Those that render markup
// return template.HTML built with html.EscapeString, so the pages render a
// fact the same way everywhere.

// now is Server.Now, or the current time.
func (s *Server) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// brand is the product name in the rail and <title>: Brand, or App.Name.
func (s *Server) brand() string {
	if s.Brand != "" {
		return s.Brand
	}
	return s.App.Name
}

// configFile is the name of the config file: the one that was loaded, or the
// app's default.
func (s *Server) configFile() string {
	if s.ConfigPath != "" {
		return filepath.Base(s.ConfigPath)
	}
	return s.App.ConfigFile()
}

// timeText is a time as people read it, "Today, 16:37".
func (s *Server) timeText(t time.Time) template.HTML {
	return template.HTML(`<time datetime="` + t.UTC().Format(time.RFC3339) + `">` + esc(core.Relative(t, s.now(), s.Flavour.Loc())) + `</time>`)
}

// SourceID is the id of a source state key in pages and forms: the first
// 12 hex characters of its SHA-256. It is stable across config edits and
// holds none of the tokens a key may have.
func SourceID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])[:12]
}

// Last returns the last value of the form or query field name ("" when
// there is none): a filter form may carry a name twice, the hidden current
// state first and the pressed button last.
func Last(r *http.Request, name string) string {
	vals := r.URL.Query()[name]
	if r.Form != nil {
		vals = r.Form[name]
	}
	if len(vals) == 0 {
		return ""
	}
	return vals[len(vals)-1]
}

// Undo is the data of the template "undo": a status line and a POST form
// with one Undo button.
type Undo struct {
	Text   string
	Action string
	Fields []Field
}

// Field is a hidden form field.
type Field struct{ Name, Value string }

// allFuncs returns every template func of kit: the shared ones and those of
// each page's file. It panics when two use the same name.
func (s *Server) allFuncs() template.FuncMap {
	all := template.FuncMap{}
	for _, m := range []template.FuncMap{s.baseFuncs(), s.rFuncs(), s.dashFuncs(), s.qFuncs(), s.sFuncs()} {
		for k, v := range m {
			if _, dup := all[k]; dup {
				panic("web: template func " + k + " defined twice")
			}
			all[k] = v
		}
	}
	return all
}

// baseFuncs are the shared template funcs; their names have no page prefix.
func (s *Server) baseFuncs() template.FuncMap {
	return template.FuncMap{
		"app":     func() core.App { return s.App },
		"nav":     func() []Link { return s.Nav },
		"title":   upperFirst,
		"current": func(pages []string, page string) bool { return slices.Contains(pages, page) },

		"hub":        func() Hub { return s.Hub },
		"hubURL":     func(path string) template.URL { return template.URL(hubHome + path) },
		"brand":      s.brand,
		"configFile": s.configFile,
		"mark":       func() string { return s.Mark },
		"flavour":    func() *core.Flavour { return s.Flavour },
		"sid":        SourceID,
		"bigAmount":  s.bigAmount,
		"bigDays":    s.bigDays,
		"titleMark":  titleMark,
		"lineText":   s.lineText,
		"subline":    s.subline,
		"placeText":  s.placeText,
		"phrase":     s.phrase,
		"sentence":   s.sentence,
		"diffText":   diffText,
	}
}

func esc(s string) string { return html.EscapeString(s) }

// days says how many days are left: "Today", "1" with " day", or n with
// " days".
func days(n int) (num, unit string) {
	switch n {
	case 0:
		return "Today", ""
	case 1:
		return "1", " day"
	}
	return fmt.Sprint(n), " days"
}

// factCell is the content of a list cell of the fact key (td data-l): a
// money amount or a deadline as a big number over a muted line, a month or
// a length in fog, other facts as text. A missing fact reads "not stated".
func (s *Server) factCell(key string, it core.Item) template.HTML {
	f := s.Flavour
	fa, ok := f.Fact(key)
	if !ok {
		return ""
	}
	loc := f.Loc()
	switch fa.Type {
	case core.FactMoney:
		m, ok := core.FactOf[core.Money](it, key)
		if !ok {
			return `<span class="big" style="color: var(--mist)">– <small></small></span><span class="muted">not stated</span>`
		}
		num, cur := core.MoneyShort(m)
		upTo := ""
		if m.Max {
			upTo = "up to"
		}
		return template.HTML(`<span class="big" style="color: var(--fog)">` + esc(num) + ` <small>` + esc(cur) + `</small></span><span class="muted">` + upTo + `</span>`)
	case core.FactDate:
		d, ok := core.FactOf[core.Date](it, key)
		if !ok || !d.Open && d.At.IsZero() {
			return `<span class="big" style="color: var(--mist)">–<small></small></span><span class="muted">not stated</span>`
		}
		if d.Open {
			return `<span class="big" style="color: var(--fog)">Open<small></small></span><span class="muted">no deadline</span>`
		}
		short := esc(core.DateShort(d, loc))
		n := core.DaysLeft(d, s.now(), loc)
		if n < 0 {
			return template.HTML(`<span class="big" style="color: var(--mist)">Closed<small></small></span><span class="muted">` + short + `</span>`)
		}
		num, unit := days(n)
		if n <= 7 {
			return template.HTML(`<span class="big" style="color: var(--alarm)">` + num + `<small>` + unit + `</small></span><span class="muted" style="color: var(--alarm)">` + short + `</span>`)
		}
		return template.HTML(`<span class="big" style="color: var(--fog)">` + num + `<small>` + unit + `</small></span><span class="muted">` + short + `</span>`)
	case core.FactMonth, core.FactMonths:
		text, ok := f.FactText(key, it)
		if !ok {
			return `<span style="color: var(--mist)">Not stated</span>`
		}
		return template.HTML(`<span style="color: var(--fog)">` + esc(text) + `</span>`)
	case core.FactLink:
		u, ok := core.FactOf[string](it, key)
		if !ok || !webURL(u) {
			return ""
		}
		return template.HTML(`<a href="` + esc(u) + `" rel="noreferrer">` + esc(fa.Label) + `</a>`)
	case core.FactPlace, core.FactOrg, core.FactCode:
		text, _ := f.FactText(key, it)
		return template.HTML(esc(text))
	case core.FactBool:
		text, ok := f.FactText(key, it)
		if !ok {
			return "Not stated"
		}
		return template.HTML(text)
	}
	text, ok := f.FactText(key, it)
	if !ok {
		return `<span style="color: var(--mist)">Not stated</span>`
	}
	return template.HTML(esc(text))
}

// upperFirst starts s with a capital.
func upperFirst(s string) string {
	r := []rune(s)
	if len(r) > 0 {
		r[0] = unicode.ToUpper(r[0])
	}
	return string(r)
}

// webURL reports whether u is an http(s) URL, the only links pages make.
func webURL(u string) bool {
	p, err := url.Parse(u)
	return err == nil && (p.Scheme == "http" || p.Scheme == "https") && p.Host != ""
}

// factFull is the fact key as the opened item says it: "2,421,189 EUR",
// "Apply by: Mon 18 January, 12:00", "Mar 2027", "24 months", place names,
// "Genre: jazz, folk", "Label: yes", a link, or text. A missing fact reads
// "<Full> not stated" (a link or an organisation is left out).
func (s *Server) factFull(key string, it core.Item) template.HTML {
	f := s.Flavour
	fa, ok := f.Fact(key)
	if !ok {
		return ""
	}
	missing := template.HTML(esc(fa.FullLabel() + " not stated"))
	switch fa.Type {
	case core.FactDate:
		d, ok := core.FactOf[core.Date](it, key)
		if !ok || !d.Open && d.At.IsZero() {
			return missing
		}
		return template.HTML(esc(fa.Label + ": " + core.DateFull(d, f.Loc())))
	case core.FactLink, core.FactOrg:
		if fa.Type == core.FactLink {
			return s.factCell(key, it)
		}
		text, _ := f.FactText(key, it)
		return template.HTML(esc(text))
	case core.FactCode, core.FactBool:
		// OPEN: the contract writes the code line as "Codes: a, b"; kit
		// uses the fact's label, so each flavour names its codes.
		text, ok := f.FactText(key, it)
		if !ok {
			return missing
		}
		return template.HTML(esc(fa.FullLabel() + ": " + text))
	}
	text, ok := f.FactText(key, it)
	if !ok {
		return missing
	}
	return template.HTML(esc(text))
}

// bigAmount is the dashboard's amount: "2.4M <small>EUR</small>" in fog
// (colour) or without a colour; a missing amount reads "No amount stated",
// with the flavour's word for it,
// in mist.
func (s *Server) bigAmount(it core.Item, colour bool) template.HTML {
	f := s.Flavour
	if f.Amount == "" {
		return ""
	}
	m, ok := core.FactOf[core.Money](it, f.Amount)
	if !ok {
		return template.HTML(`<span class="big" style="color: var(--mist)"> <small>No ` + esc(f.AmountWord()) + ` stated</small></span>`)
	}
	num, cur := core.MoneyShort(m)
	return template.HTML(`<span class="big"` + style(colour, "fog") + `>` + esc(num) + ` <small>` + esc(cur) + `</small></span>`)
}

// style is the colour style attribute, or nothing when colour is false.
func style(colour bool, token string) string {
	if !colour {
		return ""
	}
	return ` style="color: var(--` + token + `)"`
}

// bigDays is the dashboard's time left: "2<small> days</small>", in alarm
// colour at 7 days or fewer and fog otherwise (colour), or without a
// colour. Open reads "Open", a past deadline "Closed", none "–".
func (s *Server) bigDays(it core.Item, colour bool) template.HTML {
	f := s.Flavour
	if f.Deadline == "" {
		return ""
	}
	d, ok := f.DeadlineOf(it)
	switch {
	case !ok || !d.Open && d.At.IsZero():
		return `<span class="big" style="color: var(--mist)">–<small></small></span>`
	case d.Open:
		return template.HTML(`<span class="big"` + style(colour, "fog") + `>Open<small></small></span>`)
	}
	n := core.DaysLeft(d, s.now(), f.Loc())
	if n < 0 {
		return `<span class="big" style="color: var(--mist)">Closed<small></small></span>`
	}
	num, unit := days(n)
	token := "fog"
	if n <= 7 {
		token = "alarm"
	}
	return template.HTML(`<span class="big"` + style(colour, token) + `>` + num + `<small>` + unit + `</small></span>`)
}

// titleMark is the title with the matched word in <mark>, for title hits
// only. With a * only the matched letters are marked.
func titleMark(title string, h core.Hit) template.HTML {
	if h.Where == core.HitTitle {
		if start, end, ok := match.Find(h.Word, title); ok {
			return template.HTML(esc(title[:start]) + "<mark>" + esc(title[start:end]) + "</mark>" + esc(title[end:]))
		}
	}
	return template.HTML(esc(title))
}

// lineText is Flavour.LineText.
func (s *Server) lineText(it core.Item, phrases bool) string {
	return s.Flavour.LineText(it, phrases)
}

// sublineOf is the line under a title: the item's organisations
// (Flavour.SublineOf), or its subject when the app's items have none.
func (s *Server) sublineOf(ents []core.ItemEntity, it core.Item) string {
	if len(s.Flavour.Roles) == 0 {
		return it.SubjectName
	}
	return s.Flavour.SublineOf(ents, it)
}

// subline is sublineOf with the item's stored organisation links.
func (s *Server) subline(it core.Item) string {
	var ents []core.ItemEntity
	if it.ID != 0 {
		ents, _ = s.Store.ItemEntities(it.ID)
	}
	return s.sublineOf(ents, it)
}

// placeText is ", <span class="muted">Germany</span>" after the subline: the
// names of the flavour's place fact, or nothing.
func (s *Server) placeText(it core.Item) template.HTML {
	if s.Flavour.Place == "" {
		return ""
	}
	text, ok := s.Flavour.FactText(s.Flavour.Place, it)
	if !ok {
		return ""
	}
	return template.HTML(`, <span class="muted">` + esc(text) + `</span>`)
}

// phrase says why the search searchID found it ("title says “W”"), from
// it.Matches or the store; "" when it did not.
func (s *Server) phrase(searchID int64, it core.Item) string {
	matches := it.Matches
	if matches == nil && it.ID != 0 {
		matches, _ = s.Store.Matches(it.ID)
	}
	i := slices.IndexFunc(matches, func(m core.Match) bool { return m.SearchID == searchID })
	if i < 0 {
		return ""
	}
	sr, err := s.Store.Search(searchID)
	if err != nil {
		return ""
	}
	return match.Phrase(s.Flavour, *sr, it, matches[i].Hit)
}

// sentence says why a draft search finds an item, for the preview.
func (s *Server) sentence(h core.Hit) string {
	return match.Sentence(s.Flavour, h)
}

// diffText is the text of a disagreement: "A says 18 January, B says 20
// January. <span class="muted">Showing the earlier date.</span>".
func diffText(d core.Diff) template.HTML {
	says := make([]string, len(d.Says))
	for i, sd := range d.Says {
		says[i] = esc(sd.Source + " says " + sd.Value)
	}
	out := strings.Join(says, ", ") + "."
	if d.Note != "" {
		out += ` <span class="muted">` + esc(d.Note) + `</span>`
	}
	return template.HTML(out)
}
