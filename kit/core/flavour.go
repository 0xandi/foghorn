package core

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// FactType says what a fact holds and so how it is stored, compared and shown.
type FactType string

const (
	FactDate     FactType = "date"
	FactMoney    FactType = "money"
	FactMonth    FactType = "month"
	FactMonths   FactType = "months"
	FactPlace    FactType = "place"
	FactOrg      FactType = "organisation"
	FactCode     FactType = "code"
	FactSeverity FactType = "severity"
	FactVersion  FactType = "version"
	FactBool     FactType = "bool"
	FactTag      FactType = "tag"
	FactText     FactType = "text"
	FactLink     FactType = "link"
)

// Policy is the rule for a fact when the records of an item disagree.
type Policy string

const (
	PolicyKeep     Policy = ""         // kit leaves the value as Engine.Merge set it
	PolicyEarliest Policy = "earliest" // dates: the earliest; note "Showing the earlier date."
	PolicyOwn      Policy = "own"      // organisation-scope record first, then the most recently updated
	PolicyNewest   Policy = "newest"   // the most recently updated record
	PolicyAny      Policy = "any"      // bools: true if any record says so
	PolicyUnion    Policy = "union"    // lists: union in record order; never reported as a disagreement
)

// Notes of Resolve's disagreements.
const (
	NoteEarlier = "Showing the earlier date."
	NoteOwn     = "Showing the organisation's own page."
	NoteRecent  = "Showing the most recent record."
	NoteAny     = "Showing yes because one source says so."
)

// Fact is one typed value of an item's Extra that a flavour declares.
type Fact struct {
	Key    string
	Type   FactType
	Label  string // column head and short label, e.g. "Closes"
	Full   string // label in the opened item when different, e.g. "Value"; "" = Label
	Phrase string // for Flavour.LineText, e.g. "Starts %s"; "" = "%s"
	Policy Policy
	Width  string // list column width, e.g. "11%"
}

// FullLabel is Full, or Label when Full is empty.
func (f Fact) FullLabel() string {
	if f.Full != "" {
		return f.Full
	}
	return f.Label
}

// Choice is a value a flavour offers, such as a kind of item.
type Choice struct {
	Value  string // stored
	Name   string // singular, e.g. "Residency"
	Plural string // pill label, e.g. "Residencies"
	Tag    string // shown as .tag before the subline; "" = no tag
}

// Role is a role an organisation can have in an item.
type Role struct {
	Value, Name string
	Filter      bool // matched by Search.Orgs and shown in the subline
}

// Flavour is what an app that works with searches and records declares
// about its items: their words, facts, columns and organisation roles. Kit
// never hard-codes any of these.
type Flavour struct {
	Item, Items          string // a result, e.g. "gig", "gigs"; default "item", "items"
	Kinds, Forms, Stages []Choice
	Facts                []Fact
	Columns              []string // list columns between title and verdict (fact keys)
	Line                 []string // dashboard sub-line (fact keys)
	Deadline             string   // date fact: Closes column, calendar, expiry, MinDays, "Closing first"
	Closes, Closing      string   // verb forms: "closes", "closing" (headline, calendar labels)
	Amount               string   // money fact: "Highest amount", "Amount at least", with its Label for "amount"
	Currency             string   // amounts in other currencies count as not stated for filters and order
	Subline              []string // roles shown under the title, first present wins
	Place                string   // place fact shown after the subline
	Roles                []Role
	OwnRole              string // role given to a scope=organisation source's Org
	TitleHead            string // list head over the title, default "Title"
	OrgLabel, OrgNoun    string // e.g. "Venue or promoter", "venue"; defaults "Organisation", "organisation"
	OrgWords             string // lower-case phrase for help texts, e.g. "venue or promoter"; default "organisation"
	OrgNouns             string // plural for headings, e.g. "venues and promoters"; default OrgNoun + "s"
	// Derived wording (kit never hard-codes an organisation word):
	//   Results placeholder  "Find a title or " + OrgNoun, or "Find a title" (HasOrgs)
	//   Sources headings     "Individual " + OrgNouns, "Name of the " + OrgWords
	//   Editor field label   OrgLabel
	//   Preview reason       Title(OrgNoun) + " matches"
	//   Results phrase       OrgNoun + " is " + matched org name
	//   Sources help         "The " + OrgWords + " is read from each item." /
	//                        "Everything found here gets this name as its " + OrgWords + "."
	//   Results phrase for a code hit: CodeReason with its first letter lower-cased.
	CodesLabel, CodeReason string   // e.g. "Or a genre", "Genre matches"; defaults "Or a code", "Code matches"
	Codes                  []Choice // code pills offered in the editor
	DaysLabel              string   // default "Time left"
	Amounts                []float64
	Days                   []int
	PlatformNote, OrgNote  string                         // Sources group notes
	CodeMatch              func(search, item string) bool // nil = case-insensitive equal
	Location               *time.Location                 // nil = time.Local

	Results                          string // name of the results page; default "Results"
	KindLabel, FormLabel, StageLabel string // defaults "Kind", "Form", "Stage"
	NowNote                          string // note under "At once" in the search editor; "" = none

	// Keyed says that keys are the identity of a matter: an entry with keys
	// always goes to the oldest item of its subject that shares one, also
	// when its record sits in another item, and a feed that edits a post
	// changes neither keys nor merged fields.
	Keyed bool
	// SourceOf names the polled source a record's key belongs to, for a
	// poller that stores under other keys than it polls. Nil = the key itself.
	SourceOf func(recordKey string) string
	// Upgrade, if set, brings an item and its records, stored by an older
	// version of the app, up to date (facts, titles, organisations), and
	// reports whether it changed them. It runs over a database once per
	// UpgradeVersion (0 counts as 1), whatever version stored the data, so it
	// must leave what is up to date alone (engine.Upgrade).
	Upgrade        func(it *Item, recs []Record) bool
	UpgradeVersion int
}

// Defaults of the flavour words.
func (f *Flavour) ItemWord() string      { return or(f.Item, "item") }
func (f *Flavour) ItemsWord() string     { return or(f.Items, "items") }
func (f *Flavour) TitleHeadWord() string { return or(f.TitleHead, "Title") }
func (f *Flavour) OrgLabelWord() string  { return or(f.OrgLabel, "Organisation") }
func (f *Flavour) OrgNounWord() string   { return or(f.OrgNoun, "organisation") }
func (f *Flavour) OrgWordsWord() string  { return or(f.OrgWords, "organisation") }
func (f *Flavour) OrgNounsWord() string  { return or(f.OrgNouns, f.OrgNounWord()+"s") }

// AmountWord is the label of the Amount fact in lower case, e.g. "salary".
func (f *Flavour) AmountWord() string {
	fa, _ := f.Fact(f.Amount)
	return or(strings.ToLower(fa.Label), "amount")
}

// HasOrgs reports whether items name organisations a search can look for.
func (f *Flavour) HasOrgs() bool {
	return slices.ContainsFunc(f.Roles, func(r Role) bool { return r.Filter }) ||
		slices.ContainsFunc(f.Facts, func(fa Fact) bool { return fa.Type == FactOrg })
}

func (f *Flavour) CodesLabelWord() string {
	return or(f.CodesLabel, "Or a code")
}
func (f *Flavour) CodeReasonWord() string { return or(f.CodeReason, "Code matches") }
func (f *Flavour) DaysLabelWord() string  { return or(f.DaysLabel, "Time left") }
func (f *Flavour) PlatformNoteWord() string {
	return or(f.PlatformNote, "They collect items from many organisations.")
}
func (f *Flavour) OrgNoteWord() string    { return or(f.OrgNote, "They publish only their own items.") }
func (f *Flavour) ResultsWord() string    { return or(f.Results, "Results") }
func (f *Flavour) KindLabelWord() string  { return or(f.KindLabel, "Kind") }
func (f *Flavour) FormLabelWord() string  { return or(f.FormLabel, "Form") }
func (f *Flavour) StageLabelWord() string { return or(f.StageLabel, "Stage") }

// SourceKey is the polled source that a record's key belongs to (SourceOf).
func (f *Flavour) SourceKey(recordKey string) string {
	if f.SourceOf == nil {
		return recordKey
	}
	return or(f.SourceOf(recordKey), recordKey)
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// Fact returns the declared fact key.
func (f *Flavour) Fact(key string) (Fact, bool) {
	for _, fa := range f.Facts {
		if fa.Key == key {
			return fa, true
		}
	}
	return Fact{}, false
}

// Role returns the declared role value.
func (f *Flavour) Role(value string) (Role, bool) {
	for _, r := range f.Roles {
		if r.Value == value {
			return r, true
		}
	}
	return Role{}, false
}

// Kind returns the declared kind value.
func (f *Flavour) Kind(value string) (Choice, bool) {
	for _, c := range f.Kinds {
		if c.Value == value {
			return c, true
		}
	}
	return Choice{}, false
}

// Loc is the flavour's location, time.Local when unset.
func (f *Flavour) Loc() *time.Location {
	if f.Location != nil {
		return f.Location
	}
	return time.Local
}

// DeadlineOf returns the item's deadline fact.
func (f *Flavour) DeadlineOf(it Item) (Date, bool) {
	if f.Deadline == "" {
		return Date{}, false
	}
	return FactOf[Date](it, f.Deadline)
}

// AmountOf returns the item's amount fact; false also for another currency
// than Currency.
func (f *Flavour) AmountOf(it Item) (Money, bool) {
	if f.Amount == "" {
		return Money{}, false
	}
	m, ok := FactOf[Money](it, f.Amount)
	if !ok || f.Currency != "" && !strings.EqualFold(m.Currency, f.Currency) {
		return Money{}, false
	}
	return m, true
}

// Expired reports whether the item's deadline is past at now. A date-only
// deadline expires at the end of its day in Loc; items without a deadline
// and open ones never expire.
func (f *Flavour) Expired(it Item, now time.Time) bool {
	d, ok := f.DeadlineOf(it)
	if !ok || d.Open || d.At.IsZero() {
		return false
	}
	if d.Time {
		return d.At.Before(now)
	}
	return DaysLeft(d, now, f.Loc()) < 0
}

// FactText formats the fact key of it as text for people: date DateDay,
// money MoneyFull, month MonthText, months MonthsText, place the names,
// code the codes, bool yes or no, the others as they are. ok is false when
// the item lacks it or the flavour does not declare it.
func (f *Flavour) FactText(key string, it Item) (string, bool) {
	fa, ok := f.Fact(key)
	if !ok {
		return "", false
	}
	raw, ok := factRaw(it.Extra, key)
	if !ok {
		return "", false
	}
	return formatRaw(fa.Type, raw, f.Loc())
}

// formatRaw formats one stored fact value of type t.
func formatRaw(t FactType, raw json.RawMessage, loc *time.Location) (string, bool) {
	switch t {
	case FactDate:
		var d Date
		if json.Unmarshal(raw, &d) != nil || d.At.IsZero() && !d.Open {
			return "", false
		}
		return DateDay(d, loc), true
	case FactMoney:
		var m Money
		if json.Unmarshal(raw, &m) != nil {
			return "", false
		}
		return MoneyFull(m), true
	case FactMonth:
		var s string
		if json.Unmarshal(raw, &s) != nil || s == "" {
			return "", false
		}
		return MonthText(s), true
	case FactMonths:
		var m Months
		if json.Unmarshal(raw, &m) != nil {
			return "", false
		}
		return MonthsText(m), true
	case FactPlace, FactCode:
		var list []string
		if json.Unmarshal(raw, &list) != nil || len(list) == 0 {
			return "", false
		}
		if t == FactPlace {
			names := make([]string, len(list))
			for i, c := range list {
				names[i] = PlaceName(c)
			}
			list = names
		}
		return strings.Join(list, ", "), true
	case FactBool:
		var b bool
		if json.Unmarshal(raw, &b) != nil {
			return "", false
		}
		if b {
			return "yes", true
		}
		return "no", true
	}
	var s string
	if json.Unmarshal(raw, &s) != nil || s == "" {
		return "", false
	}
	return s, true
}

// LineText renders the Line facts joined with ", ". phrases true applies
// Fact.Phrase ("Starts Mar 2027, 24 months"); false does not ("Mar 2027, 30
// months"). Missing facts are left out; when all are missing: the Labels
// joined with " and ", only the first capitalised, plus " not stated"
// ("Start and duration not stated").
func (f *Flavour) LineText(it Item, phrases bool) string {
	var parts, labels []string
	for _, key := range f.Line {
		fa, ok := f.Fact(key)
		if !ok {
			continue
		}
		labels = append(labels, strings.ToLower(fa.Label))
		s, ok := f.FactText(key, it)
		if !ok {
			continue
		}
		if phrases && fa.Phrase != "" {
			s = strings.Replace(fa.Phrase, "%s", s, 1)
		}
		parts = append(parts, s)
	}
	if len(parts) > 0 {
		return strings.Join(parts, ", ")
	}
	if len(labels) == 0 {
		return ""
	}
	s := strings.Join(labels, " and ") + " not stated"
	return strings.ToUpper(s[:1]) + s[1:]
}

// SublineOf returns the organisations shown under a title: the names of the
// first role of f.Subline present among ents (or, when ents is empty, among
// the item's own Orgs), joined with ", ". Only roles with Filter true count:
// a role such as a winner never appears there.
func (f *Flavour) SublineOf(ents []ItemEntity, it Item) string {
	if len(ents) == 0 {
		for _, o := range it.Orgs {
			ents = append(ents, ItemEntity{ItemID: it.ID, Role: o.Role, Name: o.Name, Country: o.Country})
		}
	}
	for _, role := range f.Subline {
		if r, ok := f.Role(role); !ok || !r.Filter {
			continue
		}
		var names []string
		for _, e := range ents {
			if e.Role == role && !slices.Contains(names, e.Name) {
				names = append(names, e.Name)
			}
		}
		if len(names) > 0 {
			return strings.Join(names, ", ")
		}
	}
	return ""
}

// Resolve sets every fact with a Policy other than PolicyKeep in it.Extra
// from recs (records of the item, split records excluded by the caller),
// keeping all other keys of it.Extra, and sets Kind, Form (first non-empty,
// organisation scope first) and Stage (the latest in f.Stages order). It
// returns the disagreements in f.Facts order; name names a source key for
// Said.Source (nil: the key). Values equal after formatting are not a
// disagreement, and a record that lacks a fact does not disagree.
func (f *Flavour) Resolve(it *Item, recs []Record, name func(key string) string) []Diff {
	if len(recs) == 0 {
		return nil
	}
	loc := f.Loc()
	m := map[string]json.RawMessage{}
	if len(it.Extra) > 0 && json.Unmarshal(it.Extra, &m) != nil {
		m = map[string]json.RawMessage{}
	}
	var diffs []Diff
	resolved := false
	for _, fa := range f.Facts {
		if fa.Policy == PolicyKeep {
			continue
		}
		resolved = true
		type said struct {
			rec  Record
			raw  json.RawMessage
			text string
		}
		var all []said
		for _, r := range recs {
			raw, ok := factRaw(r.Extra, fa.Key)
			if !ok {
				continue
			}
			text, _ := formatRaw(fa.Type, raw, loc)
			all = append(all, said{r, raw, text})
		}
		if len(all) == 0 {
			delete(m, fa.Key)
			continue
		}
		pick, note := all[0], ""
		newest := func(list []said) said {
			best := list[0]
			for _, s := range list[1:] {
				if s.rec.UpdatedAt.After(best.rec.UpdatedAt) {
					best = s
				}
			}
			return best
		}
		switch fa.Policy {
		case PolicyEarliest:
			note = NoteEarlier
			if fa.Type == FactDate {
				var best time.Time
				for _, s := range all {
					var d Date
					if json.Unmarshal(s.raw, &d) != nil || d.Open || d.At.IsZero() {
						continue
					}
					if best.IsZero() || d.At.Before(best) {
						best, pick = d.At, s
					}
				}
			}
		case PolicyOwn:
			var own []said
			for _, s := range all {
				if s.rec.Scope == ScopeOrganisation {
					own = append(own, s)
				}
			}
			if len(own) > 0 {
				pick, note = newest(own), NoteOwn
			} else {
				pick, note = newest(all), NoteRecent
			}
		case PolicyNewest:
			pick, note = newest(all), NoteRecent
		case PolicyAny:
			note = NoteAny
			for _, s := range all {
				if string(s.raw) == "true" {
					pick = s
					break
				}
			}
		case PolicyUnion:
			var union []json.RawMessage
			for _, s := range all {
				var list []json.RawMessage
				if json.Unmarshal(s.raw, &list) != nil {
					continue
				}
				for _, v := range list {
					if !slices.ContainsFunc(union, func(have json.RawMessage) bool { return string(have) == string(v) }) {
						union = append(union, v)
					}
				}
			}
			data, _ := json.Marshal(union)
			m[fa.Key] = data
			continue
		}
		m[fa.Key] = pick.raw
		differ := false
		for _, s := range all[1:] {
			if s.text != all[0].text {
				differ = true
			}
		}
		if !differ {
			continue
		}
		d := Diff{Key: fa.Key, Label: fa.FullLabel(), Note: note}
		for _, s := range all {
			src := s.rec.SourceKey
			if name != nil {
				src = name(src)
			}
			d.Says = append(d.Says, Said{Source: src, Value: s.text})
		}
		diffs = append(diffs, d)
	}
	if resolved { // else Extra keeps its exact text
		setRaw(&it.Entry, m)
	}

	// Kind and Form: the first non-empty, organisation scope first.
	ordered := slices.Clone(recs)
	slices.SortStableFunc(ordered, func(a, b Record) int {
		return boolRank(b.Scope == ScopeOrganisation) - boolRank(a.Scope == ScopeOrganisation)
	})
	it.Kind, it.Form = "", ""
	for _, r := range ordered {
		if it.Kind == "" {
			it.Kind = r.Kind
		}
		if it.Form == "" {
			it.Form = r.Form
		}
	}
	// Stage: the latest in f.Stages order; unknown stages only when none is known.
	it.Stage = ""
	best := -2
	for _, r := range recs {
		if r.Stage == "" {
			continue
		}
		if i := slices.IndexFunc(f.Stages, func(c Choice) bool { return c.Value == r.Stage }); i > best {
			best, it.Stage = i, r.Stage
		}
	}
	return diffs
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}
