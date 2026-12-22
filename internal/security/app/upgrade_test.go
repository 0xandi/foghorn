package app

import (
	"context"
	"database/sql"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/store"
)

// sendLog is a Notifier that notes what it is asked to send.
type sendLog []string

func (l *sendLog) Alert(_ context.Context, it core.Item) error {
	posts, _ := it.SplitReports()
	*l = append(*l, fmt.Sprintf("%d update=%v posts=%d: %s", it.ID, !it.SentAt.IsZero(), len(posts), it.Reason))
	return nil
}

func (l *sendLog) Digest(context.Context, core.Digest) error { return nil }

// rows returns the rows of query, one string each.
func rows(t *testing.T, path, query string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	rs, err := db.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	var out []string
	for rs.Next() {
		var s string
		if err := rs.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rs.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// TestUpgrade opens the databases of older versions with one alert that is
// still due and one that was given up, and polls the unchanged sources twice:
// only the due one goes out, once, and nothing else about any item or
// baseline changes. After that the old items still take updates.
func TestUpgrade(t *testing.T) {
	const due, givenUp = 10, 9
	for _, name := range oldDatabases {
		t.Run(name, func(t *testing.T) {
			last := len(goldenDays) - 1
			day := goldenDays[last]
			c := goldenCLI(t, &day)
			path := restore(t, c, name, fmt.Sprintf(`
				UPDATE items SET sent_at = '' WHERE id IN (%d, %d);
				UPDATE sources SET etag = 'W/"1"', last_modified = 'then' WHERE key = 'kev';`, due, givenUp))

			verdict := "verdict"
			if name == "schema5.sql" {
				verdict = "coalesce((SELECT v.verdict FROM verdicts v WHERE v.item_id = items.id), '')"
			}
			items := func(verdict string) []string {
				return rows(t, path, fmt.Sprintf(`SELECT json_array(id, source_key, tech_id, tech_name, guid, title, url, text, published, keys,
					level, seen_at, alert_at, iif(id = %d, '', sent_at), reason, json(also), %s) FROM items ORDER BY id`, due, verdict))
			}
			const baselines = "SELECT json_array(key, baseline_at, cursor) FROM sources ORDER BY key"
			const seen = "SELECT json_array(source, guid, url, title) FROM seen ORDER BY source, guid"
			beforeItems, beforeBaselines, beforeSeen := items(verdict), rows(t, path, baselines), rows(t, path, seen)
			if !slices.ContainsFunc(beforeItems, func(s string) bool { return strings.Contains(s, `"irrelevant"`) }) ||
				!slices.ContainsFunc(beforeItems, func(s string) bool { return strings.Contains(s, `"drop"`) }) {
				t.Fatal("the dump has no verdict or no dropped item")
			}

			st, err := store.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			var sent sendLog
			now := goldenStart.AddDate(0, 0, last)
			eng := goldenEngine(c, st, &sent, &now)
			eng.Since = time.Time{} // as serve runs
			poll := func(want ...string) {
				t.Helper()
				sent, now = nil, now.Add(30*time.Minute)
				if err := eng.Poll(t.Context()); err != nil {
					t.Fatal(err)
				}
				if !slices.Equal(sent, want) {
					t.Errorf("sent %q, want %q", sent, want)
				}
			}
			poll("10 update=false posts=0: severity CRITICAL")
			poll()

			same := func(what string, got, want []string) {
				t.Helper()
				if !slices.Equal(got, want) {
					t.Errorf("%s changed:\ngot  %s\nwant %s", what, strings.Join(got, "\n     "), strings.Join(want, "\n     "))
				}
			}
			same("items", items("coalesce((SELECT v.verdict FROM verdicts v WHERE v.item_id = items.id), '')"), beforeItems)
			same("baselines", rows(t, path, baselines), beforeBaselines)
			same("seen posts", rows(t, path, seen), beforeSeen)

			// Every item is in the view of what is stored, and all but the
			// dropped one are found by the search of their technology.
			web := goldenWeb(c, st)
			for id := 1; id <= len(beforeItems); id++ {
				for _, view := range []string{"stored", "all"} {
					rec := webRequest(web, "GET", fmt.Sprintf("/results?show=%s&open=%d", view, id), nil)
					want := view == "stored" || id != 2
					if got := strings.Contains(rec.Body.String(), fmt.Sprintf(`id="row-%d"`, id)); rec.Code != http.StatusOK || got != want {
						t.Errorf("show=%s: item %d listed = %v, want %v (status %d)", view, id, got, want, rec.Code)
					}
				}
			}

			// Old items still change: an edit makes a digest item an alert, a
			// new post joins it, and the id of an alert that was given up lands
			// in KEV. v0.2.0 sends exactly these two.
			day = maps.Clone(day)
			day["acme.example/feed.xml"] = rssFeed(
				rssItem("part3", "2100-03-02", "Unauthorized access, part 3", "Security again."),
				rssItem("patch", "2100-02-27", "Security incident fixed in 4.2", "Fixes CVE-2100-1111."),
				rssItem("dashboard", "2100-02-26", "New dashboard", "It is blue. Update: it had a security hole."),
			)
			day[goldenKEV] = strings.Replace(day[goldenKEV], `"vulnerabilities":[`,
				`"vulnerabilities":[{"cveID":"MAL-2100-1","vendorProject":"Other","product":"Kit","vulnerabilityName":"Kit","dateAdded":"2100-03-02"},`, 1)
			poll(`4 update=false posts=1: edited post: title says "security incident"`, "9 update=false posts=0: now actively exploited (CISA KEV)")
			poll()
		})
	}
}
