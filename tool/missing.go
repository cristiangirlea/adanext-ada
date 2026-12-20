package tool

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"unicode"

	"github.com/cristiangirlea/adanext-ada/provider"
)

const (
	maxFacts     = 5
	maxFactBytes = 200
)

// ReportMissing lets the model ask the user for a fact instead of guessing it.
type ReportMissing struct{}

func (ReportMissing) Spec() provider.ToolSpec {
	return provider.ToolSpec{
		Name: "report_missing",
		Description: "Call this instead of guessing when your answer needs a fact you were not given, such as a price, " +
			"an address, a date, a time or a name, and it is not in the conversation, your memory, the profile, " +
			"a tool result or the request. List each missing fact as a short phrase. Your turn ends and the user is asked for them.",
		InputSchema: json.RawMessage(`{"type":"object","properties":{"facts":{"type":"array","items":{"type":"string"},"minItems":1,"maxItems":5}},"required":["facts"],"additionalProperties":false}`),
	}
}

func (ReportMissing) Effect() Effect { return Read }

// Run always fails: a *MissingFacts error tells the loop to end the turn with a question.
func (ReportMissing) Run(_ context.Context, raw json.RawMessage) (string, error) {
	var input struct{ Facts []string }
	if err := decodeInput(raw, &input); err != nil {
		return "", err
	}
	if len(input.Facts) == 0 || len(input.Facts) > maxFacts {
		return "", fmt.Errorf("report_missing needs 1 to %d facts", maxFacts)
	}
	facts := make([]string, 0, len(input.Facts))
	for _, fact := range input.Facts {
		fact = cleanFact(fact)
		if fact == "" {
			return "", fmt.Errorf("report_missing refused an empty fact")
		}
		if len(fact) > maxFactBytes {
			return "", fmt.Errorf("report_missing refused a fact over %d bytes", maxFactBytes)
		}
		facts = append(facts, fact)
	}
	return "", &MissingFacts{Facts: facts}
}

// cleanFact keeps a fact on one line and drops control and default-ignorable characters.
func cleanFact(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsSpace(r):
			return ' '
		case unicode.IsControl(r), r == unicode.ReplacementChar,
			unicode.In(r, unicode.Cf, unicode.Variation_Selector, unicode.Other_Default_Ignorable_Code_Point):
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	return strings.Join(strings.Fields(s), " ")
}

// MissingFacts lists what the model said it would otherwise have to guess.
type MissingFacts struct{ Facts []string }

func (m *MissingFacts) Error() string {
	return "asked the user for: " + strings.Join(m.Facts, "; ")
}

// Question is the reply shown to the user in place of an answer.
func (m *MissingFacts) Question() string {
	return "I need more information before I can answer:\n" + m.List()
}

// List puts each fact on its own bulleted line.
func (m *MissingFacts) List() string {
	var b strings.Builder
	for _, fact := range m.Facts {
		b.WriteString("- " + fact + "\n")
	}
	return b.String()
}
