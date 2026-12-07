// Package terminal formats untrusted text for display.
package terminal

import (
	"strconv"
	"strings"
	"unicode"
)

// Field escapes every control and format character, line breaks included, for one-line output.
func Field(text string) string {
	return escape(text, false)
}

// Text escapes control and format characters but keeps line breaks and tabs, for multi-line output.
func Text(text string) string {
	return escape(strings.ReplaceAll(text, "\r\n", "\n"), true)
}

func escape(text string, keepLayout bool) string {
	var clean strings.Builder
	for _, r := range text {
		if keepLayout && (r == '\n' || r == '\t') {
			clean.WriteRune(r)
		} else if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '\u2028' || r == '\u2029' {
			quoted := strconv.QuoteRune(r)
			clean.WriteString(quoted[1 : len(quoted)-1])
		} else {
			clean.WriteRune(r)
		}
	}
	return clean.String()
}
