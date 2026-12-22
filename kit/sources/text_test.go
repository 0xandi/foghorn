package sources

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestHTMLToText(t *testing.T) {
	tests := []struct {
		name, in string
		max      int
		want     string
	}{
		{"plain", "hello world", 100, "hello world"},
		{"entities", "AT&amp;T &lt;3 &quot;x&quot; caf&eacute;&nbsp;bar", 100, `AT&T <3 "x" café bar`},
		{"inline tags", "<b>Hello</b> <a href='x'>world</a>", 100, "Hello world"},
		{"blocks", "<h1>Title</h1><p>One</p><p>Two<br>Three</p><ul><li>a</li><li>b</li></ul>", 100, "Title\nOne\nTwo\nThree\na\nb"},
		{"script and style", "<p>a</p><script>var x = '<p>no</p>';</script><style>p{}</style><p>b</p>", 100, "a\nb"},
		{"self-closing script", "a<script/>hidden</script>b", 100, "ab"},
		{"comment", "a<!-- hidden -->b", 100, "ab"},
		{"collapse spaces", "  a \t  b  ", 100, "a b"},
		{"collapse blank lines", "<p>a</p>\n\n<p></p><div>  </div><p>b</p>", 100, "a\nb"},
		{"single newline is a space", "wrapped\nline", 100, "wrapped line"},
		{"blank line is a paragraph", "para one\n\n\n  para two", 100, "para one\npara two"},
		{"table cells", "<table><tr><td>CVE-1</td><td>High</td></tr><tr><td>CVE-2</td><td>Low</td></tr></table>", 100, "CVE-1 High\nCVE-2 Low"},
		{"cut ascii", "abcdef", 3, "abc"},
		{"cut utf8 boundary", "héllo", 2, "h"},
		{"cut keeps whole rune", "héllo", 3, "hé"},
		{"cut trailing space", "ab cd", 3, "ab"},
		{"zero max", "abc", 0, ""},
		{"empty", "", 10, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := HTMLToText(tt.in, tt.max)
			if got != tt.want {
				t.Errorf("HTMLToText(%q, %d) = %q, want %q", tt.in, tt.max, got, tt.want)
			}
		})
	}
}

func TestHTMLToTextLongInput(t *testing.T) {
	in := strings.Repeat("<p>ünïcödé text</p>", 2000)
	got := HTMLToText(in, 1000)
	if len(got) > 1000 || !utf8.ValidString(got) {
		t.Errorf("len %d, valid UTF-8 %v", len(got), utf8.ValidString(got))
	}
}
