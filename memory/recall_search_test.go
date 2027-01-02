package memory

import (
	"strings"
	"testing"
)

func TestRecallSupport(t *testing.T) {
	f := fixtureRecall(t)
	f.add("ada", "objective", "lookup", adaGoal)
	f.add("hrn", "reported", "report", `{"final":"Inspect queue depth first and fix retries","status":"done"}`)
	f.add("hrn", "reported", "report", `{"final":"Restarted workers before clearing logs","status":"done"}`)
	f.add("hrn", "reported", "report", `{"final":"Repair invoice retries","status":"done"}`)
	ctx := t.Context()
	if err := f.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"queue capacity limit", "what is the queue depth limit", "where did the search logic move", "AX-18", "retry budget"} {
		got, err := f.Search(ctx, q)
		if err != nil || got.Status != "no-answer" || len(got.Hits) != 0 {
			t.Errorf("%s: %v %v", q, got, err)
		}
	}
	for q, want := range map[string]uint64{
		"AX-17": 1, "lookup": 1,
		"queue depth": 2, "depth of the queue": 2, "what retries did we fix": 2, "queues": 2,
		"restarting the worker": 3, "clear logs": 3, "work planned for restarting the workers": 3,
		"workers for asynchronous jobs": 3, "repair billing reattempts": 4, "restore the failed invoice process": 4,
	} {
		got, err := f.Search(ctx, q)
		if err != nil || got.Mode != "lexical" || len(got.Hits) != 1 || got.Hits[0].Sequence != want {
			t.Errorf("%s: %v %v", q, got, err)
		}
	}
	if got, err := f.Search(ctx, "retry"); err != nil || len(got.Hits) != 2 {
		t.Fatal(got, err)
	}
	if got, err := f.Search(ctx, "AX-17"); err != nil || len(got.Hits) != 1 || !strings.Contains(got.Hits[0].Text, "AX-17") {
		t.Fatal(got, err)
	}
}

func TestRecallInflectionDirections(t *testing.T) {
	for _, pair := range [][2]string{{"queue", "queued"}, {"cache", "caching"}, {"retry", "retried"}} {
		for i, q := range pair {
			f := fixtureRecall(t)
			want := pair[1-i]
			f.add("ada", "objective", "example", strings.Replace(adaGoal, "Fix lookup AX-17", want, 1))
			f.add("ada", "objective", "foreign", adaGoal)
			if err := f.Sync(t.Context()); err != nil {
				t.Fatal(err)
			}
			got, err := f.Search(t.Context(), q)
			if err != nil || len(got.Hits) != 1 || got.Hits[0].Text != want {
				t.Errorf("%q want %q got %v %v", q, want, got, err)
			}
		}
	}
}
