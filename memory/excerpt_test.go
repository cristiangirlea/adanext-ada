package memory

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestExcerptCutsAtWords(t *testing.T) {
	const ident = "cristiangirlea/jobpilot-core#105"
	// 270 bytes before the identifier, so a 300-byte window from the start ends just after "#1".
	head := "needles " + strings.Repeat("w ", 131)
	text := head + ident + " and the rest of the message"
	if cut := text[:300]; strings.Contains(cut, ident) || !strings.HasSuffix(cut, "#1") {
		t.Fatalf("the fixture no longer cuts the identifier: %q", cut)
	}
	startCut := "see " + ident + " " + strings.Repeat("w ", 43) + " needles here"
	if at := strings.Index(startCut, "needles") - 100; at <= 4 || at >= 4+len(ident) {
		t.Fatalf("the fixture no longer starts inside the identifier: %d", at)
	}
	for _, tc := range []struct {
		name, text string
		pos        int
		prefix     bool
		suffix     bool
	}{
		{"end inside an identifier", text, 0, false, true},
		// 100 bytes before the match fall inside the identifier.
		{"start inside an identifier", startCut, strings.Index(startCut, "needles"), true, false},
		{"whole text", "needles " + ident, 0, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := excerpt(tc.text, tc.pos)
			for _, word := range strings.Fields(got) {
				if word != ident && len(word) > 1 && strings.Contains(ident, word) {
					t.Errorf("excerpt shows part of the identifier, %q: %q", word, got)
				}
			}
			if !strings.Contains(got, "needles") {
				t.Errorf("excerpt lost the match: %q", got)
			}
			if strings.HasPrefix(got, "... ") != tc.prefix || strings.HasSuffix(got, " ...") != tc.suffix {
				t.Errorf("cut markers wrong (start %t, end %t): %q", tc.prefix, tc.suffix, got)
			}
		})
	}
	// Words up to the window's size are shown whole wherever the match falls in them.
	longIdent := "https://example.invalid/" + strings.Repeat("a", 96) + "/jobpilot-core#105"
	tail := strings.Repeat("y", 230) + "/core#105"
	for _, tc := range []struct{ name, word, text, query string }{
		{"match deep in a long word", longIdent, "x " + longIdent + " after", "jobpilot"},
		{"long word from the match", tail, "lead " + strings.Repeat("q ", 60) + tail + " " + strings.Repeat("z ", 40), strings.Repeat("y", 230)},
	} {
		got := excerpt(tc.text, strings.Index(tc.text, tc.query))
		if !strings.Contains(got, tc.word) {
			t.Errorf("%s: excerpt = %q", tc.name, got)
		}
	}
	// A match after the first word keeps the words before it when they fit.
	if got := excerpt("apple pear", 6); got != "apple pear" {
		t.Errorf("short text: excerpt = %q", got)
	}
	// Only whitespace left out needs no marker.
	if got := excerpt("needles "+ident+" \n\t ", 0); got != "needles "+ident {
		t.Errorf("trailing whitespace: excerpt = %q", got)
	}
	// Multi-byte spaces are word boundaries too. "needles" is at byte 161, so the
	// window starts at byte 61, inside the U+3000 before the "v" at 63: all 25
	// "v" from byte 63 on are kept.
	ideo := strings.Repeat("\u3000v", 40) + " needles" + strings.Repeat("\u00a0v", 100)
	got0 := excerpt(ideo, strings.Index(ideo, "needles"))
	before, _, _ := strings.Cut(got0, " needles")
	if !utf8.ValidString(got0) || before != "..."+strings.Repeat(" v", 25) || !strings.HasSuffix(got0, " v ...") {
		t.Errorf("multi-byte spaces: excerpt = %q", got0)
	}
	// A word longer than the window keeps a rune-safe cut, marked on the fragment itself.
	huge := "before " + strings.Repeat("文", 150) + "needles" + strings.Repeat("文", 150) + " after"
	got1 := excerpt(huge, strings.Index(huge, "needles"))
	body1 := strings.TrimSuffix(strings.TrimPrefix(got1, "..."), "...")
	if !utf8.ValidString(got1) || len(body1) > 300 || !strings.HasPrefix(got1, "...文") || !strings.HasSuffix(got1, "文...") || !strings.Contains(got1, "needles") {
		t.Errorf("word longer than the window: excerpt = %q", got1)
	}
	// A short word next to text longer than the window keeps a rune-safe cut, still marked.
	long := strings.Repeat("文", 200) + " needles " + strings.Repeat("文", 200)
	got := excerpt(long, strings.Index(long, "needles"))
	body := strings.TrimSuffix(strings.TrimPrefix(got, "... "), " ...")
	if !utf8.ValidString(got) || len(body) > 300 || !strings.HasPrefix(got, "... ") || !strings.HasSuffix(got, " ...") || !strings.Contains(got, "needles") {
		t.Errorf("long-word excerpt = %q", got)
	}
}

func TestHitsSayWhoWroteThem(t *testing.T) {
	s, _ := testStore(t)
	session, err := s.NewSession("owner", "cli", "local", "sender")
	if err != nil {
		t.Fatal(err)
	}
	err = s.Append(session.ID, "cli", "local", "sender",
		message("user", "text", "plum from the user"),
		message("assistant", "text", "plum from Ada"),
		message("user", "tool_result", "plum from a tool"))
	if err != nil {
		t.Fatal(err)
	}
	hits, err := s.Search("owner", "plum", 0, "")
	if err != nil || len(hits) != 3 {
		t.Fatal(hits, err)
	}
	from := map[string]string{}
	for _, h := range hits {
		from[h.Excerpt] = h.From
	}
	for excerpt, want := range map[string]string{"plum from the user": "the user", "plum from Ada": "Ada", "plum from a tool": "a tool result"} {
		if from[excerpt] != want {
			t.Errorf("%q: From = %q, want %q", excerpt, from[excerpt], want)
		}
	}
}
