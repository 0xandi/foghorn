package sources

import (
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// breaks maps tags to the separator they put into the text: block elements
// end a line, table cells are separated by a space.
var breaks = map[string]string{
	"p": "\n", "br": "\n", "div": "\n", "li": "\n", "tr": "\n",
	"h1": "\n", "h2": "\n", "h3": "\n", "h4": "\n", "h5": "\n", "h6": "\n",
	"ul": "\n", "ol": "\n", "table": "\n", "blockquote": "\n", "pre": "\n", "hr": "\n",
	"td": " ", "th": " ",
}

// blankLine is a paragraph break in plain text.
var blankLine = regexp.MustCompile(`\n\s*\n`)

// HTMLToText strips tags, decodes entities, drops script/style content,
// collapses whitespace (keeping paragraph breaks as single newlines) and cuts
// the result to at most max bytes on a UTF-8 boundary.
//
// Paragraph breaks are block elements (p, br, div, li, h1-h6, tr, ...) and
// blank lines in the text itself; a single newline in the text is a space,
// as in HTML.
func HTMLToText(s string, max int) string {
	var b strings.Builder
	z := html.NewTokenizer(strings.NewReader(s))
	inScript := false // inside script or style
	for {
		switch tt := z.Next(); tt {
		case html.ErrorToken:
			return Cut(tidy(b.String()), max)
		case html.TextToken:
			if inScript {
				continue
			}
			for i, para := range blankLine.Split(string(z.Text()), -1) {
				if i > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(strings.ReplaceAll(para, "\n", " "))
			}
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			name, _ := z.TagName()
			tag := string(name)
			if tag == "script" || tag == "style" {
				// <script/> also starts raw text in HTML, so only the end tag ends it.
				inScript = tt != html.EndTagToken
			}
			b.WriteString(breaks[tag])
		}
	}
}

// tidy collapses whitespace runs within lines to one space and drops empty
// lines.
func tidy(s string) string {
	var lines []string
	for line := range strings.SplitSeq(s, "\n") {
		if words := strings.Fields(line); len(words) > 0 {
			lines = append(lines, strings.Join(words, " "))
		}
	}
	return strings.Join(lines, "\n")
}

// Cut shortens s to at most max bytes without splitting a UTF-8 character.
func Cut(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max <= 0 {
		return ""
	}
	i := max
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return strings.TrimSpace(s[:i])
}
