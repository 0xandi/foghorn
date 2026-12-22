package security

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
)

const day = 24 * time.Hour

// linked is rss with a <link> for each post named in links (guid -> URL).
func linked(links map[string]string, posts ...post) string {
	body := rss(posts...)
	for guid, link := range links {
		body = strings.Replace(body, "<guid>"+guid+"</guid>", "<guid>"+guid+"</guid><link>"+link+"</link>", 1)
	}
	return body
}

// byGUID returns every stored item by GUID.
func (ev *env) byGUID(t *testing.T) map[string]core.Item {
	t.Helper()
	out := map[string]core.Item{}
	for _, it := range ev.items(t) {
		out[it.GUID] = it
	}
	return out
}

// A blog that moves platforms gives every post a new id. Posts recorded at
// the first poll come back too, and a post without a date is never capped.
func TestFloodGuard(t *testing.T) {
	ev := newEnv(t)
	tech := ev.feedTech("/blog.xml", "security", "breach")
	key := tech.Sources[0].Key("acme")
	ev.techs = []Technology{tech}
	links := map[string]string{
		"old": "https://acme.example/old", "fresh": "https://acme.example/fresh", "undated": "https://acme.example/undated",
		"new-old": "https://acme.example/old", "new-fresh": "https://acme.example/fresh", "new-undated": "https://acme.example/undated",
		"new-pricing": "https://acme.example/pricing", "new-archive": "https://acme.example/archive",
	}
	old := post{"old", "Data breach at Acme", "", t0.Add(-30 * day)}
	undated := post{"undated", "Security incident at Acme", "", time.Time{}}
	ev.web.setFeed("/blog.xml", linked(links, undated, old))
	ev.poll(t, t0)

	fresh := post{"fresh", "Security update", "", t0.Add(time.Hour)}
	ev.web.setFeed("/blog.xml", linked(links, fresh, undated, old))
	ev.poll(t, t0.Add(2*time.Hour))
	if items := ev.items(t); len(items) != 1 || items[0].GUID != "fresh" {
		t.Fatalf("items = %+v, want the fresh post", items)
	}

	ev.web.setFeed("/blog.xml", linked(links,
		post{"new-fresh", "Security update", "", t0.Add(time.Hour)},
		post{"new-undated", "Security incident at Acme", "", time.Time{}},
		post{"new-old", "Data breach at Acme", "", t0.Add(-30 * day)},
		post{"new-archive", "Data breach at Acme in 2025", "", t0.Add(-30 * day)},
		post{"new-pricing", "New pricing", "", t0.Add(-20 * day)},
	))
	ev.poll(t, t0.Add(3*time.Hour))
	items := ev.byGUID(t)
	if len(items) != 3 {
		t.Fatalf("stored %d items, want fresh, new-archive and new-pricing: %v", len(items), items)
	}
	for _, guid := range []string{"new-fresh", "new-undated", "new-old"} {
		if _, ok := items[guid]; ok {
			t.Errorf("%s: a post seen under its old id was stored again", guid)
		}
		if seen, err := ev.Store.Seen(key, guid); err != nil || !seen {
			t.Errorf("%s: skipped post not marked seen: %v, %v", guid, seen, err)
		}
	}
	if it := items["new-archive"]; it.Level != core.LevelDigest || it.Reason != `old post, published 5 Oct 2026 (title says "data breach")` {
		t.Errorf("old post: level %s, reason %q", it.Level, it.Reason)
	}
	if it := items["new-pricing"]; it.Level != core.LevelDrop || it.Reason != "none of the feed's match words" {
		t.Errorf("old drop: level %s, reason %q", it.Level, it.Reason)
	}
	if len(ev.notifier.alerts) != 0 {
		t.Errorf("old posts sent alerts: %+v", ev.notifier.alerts)
	}
}

// An old post capped at digest stays capped when its text changes, for
// example a comment count in its summary.
func TestEditedOldPostStaysCapped(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{ev.feedTech("/blog.xml", "breach")}
	ev.web.setFeed("/blog.xml", rss())
	ev.poll(t, t0)
	old := post{"moved", "Data breach at Acme", "Summary.", t0.Add(-60 * day)}
	ev.web.setFeed("/blog.xml", rss(old))
	ev.poll(t, t0.Add(30*time.Minute))
	old.text = "Summary. (3 comments)"
	ev.web.setFeed("/blog.xml", rss(old))
	ev.poll(t, t0.Add(time.Hour))

	items := ev.items(t)
	if len(items) != 1 || items[0].Level != core.LevelDigest || !strings.HasPrefix(items[0].Reason, "old post, published ") {
		t.Errorf("items = %+v, want the old post still capped at digest", items)
	}
	if len(ev.notifier.alerts) != 0 {
		t.Errorf("an edit of an old post sent alerts: %+v", ev.notifier.alerts)
	}
}

// Posts that share a link (a status or changelog page) are different posts
// when their titles differ.
func TestFloodGuardSharedLink(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{ev.feedTech("/status.xml", "security", "breach")}
	links := map[string]string{"1": "https://acme.example/status", "2": "https://acme.example/status"}
	ev.web.setFeed("/status.xml", rss())
	ev.poll(t, t0)
	maintenance := post{"1", "Scheduled maintenance", "", t0.Add(time.Minute)}
	ev.web.setFeed("/status.xml", linked(links, maintenance))
	ev.poll(t, t0.Add(30*time.Minute))
	ev.web.setFeed("/status.xml", linked(links, post{"2", "Data breach at Acme: tokens leaked", "", t0.Add(40 * time.Minute)}, maintenance))
	ev.poll(t, t0.Add(time.Hour))

	items := ev.byGUID(t)
	if it := items["2"]; it.Level != core.LevelAlert || len(items) != 2 {
		t.Fatalf("items = %+v, want the breach post as an alert of its own", items)
	}
	if len(ev.notifier.alerts) != 1 || ev.notifier.alerts[0].item.GUID != "2" {
		t.Errorf("alerts = %+v, want the breach post", ev.notifier.alerts)
	}
}

// The first poll of a source, the one --since replays, is exempt.
func TestFloodGuardSparesFirstPoll(t *testing.T) {
	ev := newEnv(t)
	ev.techs = []Technology{ev.feedTech("/blog.xml")}
	ev.Since = t0.Add(-30 * day)
	links := map[string]string{"1": "https://acme.example/breach", "2": "https://acme.example/breach"}
	ev.web.setFeed("/blog.xml", linked(links,
		post{"2", "Data breach at Acme: update", "", t0.Add(-19 * day)},
		post{"1", "Data breach at Acme", "", t0.Add(-20 * day)},
	))
	ev.poll(t, t0)
	items := ev.byGUID(t)
	if len(items) != 1 || items["1"].Level != core.LevelAlert || items["1"].Reason != `title says "data breach"` ||
		len(items["1"].Also) != 1 || items["1"].Also[0].Title != "Data breach at Acme: update" {
		t.Fatalf("items = %+v, want the first post as an alert with the second grouped into it", items)
	}
	if len(ev.notifier.alerts) != 1 {
		t.Errorf("sent %d alerts, want 1", len(ev.notifier.alerts))
	}
}

// writeEntries makes the file an exec source cats.
func writeEntries(t *testing.T, path string, entries ...core.Entry) {
	t.Helper()
	type item struct {
		core.Entry
		Severity string `json:"severity"`
	}
	items := []item{}
	for _, en := range entries {
		items = append(items, item{en, FieldsOf(en).Severity})
	}
	data, err := json.Marshal(items)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// An exec item that says alert is sent at once, however old.
func TestExecLevelNotCapped(t *testing.T) {
	ev := newEnv(t)
	out := filepath.Join(t.TempDir(), "entries.json")
	ev.techs = []Technology{{ID: "acme", Name: "Acme", Sources: []core.Source{{Type: "exec", Command: []string{"cat", out}}}}}
	writeEntries(t, out)
	ev.poll(t, t0)
	writeEntries(t, out, core.Entry{GUID: "1", Title: "vm2 sandbox escape", Keys: []string{"CVE-2026-1111"},
		Published: t0.Add(-90 * day), SourceLevel: core.LevelAlert})
	ev.poll(t, t0.Add(30*time.Minute))
	if items := ev.items(t); len(items) != 1 || items[0].Level != core.LevelAlert || len(ev.notifier.alerts) != 1 {
		t.Errorf("items = %+v, alerts = %d; want one alert, sent", items, len(ev.notifier.alerts))
	}
}

// Alert-level entries with vulnerability keys are not grouped into another
// item: each keeps its keys, so KEV can escalate it and other sources merge
// into it.
func TestKeyedEntriesNotGrouped(t *testing.T) {
	ev := newEnv(t)
	out := filepath.Join(t.TempDir(), "entries.json")
	ev.techs = []Technology{{ID: "acme", Name: "Acme", Sources: []core.Source{{Type: "exec", Command: []string{"cat", out}}}}}
	writeEntries(t, out)
	ev.poll(t, t0)
	one := core.Entry{GUID: "1", Title: "Advisory one", Keys: []string{"CVE-2026-1111"}, Extra: extra(Fields{Severity: "HIGH"}), SourceLevel: core.LevelAlert}
	writeEntries(t, out, one)
	ev.poll(t, t0.Add(30*time.Minute))
	two := core.Entry{GUID: "2", Title: "RCE in parser", Keys: []string{"CVE-2026-2222"}, Extra: extra(Fields{Severity: "CRITICAL"}), SourceLevel: core.LevelAlert}
	writeEntries(t, out, one, two)
	ev.poll(t, t0.Add(time.Hour))

	items := ev.byGUID(t)
	if len(items) != 2 || items["1"].Also != nil || FieldsOf(items["2"].Entry).Severity != "CRITICAL" {
		t.Fatalf("items = %+v, want two items, none grouped", items)
	}
	if got, err := ev.Store.ItemsWithKey("CVE-2026-2222"); err != nil || len(got) != 1 || got[0].GUID != "2" {
		t.Errorf("ItemsWithKey = %+v, %v", got, err)
	}
	if len(ev.notifier.alerts) != 2 || ev.notifier.alerts[1].update {
		t.Errorf("alerts = %+v, want two first alerts", ev.notifier.alerts)
	}
}
