package core

import (
	"encoding/json"
	"fmt"
	"time"
)

// Money is an amount in a currency.
type Money struct {
	Amount   float64 `json:"amount"`
	Currency string  `json:"currency"`
	Max      bool    `json:"max,omitempty"` // "up to"
}

// Date is a deadline or another day. Convention: Time true: At is the
// instant, in UTC. Time false: At is the calendar date at 00:00:00 UTC (no
// zone), e.g. 18 January = "2027-01-18T00:00:00Z". Formatting and DaysLeft
// show a timed At in the flavour location and a date-only At in UTC (its
// calendar date).
type Date struct {
	At   time.Time `json:"at,omitzero"`
	Time bool      `json:"time,omitempty"` // false = date only (expires at the end of that day in the Flavour location)
	Open bool      `json:"open,omitempty"` // open all year, no deadline
}

// DateLayout is the only layout of Date.At in JSON, and of every SQL
// parameter compared with it. It has no fraction, so the text sorts like the
// time.
const DateLayout = "2006-01-02T15:04:05Z"

// MarshalJSON writes At in UTC with DateLayout, truncated to the second.
func (d Date) MarshalJSON() ([]byte, error) {
	type out struct {
		At   string `json:"at,omitempty"`
		Time bool   `json:"time,omitempty"`
		Open bool   `json:"open,omitempty"`
	}
	o := out{Time: d.Time, Open: d.Open}
	if !d.At.IsZero() {
		o.At = d.At.UTC().Truncate(time.Second).Format(DateLayout)
	}
	return json.Marshal(o)
}

// UnmarshalJSON reads what MarshalJSON writes; At may also be RFC 3339.
func (d *Date) UnmarshalJSON(b []byte) error {
	var in struct {
		At   string `json:"at"`
		Time bool   `json:"time"`
		Open bool   `json:"open"`
	}
	if err := json.Unmarshal(b, &in); err != nil {
		return err
	}
	*d = Date{Time: in.Time, Open: in.Open}
	if in.At == "" {
		return nil
	}
	t, err := time.Parse(DateLayout, in.At)
	if err != nil {
		if t, err = time.Parse(time.RFC3339, in.At); err != nil {
			return fmt.Errorf("date %q: %w", in.At, err)
		}
	}
	d.At = t.UTC()
	return nil
}

// Day returns the date's calendar day: a timed At in loc, a date-only At in
// UTC.
func (d Date) Day(loc *time.Location) (y int, m time.Month, day int) {
	if d.Time {
		return d.At.In(loc).Date()
	}
	return d.At.UTC().Date()
}

// Months is a length in months.
type Months struct {
	N   int  `json:"n"`
	Max bool `json:"max,omitempty"`
}

// FactOf returns the fact key of the item's Extra as a T. Encodings: date
// Date, money Money, months Months, month string "2027-03" or "any", place
// []string of alpha-3 codes, code []string, organisation, severity,
// version, tag, text and link string, bool bool. ok is false when the fact
// is missing or has another shape.
func FactOf[T any](it Item, key string) (T, bool) {
	var v T
	raw, ok := factRaw(it.Extra, key)
	if !ok {
		return v, false
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		var zero T
		return zero, false
	}
	return v, true
}

// factRaw returns the raw JSON of one key of extra; null counts as missing.
func factRaw(extra json.RawMessage, key string) (json.RawMessage, bool) {
	if len(extra) == 0 || key == "" {
		return nil, false
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(extra, &m) != nil {
		return nil, false
	}
	raw, ok := m[key]
	if !ok || string(raw) == "null" {
		return nil, false
	}
	return raw, true
}

// SetFact sets the fact key of en's Extra to v, keeping the other keys. A
// nil v deletes the key. It panics if v cannot be encoded, like SetExtra.
func SetFact(en *Entry, key string, v any) {
	m := map[string]json.RawMessage{}
	if len(en.Extra) > 0 {
		if err := json.Unmarshal(en.Extra, &m); err != nil {
			m = map[string]json.RawMessage{}
		}
	}
	if v == nil {
		delete(m, key)
	} else {
		data, err := json.Marshal(v)
		if err != nil {
			panic(fmt.Sprintf("core: fact %s %T: %v", key, v, err))
		}
		m[key] = data
	}
	setRaw(en, m)
}

// setRaw stores m as en.Extra; an empty map clears it.
func setRaw(en *Entry, m map[string]json.RawMessage) {
	if len(m) == 0 {
		en.Extra = nil
		return
	}
	data, _ := json.Marshal(m) // raw values are valid JSON
	en.Extra = data
}
