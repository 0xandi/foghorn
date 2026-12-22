// Package kittest is the neutral test flavour of kit: gigs for musicians,
// with venues and promoters. Every kit test that needs a flavour, records or
// searches uses it. Tests that import it live in external test packages
// (package store_test, web_test, engine_test, ...), since the internal
// tests of store and engine would be an import cycle.
package kittest

import (
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
	"github.com/0xandi/foghorn/kit/store"
)

// The two sources of the fixture: a board that collects gigs of many venues,
// and a hall that publishes only its own.
const (
	Board = "rss:gigs:https://board.example/feed"
	Hall  = "rss:gigs:https://hall.example/feed"
)

// Flavour returns the gigs flavour.
func Flavour() *core.Flavour {
	return &core.Flavour{
		Item: "gig", Items: "gigs",
		Kinds: []core.Choice{
			{Value: "gig", Name: "Gig", Plural: "Gigs"},
			{Value: "residency", Name: "Residency", Plural: "Residencies", Tag: "Residency"},
		},
		KindLabel: "Look for", NowNote: "Good matches at once, the rest in the daily summary.",
		Stages: []core.Choice{
			{Value: "announced", Name: "Announced", Plural: "Announced"},
			{Value: "open", Name: "Open", Plural: "Open"},
			{Value: "booked", Name: "Booked", Plural: "Booked"},
		},
		Facts: []core.Fact{
			{Key: "deadline", Type: core.FactDate, Label: "Apply by", Policy: core.PolicyEarliest, Width: "11%"},
			{Key: "fee", Type: core.FactMoney, Label: "Fee", Full: "Fee", Policy: core.PolicyOwn, Width: "14%"},
			{Key: "start", Type: core.FactMonth, Label: "Start", Phrase: "Starts %s", Policy: core.PolicyOwn, Width: "10%"},
			{Key: "length", Type: core.FactMonths, Label: "Length", Policy: core.PolicyOwn, Width: "12%"},
			{Key: "city", Type: core.FactPlace, Label: "Place", Policy: core.PolicyUnion},
			{Key: "genres", Type: core.FactCode, Label: "Genre", Policy: core.PolicyUnion},
			{Key: "venue", Type: core.FactOrg, Label: "Venue", Policy: core.PolicyOwn},
		},
		Columns:  []string{"start", "length", "fee", "deadline"},
		Line:     []string{"start", "length"},
		Deadline: "deadline", Closes: "closes", Closing: "closing",
		Amount: "fee", Currency: "EUR",
		Roles: []core.Role{
			{Value: "venue", Name: "Venue", Filter: true},
			{Value: "promoter", Name: "Promoter", Filter: true},
			{Value: "act", Name: "Act"},
		},
		Subline:    []string{"venue", "promoter"},
		Place:      "city",
		OwnRole:    "venue",
		TitleHead:  "Title and venue",
		OrgLabel:   "Venue or promoter",
		OrgNoun:    "venue",
		OrgWords:   "venue or promoter",
		CodesLabel: "Or a genre",
		CodeReason: "Genre matches",
		Codes:      []core.Choice{{Value: "jazz", Name: "Jazz"}, {Value: "folk", Name: "Folk"}},
		DaysLabel:  "Time left to apply",
		Amounts:    []float64{500, 2000, 10000},
		Days:       []int{7, 14, 30},
		Location:   time.UTC,
	}
}

// Fixture names what Seed stored: items and searches by a short name.
type Fixture struct {
	Items    map[string]int64
	Searches map[string]int64
}

// rec is one record of a seeded item.
type rec struct {
	source string
	scope  core.Scope
	seen   time.Time
	en     core.Entry
}

// gig returns an entry with facts.
func gig(guid, lang, title, kind string, facts map[string]any, orgs ...core.Org) core.Entry {
	en := core.Entry{GUID: guid, Title: title, URL: "https://board.example/" + guid, Lang: lang, Kind: kind, Stage: "open", Orgs: orgs}
	for k, v := range facts {
		core.SetFact(&en, k, v)
	}
	return en
}

// Seed stores ten gigs, their records and organisations, two verdicts, three
// favourites and four searches (one paused) at now, and matches the
// searches. Item names:
//
//	quartet      en, venue Blue Note Club, fee 2,400 EUR, deadline in 2 days, new, favourite, relevant
//	harbour      de, two disagreeing records (board and hall): deadline 18 vs 20 days ahead, length 36 vs 30 months
//	residency    en, the hall's residency, open all year, fee up to 80,000 EUR, favourite
//	greek        el, no fee, deadline in 9 days at 13:00
//	festival     es, no fee, promoter only
//	brunch       en, expired 5 days ago, favourite
//	orchestra    de, fee 1,400,000 EUR, start any time
//	season       en, the hall's own, fee 222,000 EUR
//	usd          en, fee in USD (counts as not stated)
//	sessions     es, seen three days ago, fee 443,330 EUR, irrelevant
//
// Searches: "Jazz nights" (words jazz*), "Everything from Example Hall"
// (orgs), "Folk" (codes folk), "Summer festivals" (words festival, paused).
func Seed(t testing.TB, st *store.Store, now time.Time) Fixture {
	t.Helper()
	f := Flavour()
	day := func(d int) core.Date {
		y, m, dd := now.UTC().Date()
		return core.Date{At: time.Date(y, m, dd+d, 0, 0, 0, 0, time.UTC)}
	}
	at := func(d, hour int) core.Date {
		y, m, dd := now.UTC().Date()
		return core.Date{At: time.Date(y, m, dd+d, hour, 0, 0, 0, time.UTC), Time: true}
	}
	eur := func(n float64) core.Money { return core.Money{Amount: n, Currency: "EUR"} }
	venue := func(name, country string) core.Org { return core.Org{Role: "venue", Name: name, Country: country} }
	hall := core.Org{Role: "venue", Name: "Example Hall", Country: "DEU"}
	items := []struct {
		name string
		recs []rec
	}{
		{"quartet", []rec{{Board, core.ScopePlatform, now.Add(-2 * time.Hour), gig("quartet", "en", "Jazz quartet wanted for winter nights", "gig",
			map[string]any{"deadline": day(2), "fee": eur(2400), "start": "2027-03", "length": core.Months{N: 24}, "city": []string{"DEU"}, "genres": []string{"jazz"}},
			venue("Blue Note Club", "DEU"))}}},
		{"harbour", []rec{
			{Board, core.ScopePlatform, now.Add(-30 * time.Hour), gig("harbour-board", "de", "Jazzabende im Hafen, Bühne und Technik", "gig",
				map[string]any{"deadline": at(18, 12), "fee": eur(2421189), "start": "2027-03", "length": core.Months{N: 36}, "city": []string{"DEU"}, "genres": []string{"jazz"}},
				hall)},
			{Hall, core.ScopeOrganisation, now.Add(-29 * time.Hour), gig("harbour-hall", "de", "Jazzabende im Hafen", "gig",
				map[string]any{"deadline": at(20, 12), "start": "2027-03", "length": core.Months{N: 30}, "city": []string{"DEU"}},
				hall)},
		}},
		{"residency", []rec{{Hall, core.ScopeOrganisation, now.Add(-40 * time.Hour), gig("residency", "en", "Open call for folk residencies", "residency",
			map[string]any{"deadline": core.Date{Open: true}, "fee": core.Money{Amount: 80000, Currency: "EUR", Max: true}, "start": "any",
				"length": core.Months{N: 36, Max: true}, "city": []string{"AUT"}, "genres": []string{"folk"}},
			hall)}}},
		{"greek", []rec{{Board, core.ScopePlatform, now.Add(-5 * time.Hour), gig("greek", "el", "Συναυλία παραδοσιακής μουσικής", "gig",
			map[string]any{"deadline": at(9, 13), "start": "2027-02", "length": core.Months{N: 1}, "city": []string{"GRC"}, "genres": []string{"folk"}},
			venue("Δημοτικό Θέατρο", "GRC"))}}},
		{"festival", []rec{{Board, core.ScopePlatform, now.Add(-6 * time.Hour), gig("festival", "es", "Festival de verano en la plaza", "gig",
			map[string]any{"deadline": day(24), "city": []string{"ESP"}},
			core.Org{Role: "promoter", Name: "Ayuntamiento de Ejemplo", Country: "ESP"})}}},
		{"brunch", []rec{{Board, core.ScopePlatform, now.Add(-20 * 24 * time.Hour), gig("brunch", "en", "Last-minute jazz brunch", "gig",
			map[string]any{"deadline": day(-5), "fee": eur(950), "genres": []string{"jazz"}},
			venue("Blue Note Club", "DEU"))}}},
		{"orchestra", []rec{{Board, core.ScopePlatform, now.Add(-50 * time.Hour), gig("orchestra", "de", "Orchesterreise im Herbst", "gig",
			map[string]any{"deadline": at(30, 12), "fee": eur(1400000), "start": "any", "length": core.Months{N: 2}, "city": []string{"DEU"}},
			venue("Konzerthaus Beispielstadt", "DEU"))}}},
		{"season", []rec{{Hall, core.ScopeOrganisation, now.Add(-60 * time.Hour), gig("season", "en", "Example Hall winter season", "gig",
			map[string]any{"deadline": at(39, 12), "fee": eur(222000), "start": "2027-01", "length": core.Months{N: 3}, "city": []string{"DEU"}},
			hall)}}},
		{"usd", []rec{{Board, core.ScopePlatform, now.Add(-70 * time.Hour), gig("usd", "en", "Touring support act", "gig",
			map[string]any{"deadline": at(42, 11), "fee": core.Money{Amount: 5000, Currency: "USD"}},
			core.Org{Role: "promoter", Name: "Example Tours", Country: "USA"})}}},
		{"sessions", []rec{{Board, core.ScopePlatform, now.Add(-72 * time.Hour), gig("sessions", "es", "Sesiones de jazz en directo", "gig",
			map[string]any{"deadline": at(29, 23), "fee": eur(443330), "city": []string{"ESP"}, "genres": []string{"jazz"}},
			venue("Sala Ejemplo", "ESP"))}}},
	}
	fx := Fixture{Items: map[string]int64{}, Searches: map[string]int64{}}
	for _, it := range items {
		fx.Items[it.name] = seedItem(t, st, f, now, it.recs)
	}
	for name, v := range map[string]string{"quartet": core.VerdictRelevant, "sessions": core.VerdictIrrelevant} {
		if err := st.SetVerdictAt(fx.Items[name], v, now.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"quartet", "residency", "brunch"} {
		if err := st.SetFavourite(fx.Items[name], true, now.Add(-time.Hour)); err != nil {
			t.Fatal(err)
		}
	}
	searches := []core.Search{
		{Name: "Jazz nights", Words: []string{"jazz*"}, NoAmount: true, Notify: core.NotifyNow},
		{Name: "Everything from Example Hall", Orgs: []string{"Example Hall"}, NoAmount: true, Notify: core.NotifySummary},
		{Name: "Folk", Codes: []string{"folk"}, NoAmount: true, Notify: core.NotifySummary},
		{Name: "Summer festivals", Words: []string{"festival"}, NoAmount: true, Notify: core.NotifyNever, Paused: true},
	}
	for _, s := range searches {
		s.Clean()
		if err := st.SaveSearch(&s, now.Add(-24*time.Hour)); err != nil {
			t.Fatal(err)
		}
		if _, err := engine.Rematch(st, f, s.ID, now); err != nil {
			t.Fatal(err)
		}
		fx.Searches[s.Name] = s.ID
	}
	return fx
}

// seedItem stores an item with its records, resolved like the engine does,
// and its organisation links.
func seedItem(t testing.TB, st *store.Store, f *core.Flavour, now time.Time, recs []rec) int64 {
	t.Helper()
	first := recs[0]
	it := core.Item{SourceKey: first.source, SubjectID: "gigs", SubjectName: "Gigs", Entry: first.en, Level: core.LevelDigest, SeenAt: first.seen}
	it.Orgs, it.Keys = nil, []string{"GIG-" + first.en.GUID}
	if len(recs) > 1 {
		it.Keys = []string{"GIG-SHARED"}
	}
	if err := st.InsertItem(&it); err != nil {
		t.Fatal(err)
	}
	var links []core.ItemEntity
	for _, r := range recs {
		en := r.en
		en.Keys = it.Keys
		rc := core.Record{ItemID: it.ID, SubjectID: "gigs", SourceKey: r.source, Entry: en, Scope: r.scope, Level: core.LevelDigest, SeenAt: r.seen, UpdatedAt: r.seen}
		if err := st.SaveRecord(&rc); err != nil {
			t.Fatal(err)
		}
		for _, o := range r.en.Orgs {
			id, err := st.EnsureEntity(o, now)
			if err != nil {
				t.Fatal(err)
			}
			links = append(links, core.ItemEntity{EntityID: id, Role: o.Role})
		}
	}
	stored, err := st.Records(it.ID)
	if err != nil {
		t.Fatal(err)
	}
	f.Resolve(&it, stored, nil)
	if err := st.UpdateItem(&it); err != nil {
		t.Fatal(err)
	}
	if err := st.SetItemEntities(it.ID, links); err != nil {
		t.Fatal(err)
	}
	return it.ID
}
