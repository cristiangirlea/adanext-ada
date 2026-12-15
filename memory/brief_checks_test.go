package memory_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/cristiangirlea/adanext-ada/memory"
)

func orderedCheck(run, topic, value string, order uint64) memory.OrderedCheck {
	return memory.OrderedCheck{Order: order, Evidence: memory.BriefEvidence{
		Approved: true, Value: value,
		Source: memory.BriefSource{Scope: kiln, Kind: memory.CheckOutcome, RunID: run, Topic: topic},
	}}
}

func ExampleSelectBriefChecks() {
	// In a host, reload current permissions, scope and ordered checks on each call.
	read := memory.ProjectBriefReader(func() (memory.BriefSelection, bool) {
		checks := []memory.OrderedCheck{
			orderedCheck("run-9", "export", "passed", 9),
			orderedCheck("run-10", "export", "failed", 10),
			orderedCheck("run-10", "lint", "", 10),
		}
		selected, err := memory.SelectBriefChecks(kiln, nil, checks)
		if err != nil {
			return memory.BriefSelection{}, false
		}
		return memory.BriefSelection{Scope: kiln, Records: selected.Records}, true
	})
	claims, err := read.Build(kiln)
	if err != nil {
		panic(err)
	}
	for _, claim := range claims {
		source := claim.Citation.Source
		fmt.Println(source.RunID, source.Topic, claim.Value)
	}
	// Output:
	// run-10 export failed
}

func TestCurrentBriefFailure(t *testing.T) {
	older := orderedCheck("run-9", "export", "passed", 1)
	later := orderedCheck("run-10", "export", "failed", 2)
	later.Evidence.NextStep = "Inspect quoting"
	// A plain reader still omits a conflict between two supposedly current checks.
	if got, err := reader([]memory.BriefEvidence{later.Evidence, older.Evidence}).Build(kiln); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	for _, checks := range [][]memory.OrderedCheck{{later, older}, {older, later, later}} {
		want := slices.Clone(checks)
		result, err := memory.SelectBriefChecks(kiln, nil, checks)
		if err != nil || !slices.Equal(result.Records, []memory.BriefEvidence{later.Evidence}) || !slices.Equal(checks, want) {
			t.Fatal(result, err)
		}
		claims, err := reader(result.Records).Build(kiln)
		if err != nil || len(claims) != 1 || claims[0].Value != "failed" || claims[0].NextStep != "Inspect quoting" || claims[0].Citation.Source != later.Evidence.Source {
			t.Fatal(claims, err)
		}
	}
}

func TestBriefCheckTiesAndGaps(t *testing.T) {
	old := orderedCheck("prior", "a", "failed", 1)
	old.Evidence.NextStep = "No longer current"
	now := orderedCheck("new", "a", "passed", 2)
	other := orderedCheck("other", "a", "passed", 2)
	different := orderedCheck("third", "a", "failed", 2)
	suggestion := different
	suggestion.Evidence.NextStep = "New suggestion"
	missing := orderedCheck("new", "a", "", 2)
	for _, tc := range []struct {
		name   string
		checks []memory.OrderedCheck
		want   memory.BriefCheckSelection
	}{
		{"empty", nil, memory.BriefCheckSelection{}},
		{"new pass", []memory.OrderedCheck{old, now}, memory.BriefCheckSelection{Records: []memory.BriefEvidence{now.Evidence}}},
		{"equivalent", []memory.OrderedCheck{old, other, now, other}, memory.BriefCheckSelection{Records: []memory.BriefEvidence{now.Evidence}}},
		{"later missing", []memory.OrderedCheck{old, missing, missing}, memory.BriefCheckSelection{Unresolved: []string{"a"}}},
		{"missing and known", []memory.OrderedCheck{old, missing, now}, memory.BriefCheckSelection{Conflicting: []string{"a"}}},
		{"opposites", []memory.OrderedCheck{old, now, different, now}, memory.BriefCheckSelection{Conflicting: []string{"a"}}},
		{"disputed suggestion", []memory.OrderedCheck{old, different, suggestion}, memory.BriefCheckSelection{Conflicting: []string{"a"}}},
		{"later result clears conflict", []memory.OrderedCheck{now, different, orderedCheck("last", "a", "passed", 3)}, memory.BriefCheckSelection{Records: []memory.BriefEvidence{orderedCheck("last", "a", "passed", 3).Evidence}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for range 2 {
				got, err := memory.SelectBriefChecks(kiln, nil, tc.checks)
				if err != nil || !reflect.DeepEqual(got, tc.want) {
					t.Fatalf("got %+v (%v), want %+v", got, err, tc.want)
				}
				slices.Reverse(tc.checks)
			}
		})
	}
}

func TestBriefCheckVerificationHistory(t *testing.T) {
	change := selected()[0]
	run, topic := change.Source.RunID, change.Source.Topic
	pass := orderedCheck("other", topic, "passed", 2)
	for _, status := range []string{"failed", ""} {
		blocked := orderedCheck(run, topic, status, 1)
		for _, checks := range [][]memory.OrderedCheck{{blocked, pass}, {blocked, orderedCheck(run, topic, "passed", 1), pass}} {
			for range 2 {
				result, err := memory.SelectBriefChecks(kiln, []memory.BriefEvidence{change}, checks)
				if err != nil || !slices.Equal(result.Records, []memory.BriefEvidence{pass.Evidence}) {
					t.Fatal(result, err)
				}
				slices.Reverse(checks)
			}
		}
	}
	for _, check := range []memory.OrderedCheck{orderedCheck(run, "other", "failed", 1), orderedCheck("other", topic, "failed", 1), orderedCheck(run, topic, "passed", 1)} {
		result, err := memory.SelectBriefChecks(kiln, []memory.BriefEvidence{change}, []memory.OrderedCheck{check})
		if err != nil || !slices.Contains(result.Records, change) {
			t.Fatal(result, err)
		}
	}
}

func TestBriefCheckTopics(t *testing.T) {
	var checks []memory.OrderedCheck
	for _, topic := range []string{"z", "a"} {
		checks = append(checks,
			orderedCheck("older", topic, "passed", 1),
			orderedCheck("latest", topic, "", 2),
			orderedCheck("latest", topic+"-disputed", "passed", 2),
			orderedCheck("latest", topic+"-disputed", "failed", 2),
			orderedCheck("latest", topic+"-current", "passed", 2))
	}
	want := memory.BriefCheckSelection{
		Records:    []memory.BriefEvidence{orderedCheck("latest", "a-current", "passed", 2).Evidence, orderedCheck("latest", "z-current", "passed", 2).Evidence},
		Unresolved: []string{"a", "z"}, Conflicting: []string{"a-disputed", "z-disputed"},
	}
	got, err := memory.SelectBriefChecks(kiln, nil, checks)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, err)
	}
	if got, err := reader([]memory.BriefEvidence{checks[1].Evidence}).Build(kiln); got != nil || err != memory.ErrBriefUnavailable {
		t.Fatal(got, err)
	}
}

func TestBriefCheckScopeAndLimits(t *testing.T) {
	ok := orderedCheck("first", "build", "passed", 1)
	other := orderedCheck("first", "build", "failed", 2)
	checks := []memory.OrderedCheck{ok}
	for _, edit := range []func(*memory.BriefEvidence){
		func(e *memory.BriefEvidence) { e.Approved = false },
		func(e *memory.BriefEvidence) { e.Source.Scope.User = "other" },
		func(e *memory.BriefEvidence) { e.Source.Scope.TenantID = "other" },
		func(e *memory.BriefEvidence) { e.Source.Scope.ProjectID = "other" },
		func(e *memory.BriefEvidence) { e.Source.Scope.Revision = "other" },
	} {
		row := other
		edit(&row.Evidence)
		checks = append(checks, row)
	}
	result, err := memory.SelectBriefChecks(kiln, []memory.BriefEvidence{checks[1].Evidence, checks[2].Evidence}, checks)
	if err != nil || !slices.Equal(result.Records, []memory.BriefEvidence{ok.Evidence}) {
		t.Fatal(result, err)
	}
	invalid := func(scope memory.BriefScope, records []memory.BriefEvidence, rows ...memory.OrderedCheck) {
		t.Helper()
		got, err := memory.SelectBriefChecks(scope, records, rows)
		if err != memory.ErrBriefUnavailable || !reflect.DeepEqual(got, memory.BriefCheckSelection{}) {
			t.Fatal(got, err)
		}
	}
	invalid(memory.BriefScope{}, nil, ok)
	invalid(kiln, nil, ok, orderedCheck("first", "lint", "passed", 2))
	invalid(kiln, []memory.BriefEvidence{ok.Evidence}, ok)
	bad := selected()[0]
	bad.Sequence = 0
	invalid(kiln, []memory.BriefEvidence{bad}, ok)
	for _, edit := range []func(*memory.OrderedCheck){
		func(c *memory.OrderedCheck) { c.Order = 0 },
		func(c *memory.OrderedCheck) { c.Evidence.Sequence = 1 },
		func(c *memory.OrderedCheck) { c.Evidence.Source.Topic = "" },
		func(c *memory.OrderedCheck) { c.Evidence.Source.RunID = "" },
		func(c *memory.OrderedCheck) { c.Evidence = selected()[0] },
		func(c *memory.OrderedCheck) { c.Evidence.Source.Path = "other" },
		func(c *memory.OrderedCheck) { c.Evidence.Value = "unknown" },
		func(c *memory.OrderedCheck) { c.Evidence.NextStep = strings.Repeat("x", 4097) },
		func(c *memory.OrderedCheck) { c.Evidence.Value = ""; c.Evidence.NextStep = "hidden" },
		func(c *memory.OrderedCheck) { c.Evidence.Value = ""; c.Evidence.Source.FileDigest[0] = 1 },
	} {
		row := orderedCheck("prior", "build", "failed", 1)
		edit(&row)
		invalid(kiln, nil, orderedCheck("latest", "build", "passed", 2), row)
	}
	rows := slices.Repeat([]memory.OrderedCheck{ok}, 256)
	if got, err := memory.SelectBriefChecks(kiln, nil, rows); err != nil || len(got.Records) != 1 {
		t.Fatal(got, err)
	}
	invalid(kiln, []memory.BriefEvidence{{}}, rows...)
	invalid(kiln, nil, append(rows, ok)...)
}

func TestOrderedBriefReopen(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	data := []byte("guide\n")
	if err := root.WriteFile("guide.md", data, 0600); err != nil {
		t.Fatal(err)
	}
	doc := memory.BriefEvidence{Approved: true, Source: memory.BriefSource{Scope: kiln, Kind: memory.MarkdownExcerpt, Topic: "doc", Path: "guide.md", FirstLine: 1, LastLine: 1, FileDigest: sha256.Sum256(data)}}
	checks := []memory.OrderedCheck{orderedCheck("one", "export", "failed", 1)}
	allowed, scope := true, kiln
	read := memory.ProjectBriefReader(func() (memory.BriefSelection, bool) {
		if !allowed {
			return memory.BriefSelection{}, false
		}
		selection, err := memory.SelectBriefChecks(scope, []memory.BriefEvidence{doc}, checks)
		return memory.BriefSelection{Scope: scope, Root: root, Records: selection.Records}, err == nil
	})
	claims, err := read.Build(kiln)
	if err != nil || len(claims) != 2 || claims[1].Value != "guide" {
		t.Fatal(claims, err)
	}
	citation := claims[0].Citation
	if got, err := read.Reopen(kiln, citation); err != nil || got != claims[0] {
		t.Fatal(got, err)
	}
	reject := func() {
		t.Helper()
		if got, err := read.Reopen(kiln, citation); err != memory.ErrBriefUnavailable || got != (memory.BriefClaim{}) {
			t.Fatal(got, err)
		}
	}
	allowed = false
	reject()
	allowed = true
	scope.Revision = "r3"
	reject()
	scope = kiln
	for _, status := range []string{"passed", "failed", ""} {
		checks = append(checks[:1], orderedCheck("two", "export", status, 2))
		reject()
	}
	checks = append(checks[:1], orderedCheck("another", "export", "passed", 1))
	reject()
}
