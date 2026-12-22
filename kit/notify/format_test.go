package notify

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/0xandi/foghorn/kit/core"
)

func TestSanitize(t *testing.T) {
	tests := []struct{ in, want string }{
		{"@room the build is down", "＠room the build is down"},
		{"cc @channel @everyone @here", "cc ＠channel ＠everyone ＠here"},
		{"<!here> deploy now <!channel>", "‹!here› deploy now ‹!channel›"},
		{"<@U123> and <#C42>", "‹＠U123› and ‹#C42›"},
		{"a\tb\n\n  c\r\nd", "a b c d"},
		{"  padded  ", "padded"},
		{"non\u00a0breaking\u2028line", "non breaking line"},
		{"bell\x07 and \x1b[31mescape\x7f", "bell and [31mescape"},
		{"ad\u200bmin\u200d", "admin"},
		{"evil\u202egnp.exe", "evilgnp.exe"},
		{"\u2066isolated\u2069 \ufeffbom", "isolated bom"},
		{"Grüße aus 東京", "Grüße aus 東京"},
		{"", ""},
	}
	for _, tt := range tests {
		if got := Sanitize(tt.in); got != tt.want {
			t.Errorf("Sanitize(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestSummary(t *testing.T) {
	tests := []struct {
		text string
		max  int
		want string
	}{
		{"First sentence. Second one.", 200, "First sentence."},
		{"Wow! Next", 200, "Wow!"},
		{"Why? Because.", 200, "Why?"},
		{"Line one\nLine two", 200, "Line one"},
		{"Authors: Jacob Cooper\nRailway identified an incident. More.", 200, "Railway identified an incident."},
		{"Nov 3, 08:00 UTC\nResolved - This incident has been resolved.", 200, "Resolved - This incident has been resolved."},
		{"a\nb\nc\nd\nToo far down.", 200, "a"},
		{"\n\n   Leading blanks. More", 200, "Leading blanks."},
		{"### Impact\n\nThe parser crashes. Details", 200, "The parser crashes."},
		{"Version 1.2.3 is out", 200, "Version 1.2.3 is out"},
		{"Ping @room now. Later", 200, "Ping ＠room now."},
		{"abcdefgh", 5, "ab..."},
		{"äöüäöüäöü", 5, "äö..."},
		{"abcdef", 2, ".."},
		{"word word word", 8, "word..."},
		{"", 200, ""},
		{strings.Repeat("a", 300), 200, strings.Repeat("a", 197) + "..."},
	}
	for _, tt := range tests {
		if got := Summary(tt.text, tt.max); got != tt.want {
			t.Errorf("Summary(%q, %d) = %q, want %q", tt.text, tt.max, got, tt.want)
		}
	}
}

// extra are the extra fields of a made-up app.
type extra struct {
	Note string `json:"note,omitempty"`
}

// testFormat is how that app words its messages.
var testFormat = Format{
	App:     core.App{Name: "Testapp", Command: "testapp"},
	Dropped: "off topic",
	Lines: func(it core.Item) []string {
		return []string{strings.Join(it.Keys, ", "), core.ExtraOf[extra](it.Entry).Note}
	},
	Suffix: func(it core.Item) string { return core.ExtraOf[extra](it.Entry).Note },
}

// An app's lines go before the link: made safe, empty ones left out.
func TestFormatLines(t *testing.T) {
	it := core.Item{SubjectName: "Acme", Entry: core.Entry{Title: "Title", URL: "https://acme.example/"}}
	it.SetExtra(extra{Note: "for @room\nand <!here>"})
	if got, want := testFormat.Alert(it), "[ALERT] Acme\nTitle\nfor ＠room and ‹!here›\nhttps://acme.example/"; got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	if got, want := (Format{}).Alert(it), "[ALERT] Acme\nTitle\nhttps://acme.example/"; got != want {
		t.Errorf("without hooks:\n%s\nwant:\n%s", got, want)
	}
}

func TestFormatAlertGroupedPosts(t *testing.T) {
	const src = "rss:railway:https://blog.railway.com/rss.xml"
	day1 := time.Date(2026, 10, 21, 21, 0, 0, 0, time.UTC)
	day2, day3 := day1.Add(4*time.Hour), day1.Add(27*time.Hour)
	post := func(title, link string, seen time.Time) core.Report {
		return core.Report{Source: src, Title: title, URL: link, SeenAt: seen}
	}
	it := core.Item{
		SourceKey:   src,
		SubjectID:   "railway",
		SubjectName: "Railway",
		Entry: core.Entry{
			Title: "Security Disclosure: Wednesday October 21st",
			Text:  "Railway identified unauthorized access. More below.",
			URL:   "https://blog.railway.com/p/security-disclosure",
		},
		Level:   core.LevelAlert,
		SeenAt:  day1,
		AlertAt: day3,
		SentAt:  day2, // the alert listing rec-1 went out
		Also: []core.Report{
			post("Security Disclosure Recommendation: rotate tokens", "https://blog.railway.com/p/rec-1", day2),
			{Source: "kev", Title: "Railway flaw", URL: "https://www.cisa.gov/kev", SeenAt: day3},
			post("Preliminary Report: Oct 21st Security Incident", "https://blog.railway.com/p/preliminary-report", day3),
			post("@everyone <!here> read this", "javascript:alert(1)", day3),
		},
	}
	want := "[ALERT UPDATE] Railway\n" +
		"Update: 2 new posts from this feed\n" +
		"Security Disclosure: Wednesday October 21st\n" +
		"Railway identified unauthorized access.\n" +
		"https://blog.railway.com/p/security-disclosure\n" +
		"New posts:\n" +
		"- Preliminary Report: Oct 21st Security Incident  https://blog.railway.com/p/preliminary-report\n" +
		"- ＠everyone ‹!here› read this"
	if got := testFormat.Alert(it); got != want {
		t.Errorf("update:\n%s\n\nwant:\n%s", got, want)
	}

	// A replay sends the first alert with every post already attached.
	first := it
	first.AlertAt, first.SentAt, first.Also = day1, time.Time{}, []core.Report{post("Security Disclosure Recommendation: rotate tokens", "https://blog.railway.com/p/rec-1", day1)}
	want = "[ALERT] Railway\n" +
		"Security Disclosure: Wednesday October 21st\n" +
		"Railway identified unauthorized access.\n" +
		"https://blog.railway.com/p/security-disclosure\n" +
		"1 more post from this feed:\n" +
		"- Security Disclosure Recommendation: rotate tokens  https://blog.railway.com/p/rec-1"
	if got := testFormat.Alert(first); got != want {
		t.Errorf("first alert:\n%s\n\nwant:\n%s", got, want)
	}

	// Many long posts: the card stays under maxText and keeps its link.
	many := it
	many.Also = nil
	for i := range 40 {
		many.Also = append(many.Also, post(strings.Repeat("t", 300), fmt.Sprintf("https://blog.railway.com/p/%d", i), day3))
	}
	got := testFormat.Alert(many)
	if len(got) > maxText || !strings.Contains(got, "\nUpdate: 40 new posts from this feed\n") ||
		!strings.Contains(got, "\nhttps://blog.railway.com/p/security-disclosure\nNew posts:\n- ttt") {
		t.Errorf("long update has %d bytes:\n%s", len(got), got)
	}
}

func TestFormatAlertHostileText(t *testing.T) {
	it := core.Item{
		SubjectName: "Acme @room",
		Entry: core.Entry{
			Title: "@everyone <!here>\u202e " + strings.Repeat("x", 300),
			Text:  strings.Repeat("y", 500),
			URL:   "https://medium.com/@acme/post?x=<!here>",
		},
	}
	got := testFormat.Alert(it)
	lines := strings.Split(got, "\n")
	if len(lines) != 4 {
		t.Fatalf("want 4 lines, got %d:\n%s", len(lines), got)
	}
	if lines[0] != "[ALERT] Acme ＠room" {
		t.Errorf("header = %q", lines[0])
	}
	if n := utf8.RuneCountInString(lines[1]); n != 120 || !strings.HasPrefix(lines[1], "＠everyone ‹!here› xxx") || !strings.HasSuffix(lines[1], "...") {
		t.Errorf("title (%d runes) = %q", n, lines[1])
	}
	if n := utf8.RuneCountInString(lines[2]); n != 200 {
		t.Errorf("summary has %d runes, want 200", n)
	}
	if lines[3] != "https://medium.com/%40acme/post?x=%3C!here%3E" {
		t.Errorf("link = %q", lines[3])
	}
	if strings.ContainsAny(got, "@<>\u202e") {
		t.Errorf("unsafe characters left in:\n%s", got)
	}
}

func TestFormatAlertCap(t *testing.T) {
	it := core.Item{
		SubjectName: strings.Repeat("東", 500),
		Entry: core.Entry{
			Title: strings.Repeat("t", 500),
			Text:  strings.Repeat("s", 500),
			URL:   "https://acme.example/" + strings.Repeat("u", 5000),
			Keys:  slices.Repeat([]string{"CVE-2026-12345"}, 400),
		},
		Reason: "now confirmed",
		SentAt: time.Date(2026, 11, 4, 8, 0, 0, 0, time.UTC),
	}
	got := testFormat.Alert(it)
	if len(got) > maxText || !strings.HasPrefix(got, "[ALERT UPDATE] 東東") || !strings.Contains(got, "\nUpdate: now confirmed\n") {
		t.Errorf("card has %d bytes, want at most %d with header and update line:\n%s", len(got), maxText, got)
	}
}

func TestSafeLink(t *testing.T) {
	tests := []struct{ in, want string }{
		{"https://example.com/a?b=c", "https://example.com/a?b=c"},
		{" http://example.com/x ", "http://example.com/x"},
		{"https://example.com/\u202ereversed", "https://example.com/%E2%80%AEreversed"},
		{"https://example.com/?q=a\u200bb", "https://example.com/?q=a%E2%80%8Bb"},
		{"https://google.com@evil.example/", ""},
		{"javascript:alert(1)", ""},
		{"ftp://example.com/file", ""},
		{"/relative/path", ""},
		{"", ""},
	}
	for _, tt := range tests {
		if got := safeLink(tt.in); got != tt.want {
			t.Errorf("safeLink(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func day(s string) time.Time {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestFormatDigest(t *testing.T) {
	item := func(name, level, title, link, published string) core.Item {
		return core.Item{
			SubjectName: name,
			Level:       core.Level(level),
			Entry:       core.Entry{Title: title, URL: link, Published: day(published)},
		}
	}
	at := func(s string) time.Time {
		t, err := time.Parse("2006-01-02 15:04", s)
		if err != nil {
			panic(err)
		}
		return t
	}
	d := core.Digest{
		Since: day("2026-11-03"),
		Until: day("2026-11-04"),
		Items: []core.Item{
			item("Railway", "digest", "Old post", "https://blog.railway.com/p/old", "2026-11-01"),
			item("Railway", "alert", "Incident report", "https://blog.railway.com/p/incident", "2026-10-21"),
			item("Next.js", "alert", "Next.js middleware bypass", "https://osv.dev/vulnerability/GHSA-1", "2026-11-02"),
			item("Next.js", "digest", "Next.js cache poisoning", "https://osv.dev/vulnerability/GHSA-2", "2026-11-01"),
			item("Railway", "digest", "New region <!here>", "https://blog.railway.com/p/region", "2026-11-03"),
			item("cloudflare", "digest", "No link here", "", "2026-11-03"),
		},
		Dropped: 41,
		Sources: 14,
		Failing: []core.SourceState{
			{Key: "rss:acme:https://acme.example/feed.xml", LastError: "HTTP 404\nnot found", Failures: 9, FailingSince: at("2026-10-31 09:30")},
			{Key: "kev", LastError: "timeout", Failures: 1, FailingSince: at("2026-11-03 22:00")},
		},
		Unsent: []core.Item{
			item("Next.js", "alert", "Next.js middleware bypass", "https://osv.dev/vulnerability/GHSA-1", "2026-11-02"),
			item("Railway", "alert", "Incident report @room", "https://blog.railway.com/p/incident", "2026-10-21"),
		},
		Channels: []string{"alert channel 2 (matrix): HTTP status 502"},
	}
	d.Items[3].SetExtra(extra{Note: "fixed in 15.2.3 and 14.2.30"})
	want := `Testapp digest 2026-11-04
6 new items since 3 Nov 00:00. 12 of 14 sources OK.
41 posts were dropped as off topic; see the web page, Results, Dropped.

2 alerts could not be sent
- Next.js: Next.js middleware bypass
- Railway: Incident report ＠room

Channels whose last send failed
- alert channel 2 (matrix): HTTP status 502

Sources failing
- acme rss acme.example (since 31 Oct 09:30, needs attention): HTTP 404 not found
- kev (since 3 Nov 22:00): timeout

cloudflare
- [digest] No link here

Next.js
- [alert] Next.js middleware bypass  https://osv.dev/vulnerability/GHSA-1
- [digest] Next.js cache poisoning · fixed in 15.2.3 and 14.2.30  https://osv.dev/vulnerability/GHSA-2

Railway
- [alert] Incident report  https://blog.railway.com/p/incident
- [digest] New region ‹!here›  https://blog.railway.com/p/region
- [digest] Old post  https://blog.railway.com/p/old`
	if got := testFormat.Digest(d); got != want {
		t.Errorf("got:\n%s\n\nwant:\n%s", got, want)
	}
	if d.Items[0].Title != "Old post" {
		t.Error("FormatDigest reordered the caller's items")
	}
}

func TestFormatDigestEdgeCases(t *testing.T) {
	cet := time.FixedZone("CET", 3600)
	morning := time.Date(2026, 11, 4, 8, 0, 0, 0, cet)
	tests := []struct {
		name string
		d    core.Digest
		want string
	}{
		{"empty", core.Digest{Until: day("2026-11-04")},
			"Testapp digest 2026-11-04\nNothing new. No sources polled yet."},
		{"quiet day, times in the digest's location",
			core.Digest{Since: morning.Add(-24 * time.Hour).UTC(), Until: morning, Sources: 14},
			"Testapp digest 2026-11-04\nNothing new since 3 Nov 08:00. All 14 sources OK."},
		{"one source", core.Digest{Until: morning, Sources: 1},
			"Testapp digest 2026-11-04\nNothing new. 1 of 1 source OK."},
		{"one of each",
			core.Digest{
				Until:   morning,
				Sources: 3,
				Dropped: 1,
				Failing: []core.SourceState{{Key: "osv:npm", LastError: "timeout", Failures: 1, FailingSince: morning.Add(-time.Hour)}},
				Unsent:  []core.Item{{SubjectID: "acme", Level: core.LevelAlert, Entry: core.Entry{Title: "Breach"}}},
			},
			"Testapp digest 2026-11-04\nNothing new. 2 of 3 sources OK.\n" +
				"1 post was dropped as off topic; see the web page, Results, Dropped.\n\n" +
				"1 alert could not be sent\n- acme: Breach\n\n" +
				"Sources failing\n- osv:npm (since 4 Nov 07:00): timeout"},
		{"failing sources without a count",
			core.Digest{Until: morning, Failing: []core.SourceState{{Key: "kev", LastError: "timeout", Failures: 1, FailingSince: morning}}},
			"Testapp digest 2026-11-04\nNothing new. 0 of 1 source OK.\n\nSources failing\n- kev (since 4 Nov 08:00): timeout"},
		{"one item, no date",
			core.Digest{Items: []core.Item{{SubjectID: "acme", Level: core.LevelDigest, Entry: core.Entry{Title: "Hello"}}}},
			"Testapp digest\n1 new item. No sources polled yet.\n\nacme\n- [digest] Hello"},
	}
	for _, tt := range tests {
		if got := testFormat.Digest(tt.d); got != tt.want {
			t.Errorf("%s: got:\n%s\n\nwant:\n%s", tt.name, got, tt.want)
		}
	}
}

// longDigest has 30 items and 5 failing sources, well over maxText.
func longDigest() core.Digest {
	d := core.Digest{Since: day("2026-11-03"), Until: day("2026-11-04")}
	for i := range 30 {
		d.Items = append(d.Items, core.Item{SubjectName: "Acme", Level: core.LevelDigest, Entry: core.Entry{
			Title: fmt.Sprintf("Item %d %s", i, strings.Repeat("x", 60)),
			URL:   fmt.Sprintf("https://acme.example/p/%d", i),
		}})
	}
	for range 5 {
		d.Failing = append(d.Failing, core.SourceState{Key: "kev", LastError: strings.Repeat("e", 300)})
	}
	return d
}

func TestFormatDigestCap(t *testing.T) {
	got := testFormat.Digest(longDigest())
	more := "\n- more items: testapp alerts --since 2026-11-03 --limit 0"
	if len(got) > maxText || !strings.HasPrefix(got, "Testapp digest 2026-11-04\n30 new items since 3 Nov 00:00.") || !strings.HasSuffix(got, more) {
		t.Errorf("digest has %d bytes, want at most %d ending in %q:\n%s", len(got), maxText, more, got)
	}
	if n := strings.Count(got, "\n- kev (since "); n != 5 {
		t.Errorf("%d of 5 failing sources survived the cut, want all: problems come before items", n)
	}
}

func TestCapText(t *testing.T) {
	s := strings.Repeat(strings.Repeat("a", 99)+"\n", 50)
	got := capText(s, "\nmore")
	head, ok := strings.CutSuffix(got, "\nmore")
	if len(got) > maxText || !ok || !strings.HasPrefix(s, head+"\n") {
		t.Errorf("capText = %d bytes, not cut at a line before %q", len(got), "\nmore")
	}
	if short := "a\nb"; capText(short, "\nmore") != short {
		t.Error("capText changed a short text")
	}
}

func TestDigestNamesResultsPage(t *testing.T) {
	f := Format{App: core.App{Name: "Testapp"}, Results: "Found"}
	if got := f.Digest(core.Digest{Dropped: 2}); !strings.Contains(got, "2 posts were dropped as not relevant; see the web page, Found, Dropped.") {
		t.Errorf("digest:\n%s", got)
	}
}
