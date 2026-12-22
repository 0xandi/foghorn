package match

import (
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

func TestValid(t *testing.T) {
	for term, want := range map[string]string{
		"jazz": "", "jazz*": "", " live music ": "", "": "Empty word.", " * ": "Empty word.",
		"Hoch*wasser": "“Hoch*wasser”: a * may only end a word.", "**": "Empty word.", "a**": "“a**”: a * may only end a word.",
	} {
		got := ""
		if err := Valid(term); err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("Valid(%q) = %q, want %q", term, got, want)
		}
	}
}

func TestFind(t *testing.T) {
	tests := []struct {
		term, s string
		start   int // -1: no match
		end     int
	}{
		{"API", "Rapid API rollout", 6, 9},
		{"API", "Rapid", -1, 0},
		{"API", "APIs", -1, 0},
		{"API*", "Two APIs", 4, 7}, // the letters before the *
		{"Storm*", "The Stormwater drain", 4, 9},
		{"storm", "STORM today", 0, 5},
		{"live music", "great live \t music tonight", 6, 18},
		{"live music", "livemusic", -1, 0},
		{"straße", "STRAẞE frei", 0, 8},
		{"συναυλία", "Μεγάλη ΣΥΝΑΥΛΊΑ απόψε", 13, 29},
		{"cafe", "Le Café", -1, 0}, // no accent folding
		{"συναυλια", "Μεγάλη ΣΥΝΑΥΛΙΑ απόψε", 13, 29},
		{"jazz", "jazz2", -1, 0},
		{"jazz", "(jazz)", 1, 5},
		{"jazz", "nu-jazz", 3, 7},
		{"café", "Le Café-concert", 3, 8},
	}
	for _, tt := range tests {
		start, end, ok := Find(tt.term, tt.s)
		if tt.start < 0 {
			if ok {
				t.Errorf("Find(%q, %q) = %d-%d, want no match", tt.term, tt.s, start, end)
			}
			continue
		}
		if !ok || start != tt.start || end != tt.end {
			t.Errorf("Find(%q, %q) = %d-%d %v, want %d-%d", tt.term, tt.s, start, end, ok, tt.start, tt.end)
		}
	}
	if term, _, _, ok := First([]string{"folk", "jazz*"}, "Jazzy folk night"); !ok || term != "folk" {
		t.Errorf("First = %q %v, want the first term in the search's order", term, ok)
	}
}

func flavour() *core.Flavour {
	return &core.Flavour{
		Item: "gig", Items: "gigs",
		Kinds: []core.Choice{{Value: "gig", Name: "Gig"}, {Value: "residency", Name: "Residency"}},
		Facts: []core.Fact{
			{Key: "deadline", Type: core.FactDate, Label: "Apply by"},
			{Key: "fee", Type: core.FactMoney, Label: "Fee"},
			{Key: "city", Type: core.FactPlace, Label: "Place"},
			{Key: "genres", Type: core.FactCode, Label: "Genre"},
		},
		Deadline: "deadline", Amount: "fee", Currency: "EUR",
		Roles:      []core.Role{{Value: "venue", Filter: true}, {Value: "act"}},
		OrgNoun:    "venue",
		CodeReason: "Genre matches",
		Location:   time.UTC,
	}
}

func TestMatch(t *testing.T) {
	f := flavour()
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	it := core.Item{SourceKey: "rss:gigs:https://board.example/feed", Entry: core.Entry{Title: "Jazz quartet wanted", Text: "Winter nights at the club", Kind: "gig"}}
	core.SetFact(&it.Entry, "deadline", core.Date{At: time.Date(2026, 12, 30, 0, 0, 0, 0, time.UTC)})
	core.SetFact(&it.Entry, "fee", core.Money{Amount: 2400, Currency: "EUR"})
	core.SetFact(&it.Entry, "city", []string{"DEU"})
	core.SetFact(&it.Entry, "genres", []string{"jazz", "swing"})
	ents := []core.ItemEntity{{Role: "venue", Name: "Blue Note Club"}, {Role: "act", Name: "The Quartet"}}
	d := DocOf(f, it, nil, ents)
	noFee := DocOf(f, core.Item{Entry: core.Entry{Title: "Folk night"}}, []string{"x"}, nil)
	tests := []struct {
		name string
		s    core.Search
		d    Doc
		want *core.Hit // nil: no match
	}{
		{"everything", core.Search{}, d, &core.Hit{Where: core.HitAll}},
		{"title", core.Search{Words: []string{"quartet"}}, d, &core.Hit{Where: core.HitTitle, Word: "quartet"}},
		{"text", core.Search{Words: []string{"winter"}}, d, &core.Hit{Where: core.HitText, Word: "winter"}},
		{"title before text", core.Search{Words: []string{"winter", "jazz*"}}, d, &core.Hit{Where: core.HitTitle, Word: "jazz*"}},
		{"code", core.Search{Words: []string{"tuba"}, Codes: []string{"SWING"}}, d, &core.Hit{Where: core.HitCode, Word: "SWING"}},
		{"no word", core.Search{Words: []string{"tuba"}}, d, nil},
		{"source", core.Search{Sources: []string{"other"}}, d, nil},
		{"source listed", core.Search{Sources: []string{"other", it.SourceKey}}, d, &core.Hit{Where: core.HitAll}},
		{"kind", core.Search{Kinds: []string{"residency"}}, d, nil},
		{"no stage", core.Search{Stages: []string{"open"}}, d, nil},
		{"not in title", core.Search{Not: []string{"wanted"}}, d, nil},
		{"not in text", core.Search{Words: []string{"jazz"}, Not: []string{"club"}}, d, nil},
		{"org part", core.Search{Orgs: []string{"blue note"}}, d, &core.Hit{Where: core.HitOrg, Word: "blue note"}},
		{"org of a role without filter", core.Search{Orgs: []string{"quartet"}}, d, nil},
		{"org and words", core.Search{Orgs: []string{"Note"}, Words: []string{"jazz"}}, d, &core.Hit{Where: core.HitTitle, Word: "jazz"}},
		{"place", core.Search{Places: []string{"AUT"}}, d, nil},
		{"place listed", core.Search{Places: []string{"AUT", "DEU"}}, d, &core.Hit{Where: core.HitAll}},
		{"amount below", core.Search{MinAmount: 2500}, d, nil},
		{"amount at", core.Search{MinAmount: 2400}, d, &core.Hit{Where: core.HitAll}},
		{"amount missing", core.Search{}, noFee, nil},
		{"amount missing allowed", core.Search{NoAmount: true}, noFee, &core.Hit{Where: core.HitAll}},
		{"days too few", core.Search{MinDays: 9}, d, nil},
		{"days enough", core.Search{MinDays: 8}, d, &core.Hit{Where: core.HitAll}},
		{"days without deadline", core.Search{MinDays: 30, NoAmount: true}, noFee, &core.Hit{Where: core.HitAll}},
	}
	for _, tt := range tests {
		h, ok := Match(f, tt.s, tt.d, now)
		switch {
		case tt.want == nil && ok:
			t.Errorf("%s: matched with %+v", tt.name, h)
		case tt.want != nil && (!ok || h != *tt.want):
			t.Errorf("%s: %+v %v, want %+v", tt.name, h, ok, *tt.want)
		}
	}
	// Without an amount fact, a missing amount never stops a match.
	f.Amount = ""
	if _, ok := Match(f, core.Search{}, noFee, now); !ok {
		t.Error("a flavour without amounts checked one")
	}
}

func TestSentenceAndPhrase(t *testing.T) {
	f := flavour()
	tests := []struct {
		s                core.Search
		h                core.Hit
		sentence, phrase string
	}{
		{core.Search{}, core.Hit{Where: core.HitTitle, Word: "jazz*"}, "Title says “jazz*”", "title says “jazz*”"},
		{core.Search{}, core.Hit{Where: core.HitText, Word: "folk"}, "Description says “folk”", "description says “folk”"},
		{core.Search{}, core.Hit{Where: core.HitCode, Word: "jazz"}, "Genre matches", "genre matches"},
		{core.Search{}, core.Hit{Where: core.HitOrg, Word: "Example Hall"}, "Venue matches", "venue is Example Hall"},
		{core.Search{}, core.Hit{Where: core.HitAll}, "No words set, so everything fits", "every gig"},
		{core.Search{Sources: []string{"a"}}, core.Hit{Where: core.HitAll}, "No words set, so everything fits", "every gig from this source"},
		{core.Search{Sources: []string{"a", "b"}, Kinds: []string{"residency"}}, core.Hit{Where: core.HitAll}, "No words set, so everything fits", "every residency from these sources"},
	}
	for _, tt := range tests {
		if got := Sentence(f, tt.h); got != tt.sentence {
			t.Errorf("Sentence(%+v) = %q, want %q", tt.h, got, tt.sentence)
		}
		if got := Phrase(f, tt.s, core.Item{}, tt.h); got != tt.phrase {
			t.Errorf("Phrase(%+v) = %q, want %q", tt.h, got, tt.phrase)
		}
	}
	if err := Check(core.Search{Words: []string{"a*b"}, Notify: core.NotifyNow}); err == nil {
		t.Error("Check accepted a * inside a word")
	}
	if err := Check(core.Search{Words: []string{"jazz*"}, Notify: "loud"}); err == nil || err.Error() != "Unknown way to tell you: “loud”." {
		t.Errorf("Check(notify loud) = %v", err)
	}
}
