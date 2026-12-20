package channel

import (
	"strings"
	"testing"
	"unicode/utf8"

	p "github.com/cristiangirlea/harness/contracts/pluginproto"
)

func TestPromptShowsHiddenCharacters(t *testing.T) {
	for in, want := range map[string]string{
		"write {\"path\":\"a\u202ecod.sh\"}": `write {"path":"a\u202ecod.sh"}`,
		"run\u200b\u3164 now\x1b[2J":         `run\u200b\u3164 now\x1b[2J`,
		"two\nlines, caf\u00e9":              "two\nlines, caf\u00e9",
	} {
		if got := promptText(in); got != want {
			t.Errorf("promptText(%q) = %q, want %q", in, got, want)
		}
	}
	// Escapes make the text longer, so the limit applies to what is sent.
	long := promptText(strings.Repeat("\u202e", p.MaxEventText/3))
	if len(long) > p.MaxEventText || !utf8.ValidString(long) || !strings.HasSuffix(long, " [truncated]") {
		t.Errorf("long prompt: %d bytes, end %q", len(long), long[len(long)-20:])
	}
}
