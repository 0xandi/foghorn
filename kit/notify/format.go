package notify

import (
	"cmp"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/0xandi/foghorn/kit/core"
)

// Sanitize makes untrusted feed text safe for chat: removes control
// characters, collapses whitespace to single spaces, and neutralises
// mentions and markup that could ping or mislead people: "@" becomes
// fullwidth "＠", "<" and ">" become "‹" and "›". Invisible format
// characters (zero-width and bidi controls) are removed too.
func Sanitize(s string) string {
	var b strings.Builder
	space := false
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			space = b.Len() > 0
			continue
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		switch r {
		case '@':
			r = '＠'
		case '<':
			r = '‹'
		case '>':
			r = '›'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Summary returns the first sentence of text (ending in ". ", "! ", "? " or
// a newline), sanitised and cut to at most max runes with "...".
// Blank lines and Markdown headings ("### Impact") are skipped. Leading lines
// that are not sentences, such as a byline or a date, are skipped too when
// one of the first few lines is a sentence.
func Summary(text string, max int) string {
	first, lines := "", 0
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			continue
		}
		end := len(line)
		for _, sep := range []string{". ", "! ", "? "} {
			if i := strings.Index(line, sep); i >= 0 && i+1 < end {
				end = i + 1
			}
		}
		s := Sanitize(line[:end])
		if s == "" {
			continue
		}
		if strings.ContainsAny(s[len(s)-1:], ".!?") {
			return cut(s, max)
		}
		if first == "" {
			first = s
		}
		if lines++; lines == summaryLines {
			break
		}
	}
	return cut(first, max)
}

// summaryLines is how many lines Summary reads looking for a sentence.
const summaryLines = 4

// Format is how an app words its messages. Only App must
// be set.
type Format struct {
	App     core.App
	Dropped string // why entries are dropped, as in "3 posts were dropped as <Dropped>"
	Results string // name of the results page of the web interface; "" = "Results"

	// Lines returns what a card says between the summary and the link, one
	// text per line; empty ones are left out. Suffix returns what a digest
	// line adds after the title. Both may hold text from feeds: it is made
	// safe afterwards. The items of both name their organisations (Orgs).
	// JSON returns the alert of webhook payloads. Each may be
	// nil: no lines, no suffix, and ToJSON.
	Lines  func(it core.Item) []string
	Suffix func(it core.Item) string
	JSON   func(it core.Item) any
}

func (f Format) json(it core.Item) any {
	if f.JSON != nil {
		return f.JSON(it)
	}
	return ToJSON(it)
}

// Alert renders one alert card as plain text, for example:
//
//	[ALERT] Railway
//	Incident report: unauthorized access to build logs
//	We detected unauthorized access to a subset of build logs on 21 October.
//	https://blog.railway.com/p/incident-report
//
// Lines adds lines before the link. An update (an earlier alert for the item
// went out: SentAt is set) uses the header "[ALERT UPDATE]" and a line saying
// what changed: new posts, or the item's Reason.
// Posts of the item's feed grouped into it since its last alert went out
// (the reports of its own source seen after SentAt) follow the link, one
// "- title  link" line each: an update says "Update: 2 new posts from this
// feed" and lists them under "New posts:", a first alert under "2 more posts
// from this feed:".
// Subject name and titles are cut to 120 characters, summary to 200, and
// the card to maxText bytes, cutting the end of the post list first. All
// feed-provided text goes through Sanitize. No emoji.
func (f Format) Alert(it core.Item) string {
	update := isUpdate(it)
	header := "[ALERT] "
	if update {
		header = "[ALERT UPDATE] "
	}
	posts := newPosts(it)
	lines := []string{header + subjectName(it)}
	if update {
		lines = append(lines, updateNote(it, len(posts)))
	}
	title := Clip(it.Title, 120)
	lines = append(lines, title)
	if s := Summary(it.Text, 200); s != title {
		lines = append(lines, s)
	}
	if f.Lines != nil {
		for _, l := range f.Lines(it) {
			lines = append(lines, Sanitize(l))
		}
	}
	lines = append(lines, safeLink(it.URL))
	if len(posts) > 0 {
		if update {
			lines = append(lines, "New posts:")
		} else {
			lines = append(lines, fmt.Sprintf("%d more %s from this feed:", len(posts), plural(len(posts), "post", "posts")))
		}
		for _, r := range posts {
			line := "- " + Clip(r.Title, 120)
			if link := safeLink(r.URL); link != "" {
				line += "  " + link
			}
			lines = append(lines, line)
		}
	}
	lines = slices.DeleteFunc(lines, func(s string) bool { return s == "" })
	return capText(strings.Join(lines, "\n"), "")
}

// isUpdate reports whether an earlier alert for the item went out.
func isUpdate(it core.Item) bool { return !it.SentAt.IsZero() }

// newPosts returns the posts of the item's feed grouped into it since its
// last alert went out: the reports of its own source seen after SentAt.
func newPosts(it core.Item) []core.Report {
	posts, _ := it.SplitReports()
	return slices.DeleteFunc(posts, func(r core.Report) bool { return !r.SeenAt.After(it.SentAt) })
}

// Digest renders the daily digest, which is also the health report:
// a header with the date, a health line ("Nothing new since 5 Nov 08:00.
// All 14 sources OK." or "3 new items since ... 13 of 14 sources OK."), the
// number of dropped posts, then a section for each kind of problem: alerts
// that could not be sent, channels whose last send failed, and failing
// sources (SourceLabel, since when, "needs attention" after 72 h, last
// error). Items come last, grouped by subject name (alerts first, then
// newest), one line each ("- [alert] title  link", or "- [alert] title ·
// suffix  link" with a Suffix). Times are shown in the
// location of d.Until. A digest over maxText bytes is cut at a line, so the
// problems survive and the cut drops items, and ends with a line pointing
// to the alerts command.
func (f Format) Digest(d core.Digest) string {
	more := "\n- more items: " + f.App.Command + " alerts --since " + d.Since.Format("2006-01-02") + " --limit 0"
	return capText(f.digestText(d), more)
}

// digestText is Digest without the cut at maxText.
func (f Format) digestText(d core.Digest) string {
	var b strings.Builder
	b.WriteString(f.App.Name + " digest")
	if !d.Until.IsZero() {
		b.WriteString(" " + d.Until.Format("2006-01-02"))
	}
	b.WriteString("\n" + health(d) + "\n")
	if d.Dropped > 0 {
		fmt.Fprintf(&b, "%d %s dropped as %s; see the web page, %s, Dropped.\n",
			d.Dropped, plural(d.Dropped, "post was", "posts were"), cmp.Or(f.Dropped, "not relevant"), cmp.Or(f.Results, "Results"))
	}

	if len(d.Unsent) > 0 {
		fmt.Fprintf(&b, "\n%d %s could not be sent\n", len(d.Unsent), plural(len(d.Unsent), "alert", "alerts"))
		for _, it := range d.Unsent {
			fmt.Fprintf(&b, "- %s: %s\n", subjectName(it), Clip(it.Title, 120))
		}
	}
	if len(d.Channels) > 0 {
		b.WriteString("\nChannels whose last send failed\n")
		for _, c := range d.Channels {
			b.WriteString("- " + Clip(c, 200) + "\n")
		}
	}
	if len(d.Failing) > 0 {
		b.WriteString("\nSources failing\n")
		for _, s := range d.Failing {
			note := "since " + shortTime(s.FailingSince, d)
			if s.NeedsAttention(d.Until) {
				note += ", needs attention"
			}
			fmt.Fprintf(&b, "- %s (%s): %s\n", Sanitize(core.SourceLabel(s.Key)), note, Clip(s.LastError, 120))
		}
	}

	items := slices.Clone(d.Items)
	slices.SortStableFunc(items, func(x, y core.Item) int {
		nx, ny := subjectName(x), subjectName(y)
		return cmp.Or(
			cmp.Compare(strings.ToLower(nx), strings.ToLower(ny)),
			cmp.Compare(nx, ny),
			cmp.Compare(y.Level.Rank(), x.Level.Rank()),
			newest(y).Compare(newest(x)),
		)
	})
	group := ""
	for i, it := range items {
		if name := subjectName(it); i == 0 || name != group {
			group = name
			b.WriteString("\n" + name + "\n")
		}
		line := fmt.Sprintf("- [%s] %s", it.Level, Clip(it.Title, 120))
		if f.Suffix != nil {
			if v := Sanitize(f.Suffix(it)); v != "" {
				line += " · " + v
			}
		}
		if link := safeLink(it.URL); link != "" {
			line += "  " + link
		}
		b.WriteString(line + "\n")
	}
	return strings.TrimSuffix(b.String(), "\n")
}

// health returns the digest's health line: what is new since d.Since and
// how many sources work, e.g. "3 new items since 5 Nov 08:00. 13 of 14
// sources OK."
func health(d core.Digest) string {
	news := "Nothing new"
	if n := len(d.Items); n > 0 {
		news = fmt.Sprintf("%d new %s", n, plural(n, "item", "items"))
	}
	if !d.Since.IsZero() {
		news += " since " + shortTime(d.Since, d)
	}
	failing := len(d.Failing)
	total := max(d.Sources, failing)
	switch {
	case total == 0:
		return news + ". No sources polled yet."
	case failing == 0 && total > 1:
		return fmt.Sprintf("%s. All %d sources OK.", news, total)
	}
	return fmt.Sprintf("%s. %d of %d %s OK.", news, total-failing, total, plural(total, "source", "sources"))
}

// shortTime formats t as "5 Nov 08:00" in the location of d.Until, the
// digest's own time.
func shortTime(t time.Time, d core.Digest) string {
	return t.In(d.Until.Location()).Format("2 Jan 15:04")
}

// maxText caps a notification's text in bytes. Telegram refuses messages
// over 4096 UTF-16 units, and UTF-8 never takes fewer bytes than UTF-16 units.
const maxText = 4000

// capText cuts s at a line so that it and tail fit in maxText bytes, then
// adds tail. The first line of s must be shorter than maxText-len(tail).
func capText(s, tail string) string {
	if len(s) <= maxText {
		return s
	}
	return s[:strings.LastIndex(s[:maxText-len(tail)], "\n")] + tail
}

// Clip makes untrusted text safe to show (Sanitize) and cuts it to at most
// n runes, ending in "..." when it had to cut.
func Clip(s string, n int) string { return cut(Sanitize(s), n) }

// cut shortens s to at most n runes, ending in "..." when it had to cut.
func cut(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	if n <= 3 {
		return "..."[:max(n, 0)]
	}
	return strings.TrimRight(string([]rune(s)[:n-3]), " ") + "..."
}

// subjectName is the item's subject name, or its ID when the name is empty,
// cut to 120 characters.
func subjectName(it core.Item) string {
	name := Sanitize(it.SubjectName)
	if name == "" {
		name = Sanitize(it.SubjectID)
	}
	return cut(name, 120)
}

// updateNote says why an alert is sent again: new posts of its feed were
// grouped into it (posts is how many), or else the item's Reason, which
// Item.AlertAgain sets.
func updateNote(it core.Item, posts int) string {
	if posts > 0 {
		return fmt.Sprintf("Update: %d new %s from this feed", posts, plural(posts, "post", "posts"))
	}
	if it.Reason != "" {
		return "Update: " + Clip(it.Reason, 200)
	}
	return ""
}

// safeLink returns link if it is a plain http(s) URL without user info, with
// spaces, non-ASCII bytes, "@", "<" and ">" percent-encoded so the link can
// neither ping anyone nor hide text. Anything else returns "".
func safeLink(link string) string {
	u, err := url.Parse(strings.TrimSpace(link))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return ""
	}
	var b strings.Builder
	for _, c := range []byte(u.String()) {
		if c <= ' ' || c >= 0x7f || c == '@' || c == '<' || c == '>' {
			fmt.Fprintf(&b, "%%%02X", c)
		} else {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// newest is the time used to order digest items: published, else seen.
func newest(it core.Item) time.Time {
	if !it.Published.IsZero() {
		return it.Published
	}
	return it.SeenAt
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}
