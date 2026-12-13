package memory_test

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/cristiangirlea/adanext-ada/memory"
)

var kiln = memory.BriefScope{User: "owner", TenantID: "team", ProjectID: "kiln", Revision: "r2"}

func selected() []memory.BriefEvidence {
	return []memory.BriefEvidence{
		{Approved: true, Source: memory.BriefSource{Scope: kiln, Kind: memory.VerifiedChange, RunID: "run-9", Topic: "verify-change"}, Sequence: 9, Value: "CSV export now streams batches"},
		{Approved: true, Source: memory.BriefSource{Scope: kiln, Kind: memory.CheckOutcome, RunID: "run-9", Topic: "quoted-row"}, Value: "failed", NextStep: "Inspect quoting in the failing row"},
		{Approved: true, Source: memory.BriefSource{Scope: kiln, Kind: memory.MarkdownExcerpt, Path: "guide.md", FirstLine: 6, LastLine: 6, Topic: "batch-size"}, Value: "50"},
		{Approved: true, Source: memory.BriefSource{Scope: kiln, Kind: memory.CodeExcerpt, Path: "export.go", FirstLine: 34, LastLine: 34, Topic: "caller"}, Value: "writeBatch calls quoteField"},
	}
}

func reader(rows []memory.BriefEvidence) memory.BriefReader {
	return func() (memory.BriefScope, []memory.BriefEvidence, bool) { return kiln, rows, true }
}

func ExampleBriefReader() {
	rows := selected()
	other := rows[1]
	other.Source.Scope.ProjectID = "other"
	other.Value, other.NextStep = "passed", ""
	rows = append(rows, other)
	read := reader(rows)
	claims, err := read.Build(kiln)
	if err != nil {
		panic(err)
	}
	for _, claim := range claims {
		src := claim.Citation.Source
		ref := src.RunID + "/" + src.Topic
		if src.Path != "" {
			ref = fmt.Sprintf("%s:%d-%d", src.Path, src.FirstLine, src.LastLine)
		}
		fmt.Println(ref, claim.Value)
		if claim.NextStep != "" {
			fmt.Println("Suggestion:", claim.NextStep)
		}
	}
	reopened, err := read.Reopen(kiln, claims[2].Citation)
	if err != nil {
		panic(err)
	}
	fmt.Println("Reopened:", reopened.Value)
	// Output:
	// run-9/verify-change CSV export now streams batches
	// run-9/quoted-row failed
	// Suggestion: Inspect quoting in the failing row
	// guide.md:6-6 50
	// export.go:34-34 writeBatch calls quoteField
	// Reopened: 50
}

func TestBriefIsolationAndRestart(t *testing.T) {
	rows := selected()
	for _, change := range []func(*memory.BriefEvidence){
		func(e *memory.BriefEvidence) { e.Source.Scope.User = "guest" },
		func(e *memory.BriefEvidence) { e.Source.Scope.TenantID = "other" },
		func(e *memory.BriefEvidence) { e.Source.Scope.ProjectID = "other" },
		func(e *memory.BriefEvidence) { e.Source.Scope.Revision = "r1" },
		func(e *memory.BriefEvidence) { e.Approved = false },
	} {
		for _, e := range selected() {
			change(&e)
			e.Value = "excluded"
			rows = append(rows, e)
		}
	}
	got, err := reader(rows).Build(kiln)
	if err != nil || len(got) != 4 {
		t.Fatalf("brief %v, %v", got, err)
	}
	for i, e := range selected() {
		c := got[i]
		if c.Citation.Source != e.Source || c.Value != e.Value || c.NextStep != e.NextStep {
			t.Fatalf("claim %d = %+v", i, c)
		}
		data, err := json.Marshal(c.Citation)
		if err != nil {
			t.Fatal(err)
		}
		var ref memory.BriefCitation
		if err := json.Unmarshal(data, &ref); err != nil {
			t.Fatal(err)
		}
		fresh := reader(selected())
		if again, err := fresh.Reopen(kiln, ref); err != nil || again != c {
			t.Fatalf("reopened %v, %v", again, err)
		}
		ref.Digest[0] ^= 1
		denyReopen(t, fresh, ref)
	}
}

func denyReopen(t *testing.T, read memory.BriefReader, ref memory.BriefCitation) {
	t.Helper()
	if got, err := read.Reopen(kiln, ref); err != memory.ErrBriefUnavailable || got != (memory.BriefClaim{}) {
		t.Fatalf("reopened %v, %v", got, err)
	}
}

func TestBriefAccess(t *testing.T) {
	original, err := reader(selected()).Build(kiln)
	if err != nil {
		t.Fatal(err)
	}
	ref := original[0].Citation
	var noReader memory.BriefReader
	denyReopen(t, noReader, ref)
	for _, changed := range []memory.BriefScope{
		{User: "guest", TenantID: "team", ProjectID: "kiln", Revision: "r2"},
		{User: "owner", TenantID: "other", ProjectID: "kiln", Revision: "r2"},
		{User: "owner", TenantID: "team", ProjectID: "other", Revision: "r2"},
		{User: "owner", TenantID: "team", ProjectID: "kiln", Revision: "r3"},
		kiln, // Explicit denial even when the scope matches.
	} {
		for _, after := range []int{0, 1} {
			calls := 0
			read := memory.BriefReader(func() (memory.BriefScope, []memory.BriefEvidence, bool) {
				calls++
				if calls <= after {
					return kiln, selected(), true
				}
				return changed, selected(), changed != kiln
			})
			if got, err := read.Build(kiln); err != memory.ErrBriefUnavailable || len(got) != 0 {
				t.Fatalf("brief %v, %v", got, err)
			}
			calls = 0
			denyReopen(t, read, ref)
		}
	}
	ref.Source.Scope.ProjectID = "other"
	denyReopen(t, reader(selected()), ref)
	invalid := kiln
	invalid.User = " "
	read := memory.BriefReader(func() (memory.BriefScope, []memory.BriefEvidence, bool) {
		t.Fatal("invalid scope reached the reader")
		return invalid, nil, true
	})
	if _, err := read.Build(invalid); err != memory.ErrBriefUnavailable {
		t.Fatal(err)
	}
}

func TestBriefMalformed(t *testing.T) {
	for name, edit := range map[string]func([]memory.BriefEvidence){
		"missing verification order": func(r []memory.BriefEvidence) { r[0].Sequence = 0 },
		"ambiguous source":           func(r []memory.BriefEvidence) { r[0].Source.Path = "guide.md" },
		"no check":                   func(r []memory.BriefEvidence) { r[1].Source.Topic = "" },
		"no run":                     func(r []memory.BriefEvidence) { r[1].Source.RunID = "" },
		"unknown outcome":            func(r []memory.BriefEvidence) { r[1].Value = "maybe"; r[1].NextStep = "" },
		"suggestion on pass":         func(r []memory.BriefEvidence) { r[1].Value = "passed" },
		"suggestion from text":       func(r []memory.BriefEvidence) { r[2].NextStep = "do it" },
		"too long":                   func(r []memory.BriefEvidence) { r[2].Value = strings.Repeat("x", 4097) },
		"long suggestion":            func(r []memory.BriefEvidence) { r[1].NextStep = strings.Repeat("x", 4097) },
		"long path":                  func(r []memory.BriefEvidence) { r[3].Source.Path = strings.Repeat("x", 4097) },
		"invalid UTF-8":              func(r []memory.BriefEvidence) { r[2].Value = "\xff" },
		"extra Markdown line":        func(r []memory.BriefEvidence) { r[2].Value = "50\noutside" },
		"extra code line":            func(r []memory.BriefEvidence) { r[3].Value = "call\r\noutside" },
		"extra CR line":              func(r []memory.BriefEvidence) { r[3].Value = "call\routside" },
		"extra blank line":           func(r []memory.BriefEvidence) { r[3].Value = "call\n\n" },
		"missing excerpt":            func(r []memory.BriefEvidence) { r[2].Value = "" },
		"bad range":                  func(r []memory.BriefEvidence) { r[2].Source.LastLine = 5 },
		"wrong format":               func(r []memory.BriefEvidence) { r[2].Source.Path = "guide.png" },
		"absolute":                   func(r []memory.BriefEvidence) { r[3].Source.Path = "/export.go" },
		"traversal":                  func(r []memory.BriefEvidence) { r[3].Source.Path = "../export.go" },
		"unknown kind":               func(r []memory.BriefEvidence) { r[3].Source.Kind = 99 },
	} {
		t.Run(name, func(t *testing.T) {
			rows := selected()
			edit(rows)
			if got, err := reader(rows).Build(kiln); err != memory.ErrBriefUnavailable || len(got) != 0 {
				t.Fatalf("brief %v, %v", got, err)
			}
		})
	}
	if _, err := reader(make([]memory.BriefEvidence, 257)).Build(kiln); err != memory.ErrBriefUnavailable {
		t.Fatal(err)
	}
}

func TestBriefLimits(t *testing.T) {
	rows := slices.Repeat(selected(), 64)
	for i := range rows {
		switch rows[i].Source.Kind {
		case memory.MarkdownExcerpt:
			rows[i].Value = strings.Repeat("x", 4096)
		case memory.CodeExcerpt:
			rows[i].Source.Path = strings.Repeat("p", 4096)
		case memory.CheckOutcome:
			rows[i].NextStep = strings.Repeat("s", 4096)
		}
	}
	if got, err := reader(rows).Build(kiln); err != nil || len(got) != 4 {
		t.Fatalf("limits: %d claims, %v", len(got), err)
	}
	for _, text := range []string{"50\n", "50\r\n", "50\r", "50\n60", "50\r\n60\r\n"} {
		e := selected()[2]
		e.Value = text
		if strings.Contains(text, "60") {
			e.Source.LastLine++
		}
		if got, err := reader([]memory.BriefEvidence{e}).Build(kiln); err != nil || len(got) != 1 || got[0].Value != text {
			t.Fatalf("excerpt %q: %v, %v", text, got, err)
		}
	}
}

func TestBriefVerification(t *testing.T) {
	rows := selected()[:2]
	original, err := reader(rows).Build(kiln)
	if err != nil || len(original) != 2 {
		t.Fatalf("unrelated failure: %v, %v", original, err)
	}
	failure := rows[1]
	failure.Source.Topic = rows[0].Source.Topic
	failure.NextStep = ""
	pass := failure
	pass.Value = "passed"
	for _, checks := range [][]memory.BriefEvidence{{failure}, {pass, failure}} {
		mixed := append(slices.Clone(rows), checks...)
		for range 2 {
			got, err := reader(mixed).Build(kiln)
			if err != nil || len(got) != 3-len(checks) || got[0] != original[1] {
				t.Fatalf("contradicted verification: %v, %v", got, err)
			}
			denyReopen(t, reader(mixed), original[0].Citation)
			slices.Reverse(mixed)
		}
	}
	for _, edit := range []func(*memory.BriefEvidence){
		func(e *memory.BriefEvidence) { e.Approved = false },
		func(e *memory.BriefEvidence) { e.Source.Scope.ProjectID = "other" },
		func(e *memory.BriefEvidence) { e.Source.RunID = "run-8" },
		func(e *memory.BriefEvidence) { e.Value = "passed" },
	} {
		other := failure
		edit(&other)
		if got, err := reader(append(slices.Clone(rows), other)).Build(kiln); err != nil || len(got) < 2 || got[0] != original[0] {
			t.Fatalf("uncontradicted change: %v, %v", got, err)
		}
	}
	other := rows[1]
	other.NextStep = "Inspect another case"
	read := reader(append(rows, other))
	if got, err := read.Build(kiln); err != nil || !slices.Equal(got, original[:1]) {
		t.Fatalf("suggestion conflict: %v, %v", got, err)
	}
	denyReopen(t, read, original[1].Citation)
}

func TestBriefSelection(t *testing.T) {
	rows := selected()
	old := rows[0]
	old.Sequence = 8
	old.Source.RunID = "run-8"
	old.Value = "Older change"
	conflicting := old
	conflicting.Value = "Other older change"
	rows = append(rows, old, conflicting, rows[2])
	want, err := reader(selected()).Build(kiln)
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if got, err := reader(rows).Build(kiln); err != nil || !slices.Equal(got, want) {
			t.Fatalf("selection %v, %v", got, err)
		}
		slices.Reverse(rows)
	}
	alternate := rows[1]
	alternate.Source.RunID = "run-10"
	also := alternate
	also.Source.Topic = "another-check"
	rows = append(rows, alternate, also)
	first, err := reader(rows).Build(kiln)
	reordered := memory.BriefReader(func() (memory.BriefScope, []memory.BriefEvidence, bool) {
		slices.Reverse(rows)
		return kiln, rows, true
	})
	again, err2 := reordered.Build(kiln)
	if err != nil || err2 != nil || !slices.Equal(first, again) || len(first) != 5 || first[1].Citation.Source != also.Source {
		t.Fatalf("ordering: %v, %v, %v, %v", first, again, err, err2)
	}
	for i, e := range selected() {
		clash := e
		clash.Value = "different"
		if e.Source.Kind == memory.CheckOutcome {
			clash.Source.RunID = "run-10"
			clash.Value = "passed"
			clash.NextStep = ""
		}
		read := reader(append(selected(), clash))
		got, err := read.Build(kiln)
		if err != nil || !slices.Equal(got, slices.Delete(slices.Clone(want), i, i+1)) {
			t.Fatalf("conflict %d: %v, %v", i, got, err)
		}
		denyReopen(t, read, want[i].Citation)
	}
}

func TestBriefChanges(t *testing.T) {
	orig, err := reader(selected()).Build(kiln)
	if err != nil {
		t.Fatal(err)
	}
	for name, edit := range map[string]func([]memory.BriefEvidence) []memory.BriefEvidence{
		"edited":     func(r []memory.BriefEvidence) []memory.BriefEvidence { r[2].Value = "25"; return r },
		"moved":      func(r []memory.BriefEvidence) []memory.BriefEvidence { r[2].Source.FirstLine = 5; return r },
		"deleted":    func(r []memory.BriefEvidence) []memory.BriefEvidence { return r[:2] },
		"withheld":   func(r []memory.BriefEvidence) []memory.BriefEvidence { r[2].Approved = false; return r },
		"suggestion": func(r []memory.BriefEvidence) []memory.BriefEvidence { r[1].NextStep = "Check the fixture"; return r },
	} {
		t.Run(name, func(t *testing.T) {
			changed := edit(selected())
			idx := 2
			if name == "suggestion" {
				idx = 1
			}
			denyReopen(t, reader(changed), orig[idx].Citation)
			calls := 0
			midRead := memory.BriefReader(func() (memory.BriefScope, []memory.BriefEvidence, bool) {
				calls++
				if calls == 1 {
					return kiln, selected(), true
				}
				return kiln, changed, true
			})
			if got, err := midRead.Build(kiln); err != memory.ErrBriefUnavailable || len(got) != 0 {
				t.Fatalf("brief %v, %v", got, err)
			}
			calls = 0
			denyReopen(t, midRead, orig[idx].Citation)
		})
	}
	for _, n := range []int{0, 1, 3} {
		got, err := reader(selected()[:n]).Build(kiln)
		if err != nil || !slices.Equal(got, orig[:n]) {
			t.Fatalf("missing evidence: %v, %v", got, err)
		}
	}
	passed := selected()
	passed[1].Value = "passed"
	passed[1].NextStep = ""
	if got, err := reader(passed).Build(kiln); err != nil || len(got) != 4 || got[1].NextStep != "" || got[1].Value != "passed" {
		t.Fatalf("passed: %v, %v", got, err)
	}
	denyReopen(t, reader(passed), orig[1].Citation)
}
