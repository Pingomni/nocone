// Package textmatch matches text the way people write a search: plain words are found anywhere in
// the text, ignoring case, and with * (any text) or ? (one character) the pattern must match the
// whole text, as in "*link down*" or "%LINK-3-*".
package textmatch

import (
	"regexp"
	"strings"
)

// Pattern is a compiled pattern. The zero Pattern matches everything.
type Pattern struct{ re *regexp.Regexp }

// Compile prepares a pattern. An empty one matches everything.
func Compile(text string) (Pattern, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return Pattern{}, nil
	}
	var b strings.Builder
	b.WriteString("(?is)")
	wild := strings.ContainsAny(text, "*?")
	if wild {
		b.WriteString("^")
	}
	for _, r := range text {
		switch {
		case r == '*' && wild:
			b.WriteString(".*")
		case r == '?' && wild:
			b.WriteString(".")
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	if wild {
		b.WriteString("$")
	}
	re, err := regexp.Compile(b.String())
	return Pattern{re}, err
}

// Match says whether the text matches.
func (p Pattern) Match(text string) bool { return p.re == nil || p.re.MatchString(text) }
