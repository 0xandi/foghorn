package core

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// roundHalfUp rounds x to the nearest whole number, halves up.
func roundHalfUp(x float64) float64 { return math.Floor(x + 0.5) }

// MoneyShort gives an amount as a short number and its currency: below 1,000
// as is ("950"), below a million in thousands ("222k"), else in millions
// with one decimal ("2.4M"). The unit is chosen after rounding, so 999,600
// reads "1.0M" and 999.6 reads "1k".
func MoneyShort(m Money) (num, cur string) {
	switch n := roundHalfUp(m.Amount); {
	case n < 1000:
		return strconv.FormatFloat(n, 'f', 0, 64), m.Currency
	}
	if k := roundHalfUp(m.Amount / 1000); k < 1000 {
		return strconv.FormatFloat(k, 'f', 0, 64) + "k", m.Currency
	}
	return strconv.FormatFloat(roundHalfUp(m.Amount/1e5)/10, 'f', 1, 64) + "M", m.Currency
}

// MoneyFull gives an amount in whole units with thousands separators:
// "2,421,189 EUR", or "Up to 80,000 EUR".
func MoneyFull(m Money) string {
	s := strings.TrimSpace(thousands(int64(roundHalfUp(m.Amount))) + " " + m.Currency)
	if m.Max {
		return "Up to " + s
	}
	return s
}

// thousands writes n with a comma every three digits.
func thousands(n int64) string {
	s := strconv.FormatInt(n, 10)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	var b strings.Builder
	for i, r := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	if neg {
		return "-" + b.String()
	}
	return b.String()
}

// dayOf returns the calendar day of d (see Date.Day) at 00:00 UTC.
func dayOf(d Date, loc *time.Location) time.Time {
	y, m, day := d.Day(loc)
	return time.Date(y, m, day, 0, 0, 0, 0, time.UTC)
}

// DateFull gives "Mon 18 January, 12:00", for a date only "Mon 18
// January", and for an open date "No deadline".
func DateFull(d Date, loc *time.Location) string {
	switch {
	case d.Open:
		return "No deadline"
	case d.Time:
		return d.At.In(loc).Format("Mon 2 January, 15:04")
	}
	return d.At.UTC().Format("Mon 2 January")
}

// DateShort gives "18 Jan", or "no deadline" for an open date.
func DateShort(d Date, loc *time.Location) string {
	if d.Open {
		return "no deadline"
	}
	return dayOf(d, loc).Format("2 Jan")
}

// DateDay gives "18 January", as the lines that compare sources say it.
func DateDay(d Date, loc *time.Location) string {
	if d.Open {
		return "no deadline"
	}
	return dayOf(d, loc).Format("2 January")
}

// DaysLeft counts the calendar days from today in loc to the day of d;
// negative for days past.
func DaysLeft(d Date, now time.Time, loc *time.Location) int {
	y, m, day := now.In(loc).Date()
	today := time.Date(y, m, day, 0, 0, 0, 0, time.UTC)
	return int(math.Round(dayOf(d, loc).Sub(today).Hours() / 24))
}

// MonthText gives "Mar 2027" for "2027-03", "Any time" for "any", and
// anything else as it is.
func MonthText(s string) string {
	if s == "any" {
		return "Any time"
	}
	t, err := time.Parse("2006-01", s)
	if err != nil {
		return s
	}
	return t.Format("Jan 2006")
}

// MonthsText gives "24 months", "1 month" or "Up to 36 months".
func MonthsText(m Months) string {
	s := Count(m.N, "month", "months")
	if m.Max {
		return "Up to " + s
	}
	return s
}

// PlaceName gives the English short name of an ISO 3166-1 alpha-3 code, or
// the code itself when it is unknown.
func PlaceName(code string) string {
	if name, ok := placeNames[strings.ToUpper(code)]; ok {
		return name
	}
	return code
}

// Relative gives a time near now as "Today, 16:37", "Yesterday, 09:10" or
// "Tomorrow, 04:37", others as "18 December" (with the year when it is not
// now's), and the zero time as "Never". All in loc.
func Relative(t, now time.Time, loc *time.Location) string {
	if t.IsZero() {
		return "Never"
	}
	t, now = t.In(loc), now.In(loc)
	day := func(x time.Time) time.Time { y, m, d := x.Date(); return time.Date(y, m, d, 0, 0, 0, 0, time.UTC) }
	switch int(math.Round(day(t).Sub(day(now)).Hours() / 24)) {
	case 0:
		return "Today, " + t.Format("15:04")
	case -1:
		return "Yesterday, " + t.Format("15:04")
	case 1:
		return "Tomorrow, " + t.Format("15:04")
	}
	if t.Year() == now.Year() {
		return t.Format("2 January")
	}
	return t.Format("2 January 2006")
}

// Count returns n with the word for one or many: "1 day", "2 days".
func Count(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}
