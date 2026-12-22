package engine

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Matches reports whether any term occurs in title or text: case-insensitive,
// on word boundaries ("breach" matches "Breach!" but not "breaches" unless
// listed), multi-word terms allowed. Empty terms means everything matches.
func Matches(terms []string, title, text string) bool {
	_, ok := MatchTerm(terms, title, text)
	return ok
}

// MatchTerm is Matches that also returns the first term found ("" when
// terms is empty).
func MatchTerm(terms []string, title, text string) (string, bool) {
	if len(terms) == 0 {
		return "", true
	}
	title, text = normalize(title), normalize(text)
	for _, term := range terms {
		if n := normalize(term); containsWord(title, n) || containsWord(text, n) {
			return term, true
		}
	}
	return "", false
}

// normalize lower-cases s and collapses whitespace runs to one space, so a
// multi-word term also matches across line breaks.
func normalize(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// containsWord reports whether w occurs in s with no letter or digit
// directly before or after it.
func containsWord(s, w string) bool {
	if w == "" {
		return false
	}
	for from := 0; ; {
		i := strings.Index(s[from:], w)
		if i < 0 {
			return false
		}
		start, end := from+i, from+i+len(w)
		before, _ := utf8.DecodeLastRuneInString(s[:start])
		after, _ := utf8.DecodeRuneInString(s[end:])
		if !isWordRune(before) && !isWordRune(after) {
			return true
		}
		from = start + 1
	}
}

func isWordRune(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }
