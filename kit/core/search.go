package core

import (
	"slices"
	"strings"
	"time"
)

// Notify says how a search tells the user about what it finds.
type Notify string

const (
	NotifyNow     Notify = "now"
	NotifySummary Notify = "summary"
	NotifyNever   Notify = "never"
)

// Search is what the user looks for in the items the sources deliver.
type Search struct {
	ID        int64     `json:"id"`
	Name      string    `json:"name"`
	Words     []string  `json:"words,omitempty"`
	Not       []string  `json:"not,omitempty"`
	Codes     []string  `json:"codes,omitempty"`
	Kinds     []string  `json:"kinds,omitempty"`
	Forms     []string  `json:"forms,omitempty"`
	Stages    []string  `json:"stages,omitempty"`
	Orgs      []string  `json:"orgs,omitempty"`   // name parts, any of them
	Places    []string  `json:"places,omitempty"` // ISO alpha-3, any of them
	MinAmount float64   `json:"min_amount,omitempty"`
	NoAmount  bool      `json:"no_amount"` // include items that state no amount
	MinDays   int       `json:"min_days,omitempty"`
	Sources   []string  `json:"sources,omitempty"`  // state keys; empty = all
	Subjects  []string  `json:"subjects,omitempty"` // subject ids, any of them; empty = all
	AsRated   bool      `json:"as_rated,omitempty"` // the poller's level and reason decide, not Notify
	Managed   string    `json:"managed,omitempty"`  // the product's stable key of a search it keeps itself, e.g. "watch:railway"; "" = the user's
	Notify    Notify    `json:"notify"`
	Paused    bool      `json:"paused,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	DeletedAt time.Time `json:"deleted_at,omitzero"`
}

// UnnamedSearch is the name of a search saved without one.
const UnnamedSearch = "Unnamed search"

// Clean trims and de-duplicates every list (case-insensitive for words),
// drops empty entries, sets Name to UnnamedSearch when blank and Notify to
// summary when empty.
func (s *Search) Clean() {
	s.Name = strings.TrimSpace(s.Name)
	if s.Name == "" {
		s.Name = UnnamedSearch
	}
	s.Words = cleanList(s.Words, true)
	s.Not = cleanList(s.Not, true)
	s.Codes = cleanList(s.Codes, false)
	s.Kinds = cleanList(s.Kinds, false)
	s.Forms = cleanList(s.Forms, false)
	s.Stages = cleanList(s.Stages, false)
	s.Orgs = cleanList(s.Orgs, true)
	s.Places = cleanList(s.Places, false)
	s.Sources = cleanList(s.Sources, false)
	s.Subjects = cleanList(s.Subjects, false)
	if s.Notify == "" {
		s.Notify = NotifySummary
	}
	if s.MinAmount < 0 {
		s.MinAmount = 0
	}
	if s.MinDays < 0 {
		s.MinDays = 0
	}
}

// cleanList trims, drops empty and repeated entries, keeping the first.
func cleanList(list []string, fold bool) []string {
	var out []string
	for _, v := range list {
		v = strings.TrimSpace(v)
		if v == "" || slices.ContainsFunc(out, func(have string) bool {
			return have == v || fold && strings.EqualFold(have, v)
		}) {
			continue
		}
		out = append(out, v)
	}
	return out
}

// Valid reports whether n is a known Notify value.
func (n Notify) Valid() bool {
	switch n {
	case NotifyNow, NotifySummary, NotifyNever:
		return true
	}
	return false
}
