package terminal

import "testing"

func TestTextEscapesControlsAndKeepsLayout(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{"plain", "one\n\ttwo\nthree", "one\n\ttwo\nthree"},
		{"crlf", "one\r\ntwo\r\n", "one\ntwo\n"},
		{"lone carriage return", "safe\rfake", `safe\rfake`},
		{"escape", "a\x1bb", `a\x1bb`},
		{"csi", "\x1b[2J\x1b[1A", `\x1b[2J\x1b[1A`},
		{"c1 csi", "\u009b2J", `\u009b2J`},
		{"osc title", "\x1b]0;owned\x07", `\x1b]0;owned\a`},
		{"osc link", "\x1b]8;;https://example.invalid\x1b\\x\x1b]8;;\x1b\\", `\x1b]8;;https://example.invalid\x1b\x\x1b]8;;\x1b\`},
		{"bidi", "abc\u202edef", `abc\u202edef`},
		{"zero width", "a\u200bb", `a\u200bb`},
		{"line separators", "a\u2028b\u2029c", `a\u2028b\u2029c`},
		{"backspace and delete", "a\bb\x7f", `a\bb\x7f`},
		{"unicode text", "café ü 日本", "café ü 日本"},
		{"blank letters", "\u3164\u115f\uffa0\u2800\u034f", `\u3164\u115f\uffa0\u2800\u034f`},
		{"emoji style", "\u2764\ufe0f ok \u2611\ufe0e", "\u2764\ufe0f ok \u2611\ufe0e"},
		{"selector with nothing to style", "\ufe0fa\n\ufe0f \ufe0f", `\ufe0fa` + "\n" + `\ufe0f \ufe0f`},
		{"text hidden in selectors", "a\ufe0f\ufe0f\ufe01\U000e0101", "a\ufe0f" + `\ufe0f\ufe01\U000e0101`},
	} {
		if got := Text(tc.in); got != tc.want {
			t.Errorf("%s: Text(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}

func TestFieldEscapesLineBreaksAndTabs(t *testing.T) {
	in := "one\ntwo\tthree\r\nfour\x1b[2J"
	want := `one\ntwo\tthree\r\nfour\x1b[2J`
	if got := Field(in); got != want {
		t.Errorf("Field(%q) = %q, want %q", in, got, want)
	}
	if got := Field("a\u3164\u2764\ufe0f\n\ufe0f"); got != `a\u3164`+"\u2764\ufe0f"+`\n\ufe0f` {
		t.Errorf("Field with blank letters = %q", got)
	}
}
