package web

import (
	"cmp"
	"html/template"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/0xandi/foghorn/kit/core"
	"github.com/0xandi/foghorn/kit/engine"
)

// dashView is the Dashboard.
type dashView struct {
	View
	Headline string
	Failing  []dashFailure
	Range    string // "21 Dec to 31 Jan"
	Shift    int    // weeks the calendar is moved by
	Earlier  int    // Shift of the left arrow
	Later    int    // Shift of the right arrow
	Days     []dashDay
	Day      string // the chosen day, YYYY-MM-DD, or ""
	List     string // "Closing next" or "Closing on 30 Dec"
	Next     []dashRow
	Fresh    []dashRow
	LastRead string // "Last read Today, 16:37." or "No source has been read yet."
	Totals   []dashTotal
}

// dashFailure is a source that cannot be read.
type dashFailure struct {
	Name, Kind string // Kind: "auth", "robots" or ""
	Since      string // "18 December" or "it was added"
}

// dashDay is a day of the calendar.
type dashDay struct {
	Num   int    // day of the month
	Date  string // YYYY-MM-DD, for the button's id, so the focus stays on it
	Value string // YYYY-MM-DD, or "" when it is the chosen day (a second press goes back)
	Today bool
	Soon  bool // 0 to 7 days ahead
	On    bool // the chosen day
	Label string
	Favs  []bool // one dot per deadline, at most dashDots: a favourite or not
}

// dashDots is how many dots fit under a day; the label has the number.
const dashDots = 3

// dashRow is an item of a list on the Dashboard with the hit to mark in its
// title.
type dashRow struct {
	core.Item
	Hit core.Hit
}

// dashTotal is a line of "The last 30 days".
type dashTotal struct {
	N     int
	Label string
	Width string // "100%", "8.6%" or "0"
}

// dashboard renders GET /: the headline, the calendar of deadlines and what
// closes next (only with a deadline fact), what is new and the last 30 days.
func (s *Server) dashboard(w http.ResponseWriter, r *http.Request) {
	if to := s.oldInbox(r.URL.Query()); to != "" {
		http.Redirect(w, r, to, http.StatusFound)
		return
	}
	f := s.Flavour
	now := s.now()
	loc := f.Loc()
	today := engine.Today(now, loc)
	v := &dashView{View: View{Page: "dashboard", Title: "Dashboard"}}
	fail := func(err error) {
		if err != nil && v.Err == "" {
			v.Err = err.Error()
		}
	}
	v.Shift, _ = strconv.Atoi(Last(r, "shift"))
	v.Earlier, v.Later = v.Shift-4, v.Shift+4
	var day time.Time
	if d, err := time.Parse("2006-01-02", Last(r, "day")); err == nil {
		day = d
	}

	base, _, err := s.rBase(now)
	fail(err)
	fresh := base
	fresh.Since = now.Add(-24 * time.Hour)
	var items []core.Item
	favs := map[int64]bool{}
	if f.Deadline != "" {
		fl := base
		fl.Order = "closing"
		items, err = s.Store.Items(fl)
		fail(err)
		fl.SearchID, fl.Favourite = 0, true
		fav, err := s.Store.Items(fl)
		fail(err)
		for _, it := range fav {
			favs[it.ID] = true
		}
		v.Headline = cmp.Or(s.dashHeadline(fav, items, now), "Nothing "+dashWord(f.Closes, "closes")+" this week")
	} else {
		n, err := s.Store.Count(fresh)
		fail(err)
		v.Headline = "Nothing new since yesterday"
		if n > 0 {
			v.Headline = strconv.Itoa(n) + " new since yesterday"
		}
	}
	v.Failing = s.dashFailures(fail)

	// The calendar: six weeks from the Monday of this week, moved by shift.
	start := today.AddDate(0, 0, -int((today.Weekday()+6)%7)+7*v.Shift)
	end := start.AddDate(0, 0, 41)
	v.Range = start.Format("2 Jan") + " to " + end.Format("2 Jan")
	byDay := map[time.Time][]core.Item{}
	for _, it := range items {
		if d, ok := f.DeadlineOf(it); ok && !d.Open && !d.At.IsZero() {
			y, m, dd := d.Day(loc)
			key := time.Date(y, m, dd, 0, 0, 0, 0, time.UTC)
			byDay[key] = append(byDay[key], it)
		}
	}
	closing := dashWord(f.Closing, "closing")
	for i := range 42 {
		d := start.AddDate(0, 0, i)
		ahead := int(d.Sub(today).Hours() / 24)
		dd := dashDay{Num: d.Day(), Date: d.Format("2006-01-02"), Value: d.Format("2006-01-02"), Today: ahead == 0, Soon: ahead >= 0 && ahead <= 7, On: d.Equal(day)}
		fav := false
		for _, it := range byDay[d] {
			if favs[it.ID] {
				fav, dd.Favs = true, slices.Insert(dd.Favs, 0, true) // first, so it is always seen
			} else {
				dd.Favs = append(dd.Favs, false)
			}
		}
		dd.Favs = dd.Favs[:min(len(dd.Favs), dashDots)]
		if dd.On {
			dd.Value = ""
		}
		dd.Label = d.Format("2 Jan") + ", " + strconv.Itoa(len(byDay[d])) + " " + closing
		if fav {
			dd.Label += ", with a favourite"
		}
		v.Days = append(v.Days, dd)
	}

	// Closing next, or what closes on the chosen day.
	v.List = upperFirst(closing) + " next"
	var next []core.Item
	if !day.IsZero() {
		v.Day = day.Format("2006-01-02")
		v.List = upperFirst(closing) + " on " + day.Format("2 Jan")
		next = byDay[day]
	} else {
		for _, it := range items {
			if d, ok := f.DeadlineOf(it); ok && !d.Open && !d.At.IsZero() && len(next) < 4 {
				next = append(next, it)
			}
		}
	}
	v.Next, err = s.dashRows(next)
	fail(err)

	// New since yesterday.
	fresh.Limit = 6
	if items, err := s.Store.Items(fresh); err != nil {
		fail(err)
	} else {
		v.Fresh, err = s.dashRows(items)
		fail(err)
	}
	if len(v.Fresh) == 0 {
		v.LastRead = s.dashLastRead(now, loc, fail)
	}

	t, err := s.Store.Totals(now.Add(-30 * 24 * time.Hour))
	fail(err)
	for _, l := range []struct {
		n     int
		label string
	}{
		{t.Delivered, "delivered by your sources"},
		{t.Matched, "matched a search"},
		{t.AtOnce, "sent to you at once"},
		{t.Judged, "judged by you, collected for the later filter"},
	} {
		v.Totals = append(v.Totals, dashTotal{N: l.n, Label: l.label, Width: dashWidth(l.n, t.Delivered)})
	}
	s.Render(w, r, http.StatusOK, v)
}

// dashWord is a flavour's word, or def when it has none.
func dashWord(word, def string) string {
	if word == "" {
		return def
	}
	return word
}

// dashHeadline names the most urgent thing: the open favourite that closes
// next within 7 days, else how many items close in the next 7 days; ""
// when nothing does. favs and items are in deadline order.
func (s *Server) dashHeadline(favs, items []core.Item, now time.Time) string {
	f := s.Flavour
	loc := f.Loc()
	left := func(it core.Item) int {
		d, ok := f.DeadlineOf(it)
		if !ok || d.Open || d.At.IsZero() {
			return -1
		}
		return core.DaysLeft(d, now, loc)
	}
	closes := dashWord(f.Closes, "closes")
	for _, it := range favs {
		switch n := left(it); {
		case n == 0:
			return "A favourite " + closes + " today"
		case n == 1:
			return "A favourite " + closes + " tomorrow"
		case n > 1 && n <= 7:
			return "A favourite " + closes + " in " + strconv.Itoa(n) + " days"
		}
	}
	n := 0
	for _, it := range items {
		if d := left(it); d >= 0 && d <= 7 {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n) + " " + dashWord(f.Closing, "closing") + " in the next 7 days"
}

// dashFailures lists the sources that fail and are not paused, in the order
// Describe gives them.
func (s *Server) dashFailures(fail func(error)) []dashFailure {
	states, err := s.Store.SourceStates()
	if err != nil {
		fail(err)
		return nil
	}
	byKey := map[string]core.SourceState{}
	var keys []string
	for _, st := range states {
		byKey[st.Key] = st
		keys = append(keys, st.Key)
	}
	names := s.rSourceNames()
	if s.Describe != nil {
		infos, err := s.Describe()
		if err != nil {
			fail(err)
			return nil
		}
		keys = keys[:0]
		for _, in := range infos {
			keys = append(keys, in.Key)
		}
	}
	var out []dashFailure
	for _, key := range keys {
		st, ok := byKey[key]
		if !ok || st.Failures == 0 || st.Paused {
			continue
		}
		since := "it was added"
		if !st.LastSuccess.IsZero() {
			since = core.DateDay(core.Date{At: st.LastSuccess, Time: true}, s.Flavour.Loc())
		}
		out = append(out, dashFailure{Name: names(key), Kind: st.ErrorKind, Since: since})
	}
	return out
}

// dashLastRead says when a source was last read.
func (s *Server) dashLastRead(now time.Time, loc *time.Location, fail func(error)) string {
	states, err := s.Store.SourceStates()
	if err != nil {
		fail(err)
		return ""
	}
	var last time.Time
	for _, st := range states {
		if st.LastSuccess.After(last) {
			last = st.LastSuccess
		}
	}
	if last.IsZero() {
		return "No source has been read yet."
	}
	return "Last read " + core.Relative(last, now, loc) + "."
}

// dashRows adds to items the hit to mark in their titles.
func (s *Server) dashRows(items []core.Item) ([]dashRow, error) {
	if len(items) == 0 {
		return nil, nil
	}
	ids := make([]int64, len(items))
	for i, it := range items {
		ids[i] = it.ID
	}
	matches, err := s.Store.MatchesOf(ids)
	if err != nil {
		return nil, err
	}
	out := make([]dashRow, len(items))
	for i, it := range items {
		it.Matches = matches[it.ID]
		out[i] = dashRow{Item: it, Hit: rHit(it.Matches, 0)}
	}
	return out, nil
}

// dashWidth is the width of a bar: n of all, in percent with at most one
// decimal ("8.6%", "100%"), or "0".
func dashWidth(n, all int) string {
	if all == 0 || n == 0 {
		return "0"
	}
	return strconv.FormatFloat(float64(int(float64(n)*1000/float64(all)+0.5))/10, 'f', -1, 64) + "%"
}

// dashFuncs are the template funcs of the dashboard; keys start with "dash"
// and a capital.
func (s *Server) dashFuncs() template.FuncMap { return nil }
