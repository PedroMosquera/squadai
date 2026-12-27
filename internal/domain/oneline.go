package domain

import (
	"strings"
	"unicode"
)

// OneLine returns text without what a terminal acts on or that starts another
// line. The names in a file of a project can come from anybody.
func OneLine(text string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, text)
}
