package core

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestMoneyShort(t *testing.T) {
	for amount, want := range map[float64]string{
		950: "950", 999.4: "999", 999.6: "1k", 1000: "1k", 80000: "80k", 222000: "222k", 443330: "443k",
		999499: "999k", 999600: "1.0M", 1392258: "1.4M", 2421189: "2.4M", 12000000: "12.0M",
	} {
		if num, cur := MoneyShort(Money{Amount: amount, Currency: "EUR"}); num != want || cur != "EUR" {
			t.Errorf("MoneyShort(%v) = %q %q, want %q EUR", amount, num, cur, want)
		}
	}
	for m, want := range map[Money]string{
		{Amount: 2421189, Currency: "EUR"}:             "2,421,189 EUR",
		{Amount: 80000, Currency: "EUR", Max: true}:    "Up to 80,000 EUR",
		{Amount: 950.5, Currency: "USD"}:               "951 USD",
		{Amount: 1234567890, Currency: "EUR"}:          "1,234,567,890 EUR",
		{Amount: 125000.4, Currency: "EUR", Max: true}: "Up to 125,000 EUR",
	} {
		if got := MoneyFull(m); got != want {
			t.Errorf("MoneyFull(%+v) = %q, want %q", m, got, want)
		}
	}
}

func TestDates(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	now := time.Date(2026, 12, 21, 23, 30, 0, 0, time.UTC) // already the 22nd in Berlin
	timed := Date{At: time.Date(2027, 1, 18, 11, 0, 0, 0, time.UTC), Time: true}
	dateOnly := Date{At: time.Date(2027, 1, 18, 0, 0, 0, 0, time.UTC)}
	open := Date{Open: true}
	tests := []struct {
		d                Date
		full, short, day string
		left             int
	}{
		{timed, "Mon 18 January, 12:00", "18 Jan", "18 January", 27},
		{dateOnly, "Mon 18 January", "18 Jan", "18 January", 27},
		{open, "No deadline", "no deadline", "no deadline", 0},
		{Date{At: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)}, "Mon 21 December", "21 Dec", "21 December", -1},
	}
	for _, tt := range tests {
		if got := DateFull(tt.d, berlin); got != tt.full {
			t.Errorf("DateFull(%+v) = %q, want %q", tt.d, got, tt.full)
		}
		if got := DateShort(tt.d, berlin); got != tt.short {
			t.Errorf("DateShort(%+v) = %q, want %q", tt.d, got, tt.short)
		}
		if got := DateDay(tt.d, berlin); got != tt.day {
			t.Errorf("DateDay(%+v) = %q, want %q", tt.d, got, tt.day)
		}
		if !tt.d.Open {
			if got := DaysLeft(tt.d, now, berlin); got != tt.left {
				t.Errorf("DaysLeft(%+v) = %d, want %d", tt.d, got, tt.left)
			}
		}
	}
	for in, want := range map[string]string{"2027-03": "Mar 2027", "any": "Any time", "soon": "soon"} {
		if got := MonthText(in); got != want {
			t.Errorf("MonthText(%q) = %q, want %q", in, got, want)
		}
	}
	for m, want := range map[Months]string{{N: 24}: "24 months", {N: 1}: "1 month", {N: 36, Max: true}: "Up to 36 months"} {
		if got := MonthsText(m); got != want {
			t.Errorf("MonthsText(%+v) = %q, want %q", m, got, want)
		}
	}
	for code, want := range map[string]string{"DEU": "Germany", "COD": "DR Congo", "COG": "Congo", "grc": "Greece", "XXX": "XXX"} {
		if got := PlaceName(code); got != want {
			t.Errorf("PlaceName(%q) = %q, want %q", code, got, want)
		}
	}
	if Count(1, "day", "days") != "1 day" || Count(2, "day", "days") != "2 days" {
		t.Error("Count")
	}
}

// The Sources table shows these four forms of Relative.
func TestRelative(t *testing.T) {
	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skip(err)
	}
	now := time.Date(2026, 12, 22, 15, 37, 0, 0, time.UTC) // 16:37 in Berlin
	tests := map[time.Time]string{
		now: "Today, 16:37",
		time.Date(2026, 12, 21, 8, 10, 0, 0, time.UTC): "Yesterday, 09:10",
		time.Date(2026, 12, 23, 3, 37, 0, 0, time.UTC): "Tomorrow, 04:37",
		time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC): "18 December",
		time.Date(2025, 12, 18, 12, 0, 0, 0, time.UTC): "18 December 2025",
		{}: "Never",
	}
	for at, want := range tests {
		if got := Relative(at, now, berlin); got != want {
			t.Errorf("Relative(%v) = %q, want %q", at, got, want)
		}
	}
}

func TestDateJSON(t *testing.T) {
	d := Date{At: time.Date(2027, 1, 18, 12, 0, 0, 999, time.FixedZone("CET", 3600)), Time: true}
	b, err := json.Marshal(d)
	if err != nil || string(b) != `{"at":"2027-01-18T11:00:00Z","time":true}` {
		t.Errorf("Marshal = %s, %v", b, err)
	}
	var back Date
	if err := json.Unmarshal(b, &back); err != nil || !back.At.Equal(d.At.Truncate(time.Second)) || !back.Time {
		t.Errorf("Unmarshal = %+v, %v", back, err)
	}
	if b, _ := json.Marshal(Date{Open: true}); string(b) != `{"open":true}` {
		t.Errorf("open = %s", b)
	}
	if b, _ := json.Marshal(Date{At: time.Date(2027, 1, 18, 0, 0, 0, 0, time.UTC)}); string(b) != `{"at":"2027-01-18T00:00:00Z"}` {
		t.Errorf("date only = %s", b)
	}
}

func TestFacts(t *testing.T) {
	var en Entry
	en.SetExtra(map[string]any{"severity": "HIGH"})
	SetFact(&en, "fee", Money{Amount: 5, Currency: "EUR"})
	SetFact(&en, "city", []string{"DEU"})
	it := Item{Entry: en}
	if m, ok := FactOf[Money](it, "fee"); !ok || m.Amount != 5 {
		t.Errorf("fee = %+v, %v", m, ok)
	}
	if s, ok := FactOf[string](it, "severity"); !ok || s != "HIGH" {
		t.Errorf("severity = %q, %v", s, ok)
	}
	if _, ok := FactOf[Money](it, "city"); ok {
		t.Error("a list read as money")
	}
	if _, ok := FactOf[string](it, "missing"); ok {
		t.Error("a missing fact read")
	}
	SetFact(&it.Entry, "fee", nil)
	SetFact(&it.Entry, "city", nil)
	SetFact(&it.Entry, "severity", nil)
	if it.Extra != nil {
		t.Errorf("Extra after deleting every fact = %s", it.Extra)
	}
}

func TestSourceKeysAndChecks(t *testing.T) {
	mail := Source{Type: "mail", URL: "imaps://mail.example.net/INBOX", User: "${ALERTS_USER}", Password: "${ALERTS_PASSWORD}", From: []string{"Alerts@Board.example", "a@b.example"}}
	if got, want := mail.Key("acme"), "mail:acme:${ALERTS_USER}@mail.example.net/INBOX?from=a@b.example,alerts@board.example"; got != want {
		t.Errorf("mail key = %q, want %q", got, want)
	}
	other := mail
	other.From = []string{"x@b.example"}
	if mail.Key("acme") == other.Key("acme") {
		t.Error("two sender lists share a key")
	}
	if err := mail.Validate(); err != nil {
		t.Errorf("mail: %v", err)
	}
	bad := map[string]Source{
		"page without http":  {Type: "page", URL: "ftp://x.example/"},
		"page links":         {Type: "page", URL: "https://x.example/", Links: "calls/"},
		"mail without from":  {Type: "mail", URL: mail.URL, User: "u", Password: "${P}"},
		"mail plain secret":  {Type: "mail", URL: mail.URL, User: "u", Password: "hunter2", From: []string{"a@b.example"}},
		"mail not imaps":     {Type: "mail", URL: "imap://mail.example.net/INBOX", User: "u", Password: "${P}", From: []string{"a@b.example"}},
		"mail without user":  {Type: "mail", URL: mail.URL, Password: "${P}", From: []string{"a@b.example"}},
		"rss with a command": {Type: "rss", URL: "https://x.example/feed", Command: []string{"x"}},
		"unknown scope":      {Type: "rss", URL: "https://x.example/feed", Scope: "world"},
	}
	for name, s := range bad {
		if s.Validate() == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	good := Source{Type: "page", URL: "https://x.example/calls/", Links: "/calls/", Scope: ScopeOrganisation}
	if err := good.Validate(); err != nil {
		t.Errorf("page: %v", err)
	}
	for typ, want := range map[string]Arrival{"rss": ArrivalFeed, "page": ArrivalPage, "exec": ArrivalExec} {
		s := Source{Type: typ}
		if ArrivalOf(s) != want || AccessOf(s) != AccessOpen {
			t.Errorf("ArrivalOf(%s) = %s", s.Type, ArrivalOf(s))
		}
	}
	if ArrivalOf(mail) != ArrivalMail || AccessOf(mail) != AccessLogin {
		t.Error("mail arrival or access")
	}
}

func TestSearchClean(t *testing.T) {
	s := Search{Name: "  ", Words: []string{" Jazz ", "jazz", "", "folk"}, Sources: []string{"a", "a", " "}}
	s.Clean()
	if s.Name != UnnamedSearch || !reflect.DeepEqual(s.Words, []string{"Jazz", "folk"}) || !reflect.DeepEqual(s.Sources, []string{"a"}) || s.Notify != NotifySummary {
		t.Errorf("Clean = %+v", s)
	}
}

// testFlavour has the facts of the gigs flavour (kit/internal/kittest),
// which this package cannot import.
func testFlavour() *Flavour {
	return &Flavour{
		Item: "gig", Items: "gigs",
		Stages: []Choice{{Value: "announced"}, {Value: "open"}, {Value: "booked"}},
		Facts: []Fact{
			{Key: "deadline", Type: FactDate, Label: "Apply by", Policy: PolicyEarliest},
			{Key: "fee", Type: FactMoney, Label: "Fee", Policy: PolicyOwn},
			{Key: "start", Type: FactMonth, Label: "Start", Phrase: "Starts %s", Policy: PolicyOwn},
			{Key: "length", Type: FactMonths, Label: "Length", Policy: PolicyOwn},
			{Key: "city", Type: FactPlace, Label: "Place", Policy: PolicyUnion},
			{Key: "seats", Type: FactBool, Label: "Seats", Policy: PolicyAny},
			{Key: "note", Type: FactText, Label: "Note", Policy: PolicyNewest},
		},
		Line: []string{"start", "length"}, Deadline: "deadline", Amount: "fee", Currency: "EUR",
		Roles:   []Role{{Value: "venue", Filter: true}, {Value: "promoter", Filter: true}, {Value: "act"}},
		Subline: []string{"venue", "promoter"}, Location: time.UTC,
	}
}

func record(key string, scope Scope, updated time.Time, stage string, facts map[string]any) Record {
	r := Record{SourceKey: key, Scope: scope, UpdatedAt: updated}
	r.Stage = stage
	for k, v := range facts {
		SetFact(&r.Entry, k, v)
	}
	return r
}

func TestResolve(t *testing.T) {
	f := testFlavour()
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	day := func(d int) Date { return Date{At: time.Date(2027, 1, d, 12, 0, 0, 0, time.UTC), Time: true} }
	board := record("board", ScopePlatform, t0.Add(time.Hour), "open", map[string]any{
		"deadline": day(18), "length": Months{N: 36}, "fee": Money{Amount: 100, Currency: "EUR"}, "city": []string{"DEU"}, "seats": false, "note": "old"})
	hall := record("hall", ScopeOrganisation, t0, "announced", map[string]any{
		"deadline": day(20), "length": Months{N: 30}, "fee": Money{Amount: 100.2, Currency: "EUR"}, "city": []string{"AUT", "DEU"}, "seats": true, "note": "new"})
	hall.Kind = "gig"
	it := Item{}
	it.SetExtra(map[string]string{"own": "kept"})
	diffs := f.Resolve(&it, []Record{board, hall}, func(key string) string { return strings.ToUpper(key) })
	want := []Diff{
		{Key: "deadline", Label: "Apply by", Says: []Said{{"BOARD", "18 January"}, {"HALL", "20 January"}}, Note: NoteEarlier},
		{Key: "length", Label: "Length", Says: []Said{{"BOARD", "36 months"}, {"HALL", "30 months"}}, Note: NoteOwn},
		{Key: "seats", Label: "Seats", Says: []Said{{"BOARD", "no"}, {"HALL", "yes"}}, Note: NoteAny},
		{Key: "note", Label: "Note", Says: []Said{{"BOARD", "old"}, {"HALL", "new"}}, Note: NoteRecent},
	}
	if !reflect.DeepEqual(diffs, want) {
		t.Errorf("diffs:\n got %+v\nwant %+v", diffs, want)
	}
	if d, _ := FactOf[Date](it, "deadline"); !d.At.Equal(day(18).At) {
		t.Errorf("deadline = %v", d)
	}
	if m, _ := FactOf[Months](it, "length"); m.N != 30 {
		t.Errorf("length = %v", m)
	}
	if c, _ := FactOf[[]string](it, "city"); !reflect.DeepEqual(c, []string{"DEU", "AUT"}) {
		t.Errorf("city = %v", c)
	}
	if s, _ := FactOf[bool](it, "seats"); !s {
		t.Error("seats: want true when one says so")
	}
	if n, _ := FactOf[string](it, "note"); n != "old" {
		t.Errorf("note = %q, want the most recently updated", n)
	}
	if o, _ := FactOf[string](it, "own"); o != "kept" {
		t.Error("an undeclared key was lost")
	}
	if it.Kind != "gig" || it.Stage != "open" {
		t.Errorf("kind %q stage %q", it.Kind, it.Stage)
	}
	// One record: no disagreement; a record lacking a fact does not disagree.
	lone := record("x", ScopePlatform, t0, "", map[string]any{"fee": Money{Amount: 1, Currency: "EUR"}})
	if d := f.Resolve(&it, []Record{board, lone}, nil); len(d) != 1 || d[0].Key != "fee" {
		t.Errorf("diffs with a record lacking facts = %+v", d)
	}
}

func TestLineTextAndSubline(t *testing.T) {
	f := testFlavour()
	var it Item
	if got := f.LineText(it, true); got != "Start and length not stated" {
		t.Errorf("all missing = %q", got)
	}
	SetFact(&it.Entry, "start", "2027-03")
	SetFact(&it.Entry, "length", Months{N: 24})
	if got := f.LineText(it, true); got != "Starts Mar 2027, 24 months" {
		t.Errorf("phrases = %q", got)
	}
	if got := f.LineText(it, false); got != "Mar 2027, 24 months" {
		t.Errorf("no phrases = %q", got)
	}
	ents := []ItemEntity{{Role: "act", Name: "The Band"}, {Role: "promoter", Name: "P"}, {Role: "venue", Name: "Hall"}, {Role: "venue", Name: "Club"}}
	if got := f.SublineOf(ents, it); got != "Hall, Club" {
		t.Errorf("subline = %q", got)
	}
	if got := f.SublineOf(ents[:1], it); got != "" {
		t.Errorf("act only = %q", got)
	}
	it.Orgs = []Org{{Role: "promoter", Name: "Own"}}
	if got := f.SublineOf(nil, it); got != "Own" {
		t.Errorf("from the entry = %q", got)
	}
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	for d, want := range map[Date]bool{
		{At: time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)}: true,
		{At: time.Date(2026, 12, 22, 0, 0, 0, 0, time.UTC)}: false,
		{At: now.Add(-time.Second), Time: true}:             true,
		{Open: true}:                                        false,
	} {
		SetFact(&it.Entry, "deadline", d)
		if got := f.Expired(it, now); got != want {
			t.Errorf("Expired(%+v) = %v", d, got)
		}
	}
	SetFact(&it.Entry, "fee", Money{Amount: 3, Currency: "USD"})
	if _, ok := f.AmountOf(it); ok {
		t.Error("an amount in another currency counted")
	}
}
