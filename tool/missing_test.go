package tool

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func factsInput(t *testing.T, facts ...string) []byte {
	t.Helper()
	data, err := json.Marshal(map[string][]string{"facts": facts})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestReportMissingFacts(t *testing.T) {
	r := ReportMissing{}
	if r.Spec().Name != "report_missing" || r.Effect() != Read {
		t.Fatalf("spec %q effect %q", r.Spec().Name, r.Effect())
	}
	input := factsInput(t,
		fmt.Sprintf("  opening hours%c ", 0x07),
		fmt.Sprintf("the shop's%c address\nand%c street", 0x202e, 0x2028),
		fmt.Sprintf("a%c%c%cb", 0x034f, 0xfe0f, 0x200b),
		"café menu",
	)
	text, err := r.Run(t.Context(), input)
	var missing *MissingFacts
	if text != "" || !errors.As(err, &missing) {
		t.Fatalf("Run = %q, %v", text, err)
	}
	want := []string{"opening hours", "the shop's address and street", "ab", "café menu"}
	if !reflect.DeepEqual(missing.Facts, want) {
		t.Fatalf("facts = %q, want %q", missing.Facts, want)
	}
	wantQuestion := "I need more information before I can answer:\n- opening hours\n- the shop's address and street\n- ab\n- café menu\n"
	if q := missing.Question(); q != wantQuestion {
		t.Fatalf("question = %q", q)
	}
}

func TestReportMissingLimits(t *testing.T) {
	five := []string{"a", "b", "c", "d", "e"}
	twoHundred := strings.Repeat("é", 100)
	for _, facts := range [][]string{five, {twoHundred}} {
		var missing *MissingFacts
		if _, err := (ReportMissing{}).Run(t.Context(), factsInput(t, facts...)); !errors.As(err, &missing) {
			t.Errorf("%d facts, %d bytes: %v", len(facts), len(facts[0]), err)
		}
	}
	for _, input := range [][]byte{
		factsInput(t, append(five, "f")...),
		factsInput(t, twoHundred+"x"),
		factsInput(t),
		factsInput(t, "   "),
		factsInput(t, fmt.Sprintf("%c%c%c%c", 0x00, 0x200b, 0x034f, 0x3164)),
		[]byte(`{}`),
		[]byte(`{"facts":["a"],"extra":1}`),
		[]byte(`["a"]`),
	} {
		_, err := ReportMissing{}.Run(t.Context(), input)
		var missing *MissingFacts
		if err == nil || errors.As(err, &missing) {
			t.Errorf("%.60q: err = %v", input, err)
		}
	}
}
