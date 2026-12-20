// Package terminal formats untrusted text for display.
package terminal

import (
	"strconv"
	"strings"
	"unicode"
)

// Field escapes control, format and blank-looking characters, line breaks included, for one-line output.
func Field(text string) string {
	return escape(text, false)
}

// Text escapes the same characters but keeps line breaks and tabs, for multi-line output.
func Text(text string) string {
	return escape(strings.ReplaceAll(text, "\r\n", "\n"), true)
}

func escape(text string, keepLayout bool) string {
	var clean strings.Builder
	styled := false // the rune before can take an emoji or text style
	for _, r := range text {
		layout := keepLayout && (r == '\n' || r == '\t')
		style := styled && (r == '\ufe0e' || r == '\ufe0f')
		hide := !layout && !style && hidden(r)
		if hide {
			quoted := strconv.QuoteRuneToASCII(r)
			clean.WriteString(quoted[1 : len(quoted)-1])
		} else {
			clean.WriteRune(r)
		}
		styled = !hide && !style && !unicode.IsSpace(r)
	}
	return clean.String()
}

// hidden reports characters that act on the terminal or show as nothing; U+2800 is a blank braille cell.
func hidden(r rune) bool {
	return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' || r == '\u2800' ||
		unicode.In(r, unicode.Cf, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point)
}
