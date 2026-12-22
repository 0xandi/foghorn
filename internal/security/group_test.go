package security

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

// oct21 is the day of Railway's incident, 00:00 UTC.
var oct21 = time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC)

// railway returns the Railway blog around its 21 Oct 2026 incident, oldest
// first, and a link on the fake web for each post: 17 incident posts in 3
// days, a digest and a dropped post in between, and one more alert-level
// post exactly 48 h after the first poll that saw the incident.
func (ev *env) railway() ([]post, map[string]string) {
	at := func(d time.Duration) time.Time { return oct21.Add(d) }
	posts := []post{{"disclosure", "Security Disclosure: Wednesday October 21st", "", at(20*time.Hour + 44*time.Minute)}}
	for i := range 13 { // 00:43 to 00:47 on day 2
		posts = append(posts, post{fmt.Sprintf("rec-%d", i+1), fmt.Sprintf("Security Disclosure Recommendation: step %d", i+1),
			"", at(24*time.Hour + 43*time.Minute + time.Duration(i)*20*time.Second)})
	}
	posts = append(posts,
		post{"advisory", "Security advisory for the CLI", "", at(34 * time.Hour)},
		post{"region", "New region: Tokyo", "", at(36 * time.Hour)},
		post{"preliminary", "Preliminary Report: Oct 21st Security Incident", "", at(47*time.Hour + 31*time.Minute)},
		post{"rec-14", "Security Disclosure Recommendation: step 14", "", at(64*time.Hour + 30*time.Minute)},
		post{"rec-15", "Security Disclosure Recommendation: step 15", "", at(64*time.Hour + 30*time.Minute)},
		post{"later", "Security incident: dashboard access", "", at(68*time.Hour + 45*time.Minute)},
	)
	links := map[string]string{}
	for _, p := range posts {
		links[p.guid] = ev.base + "/p/" + p.guid
	}
	return posts, links
}

// feedAt is the blog as it was at time at: the posts published by then,
// newest first. posts are oldest first.
func feedAt(links map[string]string, posts []post, at time.Time) string {
	var out []post
	for _, p := range slices.Backward(posts) {
		if !p.published.After(at) {
			out = append(out, p)
		}
	}
	return linked(links, out...)
}

// newPosts returns the titles of the item's grouped posts seen since its
// last alert went out: the ones its alert announces.
func newPosts(it core.Item) []string {
	var titles []string
	posts, _ := it.SplitReports()
	for _, r := range posts {
		if r.SeenAt.After(it.SentAt) {
			titles = append(titles, r.Title)
		}
	}
	return titles
}

// Railway's incident, polled every 30 minutes: one alert, then one update
// per poll that brought new posts, and a new item 48 h after the first.
func TestGroupFeedPosts(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{ev.feedTech("/railway.xml", "security")}
	posts, links := ev.railway()
	start, end := oct21.Add(20*time.Hour), oct21.Add(84*time.Hour)
	for at := start; !at.After(end); at = at.Add(30 * time.Minute) {
		ev.web.setFeed("/railway.xml", feedAt(links, posts, at))
		ev.poll(t, at)
	}

	want := []struct {
		at     time.Duration // after oct21
		guid   string
		update bool
		posts  int
	}{
		{21 * time.Hour, "disclosure", false, 0},
		{25 * time.Hour, "disclosure", true, 13},
		{48 * time.Hour, "disclosure", true, 1},
		{64*time.Hour + 30*time.Minute, "disclosure", true, 2},
		{69 * time.Hour, "later", false, 0}, // 48 h after the first item was seen
	}
	if len(ev.notifier.alerts) != len(want) {
		t.Fatalf("sent %d alerts, want %d: %+v", len(ev.notifier.alerts), len(want), ev.notifier.alerts)
	}
	for i, w := range want {
		a := ev.notifier.alerts[i]
		if a.item.GUID != w.guid || a.update != w.update || !a.item.AlertAt.Equal(oct21.Add(w.at)) || len(newPosts(a.item)) != w.posts {
			t.Errorf("alert %d: %s, update %v, at %s, new posts %q; want %s, %v, %s, %d", i, a.item.GUID, a.update,
				a.item.AlertAt.Format(time.DateTime), newPosts(a.item), w.guid, w.update, oct21.Add(w.at).Format(time.DateTime), w.posts)
		}
	}
	card := Format.Alert(ev.notifier.alerts[1].item)
	if !strings.Contains(card, "\nUpdate: 13 new posts from this feed\n") || strings.Count(card, "\n- Security Disclosure Recommendation: step") != 13 {
		t.Errorf("update card:\n%s", card)
	}
	if got := newPosts(ev.notifier.alerts[2].item); !slices.Equal(got, []string{"Preliminary Report: Oct 21st Security Incident"}) {
		t.Errorf("second update lists %q", got)
	}

	items := ev.byGUID(t)
	if len(items) != 4 {
		t.Fatalf("stored %d items, want the incident, the later alert, the digest and the dropped post: %+v", len(items), items)
	}
	incident := items["disclosure"]
	if p, others := incident.SplitReports(); len(p) != 16 || others != nil || incident.Level != core.LevelAlert ||
		incident.Reason != `title says "security disclosure"` || !incident.SeenAt.Equal(oct21.Add(21*time.Hour)) {
		t.Errorf("incident item: %d posts, %d other reports, level %s, reason %q, seen %s", len(p), len(others), incident.Level, incident.Reason, incident.SeenAt)
	}
	if items["advisory"].Level != core.LevelDigest || items["region"].Level != core.LevelDrop || items["later"].Also != nil {
		t.Errorf("digest %+v, drop %+v, later %+v", items["advisory"], items["region"], items["later"])
	}

	// Edits of a grouped post change nothing; the blog moving platforms
	// (new ids, same links) brings no post back.
	posts[3].title = "Security Disclosure Recommendation: step 3 (edited)"
	ev.web.setFeed("/railway.xml", feedAt(links, posts, end))
	ev.poll(t, end.Add(30*time.Minute))
	for i := range posts {
		links["moved-"+posts[i].guid] = links[posts[i].guid]
		posts[i].guid = "moved-" + posts[i].guid
	}
	ev.web.setFeed("/railway.xml", feedAt(links, posts, end))
	ev.poll(t, end.Add(time.Hour))
	if n := len(ev.items(t)); n != 4 || len(ev.notifier.alerts) != len(want) {
		t.Errorf("after an edit and new ids: %d items, %d alerts; want 4, %d", n, len(ev.notifier.alerts), len(want))
	}
}

// A replay is one poll: every alert-level post since --since joins the
// first one, and the alert goes out once, listing them.
func TestGroupReplay(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{ev.feedTech("/railway.xml", "security")}
	ev.Since = time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	posts, links := ev.railway()
	ev.web.setFeed("/railway.xml", feedAt(links, posts, oct21.Add(84*time.Hour)))
	ev.poll(t, time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC))

	if len(ev.notifier.alerts) != 1 || ev.notifier.alerts[0].update || ev.notifier.alerts[0].item.GUID != "disclosure" {
		t.Fatalf("alerts = %+v, want one first alert", ev.notifier.alerts)
	}
	it := ev.notifier.alerts[0].item
	if n := len(newPosts(it)); n != 17 {
		t.Errorf("alert lists %d posts, want 17 (the later post too: one poll sees them all at once)", n)
	}
	if card := Format.Alert(it); !strings.Contains(card, "\n17 more posts from this feed:\n- Security Disclosure Recommendation: step 1  ") {
		t.Errorf("card:\n%s", card)
	}
}

// Posts of another source, or that are not alerts, are not grouped; an
// edited post raised to alert stays an item of its own.
func TestGroupOnlyAlertsOfOneSource(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{{ID: "acme", Name: "Acme", Sources: []core.Source{
		{Type: "rss", URL: ev.base + "/blog.xml"},
		{Type: "rss", URL: ev.base + "/status.xml"},
	}}}
	ev.web.setFeed("/blog.xml", rss())
	ev.web.setFeed("/status.xml", rss())
	ev.poll(t, t0)

	breach := post{"breach", "Data breach at Acme", "", t0.Add(time.Minute)}
	ev.web.setFeed("/blog.xml", rss(breach))
	ev.poll(t, t0.Add(30*time.Minute))
	notes := post{"notes", "Investigating errors", "", t0.Add(40 * time.Minute)}
	ev.web.setFeed("/blog.xml", rss(notes, breach))
	ev.web.setFeed("/status.xml", rss(post{"status", "Security incident", "", t0.Add(40 * time.Minute)}))
	ev.poll(t, t0.Add(time.Hour))

	notes.title = "Investigating unauthorized access"
	ev.web.setFeed("/blog.xml", rss(notes, breach))
	ev.poll(t, t0.Add(90*time.Minute))

	items := ev.byGUID(t)
	if len(items) != 3 || items["breach"].Also != nil || items["notes"].Level != core.LevelAlert {
		t.Fatalf("items = %+v, want three items, none grouped", items)
	}
	if len(ev.notifier.alerts) != 3 {
		t.Errorf("sent %d alerts, want 3: %+v", len(ev.notifier.alerts), ev.notifier.alerts)
	}
}

// A post whose update could not be sent is listed again with the next
// grouped post, so no post is lost while a channel is down.
func TestGroupUnsentUpdate(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{ev.feedTech("/blog.xml", "security")}
	ev.web.setFeed("/blog.xml", rss())
	ev.poll(t, t0)
	a := post{"a", "Security incident at Acme", "", t0.Add(time.Minute)}
	ev.web.setFeed("/blog.xml", rss(a))
	ev.poll(t, t0.Add(30*time.Minute))

	b := post{"b", "Security incident at Acme: update B", "", t0.Add(40 * time.Minute)}
	ev.web.setFeed("/blog.xml", rss(b, a))
	ev.notifier.fail = true
	ev.poll(t, t0.Add(time.Hour))
	c := post{"c", "Security incident at Acme: update C", "", t0.Add(70 * time.Minute)}
	ev.web.setFeed("/blog.xml", rss(c, b, a))
	ev.notifier.fail = false
	ev.poll(t, t0.Add(90*time.Minute))

	if len(ev.notifier.alerts) != 2 {
		t.Fatalf("sent %d alerts, want the first and one update: %+v", len(ev.notifier.alerts), ev.notifier.alerts)
	}
	update := ev.notifier.alerts[1]
	want := []string{b.title, c.title}
	if got := newPosts(update.item); !update.update || !slices.Equal(got, want) {
		t.Errorf("update %v lists %q, want %q", update.update, got, want)
	}
	if card := Format.Alert(update.item); !strings.Contains(card, "\nUpdate: 2 new posts from this feed\n") {
		t.Errorf("card:\n%s", card)
	}
}

// An alert that could not be sent is still a first alert when a post joins
// it: the card lists the post and is not labelled an update.
func TestGroupIntoUnsentAlert(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{ev.feedTech("/blog.xml", "security")}
	ev.web.setFeed("/blog.xml", rss())
	ev.poll(t, t0)
	a := post{"a", "Security incident at Acme", "", t0.Add(time.Minute)}
	ev.web.setFeed("/blog.xml", rss(a))
	ev.notifier.fail = true
	ev.poll(t, t0.Add(30*time.Minute))

	b := post{"b", "Security incident at Acme: update B", "", t0.Add(40 * time.Minute)}
	ev.web.setFeed("/blog.xml", rss(b, a))
	ev.notifier.fail = false
	ev.poll(t, t0.Add(time.Hour))

	if len(ev.notifier.alerts) != 1 {
		t.Fatalf("sent %d alerts, want one: %+v", len(ev.notifier.alerts), ev.notifier.alerts)
	}
	first := ev.notifier.alerts[0]
	if got := newPosts(first.item); first.update || !slices.Equal(got, []string{b.title}) {
		t.Errorf("update %v, lists %q; want a first alert listing %q", first.update, got, b.title)
	}
	if card := Format.Alert(first.item); !strings.HasPrefix(card, "[ALERT] ") || !strings.Contains(card, "\n1 more post from this feed:\n") {
		t.Errorf("card:\n%s", card)
	}
}

// A post grouped into an exec item whose update could not be sent is
// listed by the update sent when the item's CVE lands in KEV.
func TestKEVUpdateListsUnsentPosts(t *testing.T) {
	ev := newEnv(t)
	out := filepath.Join(t.TempDir(), "entries.json")
	ev.techs = []Technology{{ID: "acme", Name: "Acme", Sources: []core.Source{{Type: "exec", Command: []string{"cat", out}}}}}
	writeEntries(t, out)
	ev.poll(t, t0)
	x := core.Entry{GUID: "x", Title: "Acme gateway flaw", Keys: []string{"CVE-2026-5555"}, SourceLevel: core.LevelAlert}
	writeEntries(t, out, x)
	ev.poll(t, t0.Add(30*time.Minute))

	p := core.Entry{GUID: "p", Title: "Security incident at Acme", SourceLevel: core.LevelAlert}
	writeEntries(t, out, p, x)
	ev.notifier.fail = true
	ev.poll(t, t0.Add(time.Hour))
	ev.notifier.fail = false
	ev.web.addKEV(kevVuln{CVEID: "CVE-2026-5555", Vendor: "Acme", Product: "Gateway", DateAdded: "2026-11-04"})
	ev.poll(t, t0.Add(90*time.Minute))

	if len(ev.notifier.alerts) != 2 {
		t.Fatalf("sent %d alerts, want the first and the KEV update: %+v", len(ev.notifier.alerts), ev.notifier.alerts)
	}
	update := ev.notifier.alerts[1]
	if got := newPosts(update.item); !update.update || !FieldsOf(update.item.Entry).KEV || !slices.Equal(got, []string{p.Title}) {
		t.Errorf("KEV update %v, kev %v, lists %q; want %q", update.update, FieldsOf(update.item.Entry).KEV, got, p.Title)
	}
}
