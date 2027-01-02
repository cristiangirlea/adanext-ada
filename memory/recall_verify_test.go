package memory

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestRecallRequest(t *testing.T) {
	ctx := t.Context()
	f := fixtureRecall(t)
	f.add("hrn", "reported", "report", `{"final":"The archive export AX-17 processed 2 files","status":"done"}`)
	f.add("hrn", "reported", "report", `{"final":"How long does the archive export take?","status":"done"}`)
	f.add("hrn", "reported", "report", `{"final":"Maintenance takes ten minutes","status":"done"}`)
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"How long does the archive export take?", "how much does the archive export cost", "what percentage of archive exports failed"} {
		for _, search := range []bool{false, true} {
			got, err := f.search(ctx, q, search)
			if err != nil || got.Mode != "lexical" || got.Status != "no-answer" || len(got.Hits) > 0 {
				t.Errorf("%s: %v hits, %v", q, len(got.Hits), err)
			}
		}
	}
	for _, q := range []string{"how many files did the archive export process", "AX-17", "archive export"} {
		got, err := f.Search(ctx, q)
		if err != nil || len(got.Hits) == 0 {
			t.Errorf("%s: %v %v", q, got, err)
		}
	}
}

func TestRecallSupportBeforeLimit(t *testing.T) {
	f := fixtureRecall(t)
	f.add("hrn", "reported", "report", `{"final":"Archive export `+strings.Repeat("café ", 90)+`lasts twelve minutes","status":"done"}`)
	for i := 0; i < 8; i++ {
		f.add("hrn", "reported", "report", fmt.Sprintf(`{"final":"Archive export archive export ticket AX-%d","status":"done"}`, i))
	}
	if err := f.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := f.Search(t.Context(), "how long does archive export take")
	if err != nil || len(got.Hits) != 1 {
		t.Fatalf("%d hits, %v", len(got.Hits), err)
	}
	h := got.Hits[0]
	if h.Sequence != 1 || !utf8.ValidString(h.Text) || !strings.Contains(h.Text, "twelve minutes") || h.Check != nil {
		t.Fatal(h)
	}
	full, err := f.Open(t.Context(), h.Ref)
	if err != nil || !strings.HasPrefix(full.Text, "Archive export") {
		t.Fatal(full, err)
	}
}

func TestRecallFactRules(t *testing.T) {
	for _, tc := range []struct{ q, yes, no string }{
		{"How many backups were retained?", "Kept twenty copies", "Backup AX-17 was retained"},
		{"how many changes in v2.4", "A single change", "How many changes in v2.4?"},
		{"how many cores", "8 cores", "Installed v2.4"},
		{"how many files were processed", "Ticket 17, processed 8 files", "Files tracked in ticket 17"},
		{"how many files were processed", "Ticket seventeen, processed eight files", "Files tracked in ticket seventeen"},
		{"how many files were processed", "Two files were processed", "Files tracked in version two"},
		{"how many seconds did the export take", "It took 500ms", "Processed 20 metres of tape"},
		{"how often does the export run", "Runs every 20 minutes", "Runs for 20 minutes"},
		{"how often does the export run", "Runs every night", "Checks every file"},
		{"how often do we update the ticket", "We update the ticket daily", "Ticket 12"},
		{"how long before closing the issue", "Close the issue immediately", "Issue 47"},
		{"what percentage of the time do we reopen the ticket", "We reopen the ticket half the time.", "Ticket 12"},
		{"what is the price of an adult ticket", "Price of an adult ticket: zero.", "Ticket 12"},
		{"how many seconds before retry", "Delay 500ms", "Retry after 3 failures"},
		{"how long is the span", "The span is 20 metres", "See section 20"},
		{"how often does the alarm sound", "Each month at noon", "Each alarm is loud"},
		{"how often is the log checked", "Check daily", "See issue 12"},
		{"what percentage of calls fail", "Failures at 2.5%", "Two calls timed out"},
		{"how much did entry cost", "Admission was free", "Meter 20"},
		{"what is the price of admission", "Admission costs €9", "Entry 9"},
		{"how much do we pay", "We pay 35 USD", "Invoice AX-35"},
	} {
		f := requestedFact(tc.q)
		if f == nil {
			t.Fatal(tc.q)
		}
		pair := make([]ranked, 2)
		pair[0].row.Text, pair[1].row.Text = tc.no, tc.yes
		got := f.filter(pair)
		if len(got) != 1 || got[0].row.Text != tc.yes || got[0].witness == 0 {
			t.Errorf("%s: %+v", tc.q, got)
		}
	}
	for _, q := range []string{"AX-17", "how to pay", "why do prices change", "cost of admission", "how much safer is the bridge", "how longhand works", "how long-term storage works"} {
		if requestedFact(q) != nil {
			t.Errorf("unexpected restriction for %s", q)
		}
	}
}

func TestRecallFactConflict(t *testing.T) {
	f := fixtureRecall(t)
	for _, text := range []string{"Archive export files tracked in ticket 17", "Archive export files tracked in issue 17 " + strings.Repeat("details ", 50) + "processed 8 files"} {
		f.add("ada", "decision", "export", strings.Replace(adaGoal, "Fix lookup AX-17", text, 1))
	}
	if err := f.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := f.Search(t.Context(), "how many files did the archive export process")
	if err != nil || got.Status != "conflict" || len(got.Conflicts) != 1 || len(got.Hits) != 1 || !strings.Contains(got.Hits[0].Text, "8 files") {
		t.Fatal(got, err)
	}
}

func TestRecallRequestPunctuation(t *testing.T) {
	f := fixtureRecall(t)
	f.add("hrn", "reported", "report", `{"final":"Archive export processed 20 metres of tape","status":"done"}`)
	if err := f.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, query := range []string{"How many seconds: archive export?", "How often: archive export processing?"} {
		got, err := f.Search(t.Context(), query)
		if err != nil || got.Status != "no-answer" || len(got.Hits) != 0 {
			t.Errorf("%s: %v %v", query, got, err)
		}
	}
}

func TestRecallWrittenIdentifier(t *testing.T) {
	f := fixtureRecall(t)
	f.add("hrn", "reported", "report", `{"final":"Archive export ticket seventeen, `+strings.Repeat("details ", 50)+`processed eight files","status":"done"}`)
	f.add("hrn", "reported", "report", `{"final":"Archive export files tracked in ticket seventeen","status":"done"}`)
	f.add("hrn", "reported", "report", `{"final":"Archive export files tracked in version two","status":"done"}`)
	if err := f.Sync(t.Context()); err != nil {
		t.Fatal(err)
	}
	got, err := f.Search(t.Context(), "how many files did the archive export process")
	if err != nil || len(got.Hits) != 1 || !strings.Contains(got.Hits[0].Text, "eight files") {
		t.Fatal(got, err)
	}
}

func TestRecallTicketFacts(t *testing.T) {
	for _, tc := range []struct{ query, text string }{
		{"What percentage of the time do we reopen the ticket?", "We reopen the ticket half the time."},
		{"What is the price of an adult ticket?", "Price of an adult ticket: zero."},
	} {
		f := fixtureRecall(t)
		f.add("hrn", "reported", "report", `{"final":"`+tc.text+`","status":"done"}`)
		if err := f.Sync(t.Context()); err != nil {
			t.Fatal(err)
		}
		got, err := f.Search(t.Context(), tc.query)
		if err != nil || got.Status != "evidence" || len(got.Hits) != 1 || got.Hits[0].Text != tc.text {
			t.Errorf("%s: %v %v", tc.query, got, err)
		}
	}
}
