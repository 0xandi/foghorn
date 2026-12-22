// Package match decides whether a search finds an item, and says why, in
// words for people. It is deterministic: whole words, case-insensitive rune
// by rune, no stemming and no accent folding. A word may end with * to find
// longer words too.
package match

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/0xandi/foghorn/kit/core"
)

// Valid checks a search word: it must hold more than spaces and *, and a *
// may only end it.
func Valid(term string) error {
	t := strings.TrimSpace(term)
	if strings.TrimSpace(strings.Trim(t, "*")) == "" {
		return errors.New("Empty word.")
	}
	if strings.Contains(strings.TrimSuffix(t, "*"), "*") {
		return fmt.Errorf("“%s”: a * may only end a word.", t)
	}
	return nil
}

// parse splits a valid term into its words and whether it ends with *.
func parse(term string) (words []string, star, ok bool) {
	if Valid(term) != nil {
		return nil, false, false
	}
	t := strings.TrimSpace(term)
	t, star = strings.CutSuffix(t, "*")
	return strings.Fields(t), star, true
}

// Find returns the byte offsets in s of the first match of term from the
// left. Spaces in the term match one or more white space characters. A term
// without * matches whole words only; with * only its start must begin a
// word, and the match covers the letters before the *.
func Find(term, s string) (start, end int, ok bool) {
	words, star, ok := parse(term)
	if !ok {
		return 0, 0, false
	}
	for i := 0; i < len(s); {
		if !wordBefore(s, i) {
			if end, ok := matchAt(s, i, words); ok && (star || !wordAfter(s, end)) {
				return i, end, true
			}
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}
	return 0, 0, false
}

// matchAt matches words at byte i of s and returns where the match ends.
func matchAt(s string, i int, words []string) (int, bool) {
	j := i
	for n, w := range words {
		if n > 0 {
			spaces := 0
			for j < len(s) {
				r, size := utf8.DecodeRuneInString(s[j:])
				if !unicode.IsSpace(r) {
					break
				}
				j += size
				spaces++
			}
			if spaces == 0 {
				return 0, false
			}
		}
		for _, want := range w {
			if j >= len(s) {
				return 0, false
			}
			r, size := utf8.DecodeRuneInString(s[j:])
			if unicode.ToLower(r) != unicode.ToLower(want) {
				return 0, false
			}
			j += size
		}
	}
	return j, true
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// wordBefore reports whether a letter or digit ends right before byte i.
func wordBefore(s string, i int) bool {
	if i == 0 {
		return false
	}
	r, _ := utf8.DecodeLastRuneInString(s[:i])
	return isWordRune(r)
}

// wordAfter reports whether a letter or digit starts at byte i.
func wordAfter(s string, i int) bool {
	if i >= len(s) {
		return false
	}
	r, _ := utf8.DecodeRuneInString(s[i:])
	return isWordRune(r)
}

// First tries terms in order and returns the first one found anywhere in s.
func First(terms []string, s string) (term string, start, end int, ok bool) {
	for _, t := range terms {
		if start, end, ok := Find(t, s); ok {
			return t, start, end, true
		}
	}
	return "", 0, 0, false
}

// Check returns the first problem of a search in words for people, or nil.
func Check(s core.Search) error {
	for _, list := range [][]string{s.Words, s.Not} {
		for _, w := range list {
			if err := Valid(w); err != nil {
				return err
			}
		}
	}
	if !s.Notify.Valid() {
		return fmt.Errorf("Unknown way to tell you: “%s”.", s.Notify)
	}
	return nil
}

// Doc is what a search looks at in an item.
type Doc struct {
	Subject           string // subject id
	Title, Text       string
	Codes, Orgs       []string
	Places            []string
	Amount            *core.Money // nil = not stated or other currency
	Deadline          *core.Date
	Kind, Form, Stage string
	Sources           []string
}

// DocOf builds the Doc of an item. sources are the source keys of its
// records; without them, the item's SourceKey and the sources of its Also.
// The Doc names the polled sources they belong to (Flavour.SourceOf).
// Orgs are the names of the entities in ents whose role has Filter true
// (without ents: the item's own Orgs), plus organisation facts.
func DocOf(f *core.Flavour, it core.Item, sources []string, ents []core.ItemEntity) Doc {
	d := Doc{Subject: it.SubjectID, Title: it.Title, Text: it.Text, Kind: it.Kind, Form: it.Form, Stage: it.Stage}
	for _, fa := range f.Facts {
		switch fa.Type {
		case core.FactCode:
			list, _ := core.FactOf[[]string](it, fa.Key)
			d.Codes = append(d.Codes, list...)
		case core.FactPlace:
			list, _ := core.FactOf[[]string](it, fa.Key)
			d.Places = append(d.Places, list...)
		case core.FactOrg:
			if name, ok := core.FactOf[string](it, fa.Key); ok && name != "" {
				d.Orgs = append(d.Orgs, name)
			}
		}
	}
	filter := func(role string) bool { r, ok := f.Role(role); return ok && r.Filter }
	if len(ents) > 0 {
		for _, e := range ents {
			if filter(e.Role) {
				d.Orgs = append(d.Orgs, e.Name)
			}
		}
	} else {
		for _, o := range it.Orgs {
			if filter(o.Role) {
				d.Orgs = append(d.Orgs, o.Name)
			}
		}
	}
	if m, ok := f.AmountOf(it); ok {
		d.Amount = &m
	}
	if dl, ok := f.DeadlineOf(it); ok && (dl.Open || !dl.At.IsZero()) {
		d.Deadline = &dl
	}
	if len(sources) == 0 {
		sources = []string{it.SourceKey}
		for _, r := range it.Also {
			sources = append(sources, r.Source)
		}
	}
	for _, key := range sources {
		if key = f.SourceKey(key); !slices.Contains(d.Sources, key) {
			d.Sources = append(d.Sources, key)
		}
	}
	return d
}

// fold lower-cases s and collapses white space, for organisation names.
func fold(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }

// Match decides whether search s finds the item of d, and why. The steps,
// in order (the first that fails: no match): subjects, sources, kinds, forms and
// stages, excluded words in title or text, organisations (a search part
// inside a name, case-insensitive), places, amount (when the flavour has an
// amount fact), days left (when it has a deadline), then words in the title,
// in the text, or a code. A search without words and codes matches by its
// organisation, or everything. Expiry is not part of it.
func Match(f *core.Flavour, s core.Search, d Doc, now time.Time) (core.Hit, bool) {
	if len(s.Subjects) > 0 && !slices.Contains(s.Subjects, d.Subject) {
		return core.Hit{}, false
	}
	if len(s.Sources) > 0 && !slices.ContainsFunc(d.Sources, func(src string) bool { return slices.Contains(s.Sources, src) }) {
		return core.Hit{}, false
	}
	for _, c := range []struct {
		want []string
		have string
	}{{s.Kinds, d.Kind}, {s.Forms, d.Form}, {s.Stages, d.Stage}} {
		if len(c.want) > 0 && !slices.Contains(c.want, c.have) {
			return core.Hit{}, false
		}
	}
	for _, t := range s.Not {
		if _, _, ok := Find(t, d.Title); ok {
			return core.Hit{}, false
		}
		if _, _, ok := Find(t, d.Text); ok {
			return core.Hit{}, false
		}
	}
	org := ""
	if len(s.Orgs) > 0 {
		for _, part := range s.Orgs {
			p := fold(part)
			if p != "" && slices.ContainsFunc(d.Orgs, func(name string) bool { return strings.Contains(fold(name), p) }) {
				org = strings.TrimSpace(part)
				break
			}
		}
		if org == "" {
			return core.Hit{}, false
		}
	}
	if len(s.Places) > 0 && !slices.ContainsFunc(d.Places, func(p string) bool {
		return slices.ContainsFunc(s.Places, func(want string) bool { return strings.EqualFold(want, p) })
	}) {
		return core.Hit{}, false
	}
	if f.Amount != "" {
		if d.Amount == nil {
			if !s.NoAmount {
				return core.Hit{}, false
			}
		} else if d.Amount.Amount < s.MinAmount {
			return core.Hit{}, false
		}
	}
	if s.MinDays > 0 && d.Deadline != nil && !d.Deadline.Open && core.DaysLeft(*d.Deadline, now, f.Loc()) < s.MinDays {
		return core.Hit{}, false
	}
	if len(s.Words) > 0 || len(s.Codes) > 0 {
		if t, _, _, ok := First(s.Words, d.Title); ok {
			return core.Hit{Where: core.HitTitle, Word: t}, true
		}
		if t, _, _, ok := First(s.Words, d.Text); ok {
			return core.Hit{Where: core.HitText, Word: t}, true
		}
		same := f.CodeMatch
		if same == nil {
			same = strings.EqualFold
		}
		for _, want := range s.Codes {
			for _, have := range d.Codes {
				if same(want, have) {
					return core.Hit{Where: core.HitCode, Word: want}, true
				}
			}
		}
		return core.Hit{}, false
	}
	if org != "" {
		return core.Hit{Where: core.HitOrg, Word: org}, true
	}
	return core.Hit{Where: core.HitAll}, true
}

// Sentence says why a search found an item, for the preview: `Title says
// “W”`, `Description says “W”`, the flavour's code reason, "<Organisation>
// matches" or "No words set, so everything fits".
func Sentence(f *core.Flavour, h core.Hit) string {
	switch h.Where {
	case core.HitTitle:
		return "Title says “" + h.Word + "”"
	case core.HitText:
		return "Description says “" + h.Word + "”"
	case core.HitCode:
		return f.CodeReasonWord()
	case core.HitOrg:
		return upperFirst(f.OrgNounWord()) + " matches"
	}
	return "No words set, so everything fits"
}

// Phrase says why search s found item it, in lower case, for "Found by X:
// ...": `title says “W”`, `description says “W”`, the code reason, "<org
// noun> is <name>", or "every <item> from this source".
func Phrase(f *core.Flavour, s core.Search, it core.Item, h core.Hit) string {
	switch h.Where {
	case core.HitTitle:
		return "title says “" + h.Word + "”"
	case core.HitText:
		return "description says “" + h.Word + "”"
	case core.HitCode:
		return lowerFirst(f.CodeReasonWord())
	case core.HitOrg:
		return f.OrgNounWord() + " is " + h.Word
	}
	name := f.ItemWord()
	if len(s.Kinds) == 1 {
		if c, ok := f.Kind(s.Kinds[0]); ok && c.Name != "" {
			name = strings.ToLower(c.Name)
		}
	}
	switch len(s.Sources) {
	case 0:
		return "every " + name
	case 1:
		return "every " + name + " from this source"
	}
	return "every " + name + " from these sources"
}

func upperFirst(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[size:]
}

func lowerFirst(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	return string(unicode.ToLower(r)) + s[size:]
}
