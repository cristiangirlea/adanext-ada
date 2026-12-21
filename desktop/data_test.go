package desktop

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/approval"
	"github.com/cristiangirlea/adanext-ada/learn"
	"github.com/cristiangirlea/adanext-ada/schedule"
)

func (f *fixture) write(path string, value any) {
	f.t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		f.t.Fatal(err)
	}
	path = filepath.Join(f.dir, path)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		f.t.Fatal(err)
	}
}

func TestProposalsShowWhatWaitsAndChangeNothing(t *testing.T) {
	f := start(t, loopback)
	f.signIn(f.client)
	now := time.Now().UTC()
	id := func(letter string) string { return strings.Repeat(letter, 26) }
	const session, run = "20260101T000000-ABCDEFGHIJKLMNOPQRSTUVWXYZ", "20260101-000000-abcdef"
	state := func(items ...learn.Proposal) map[string]any {
		return map[string]any{"proposals": items, "reviewed": map[string]int{session: 1}, "reviewed_runs": map[string]bool{run: true}, "skill_reviewed_runs": map[string]bool{run: true}}
	}
	fact := func(letter, text string) learn.Proposal {
		return learn.Proposal{ID: id(letter), Kind: "fact", Text: text, Session: session, Messages: []int{0}, Status: "pending", Created: now}
	}
	outside, old := fact("A", "likes tea\u202e"), fact("D", "decided")
	outside.Outside = true
	old.Status, old.Decided = "rejected", now
	repo := t.TempDir()
	skill := learn.Skill{Name: "go-tests", Description: "Run the tests", Body: "Step one\nStep two"}
	measure := &learn.Measurement{Verdict: "worse", Reason: "slower\u202e", Base: strings.Repeat("a", 40), Commit: strings.Repeat("b", 40), Branch: "ada/skill-" + strings.ToLower(id("B")), SpecSHA256: strings.Repeat("c", 64), Eval: "eval", BaselineEval: "base", At: now}
	f.write("learning/owner.json", state(outside,
		learn.Proposal{ID: id("B"), Kind: "skill", Skill: &skill, Measure: measure, Text: fmt.Sprintf("skill %q for %s: %s", skill.Name, filepath.Base(repo), skill.Description), Repo: repo, SourceRuns: []string{run}, Messages: []int{}, Outside: true, Status: "pending", Created: now},
		learn.Proposal{ID: id("C"), Kind: "knowledge", Text: "uses Go", Draft: "learning/knowledge/" + id("C") + ".json", SourceRuns: []string{run}, Messages: []int{}, Status: "pending", Created: now},
		old,
	))
	f.write("learning/guest.json", state(fact("E", "someone else's")))
	// Reading must not finish a decision that was interrupted.
	f.write("learning/.intent-owner.json", map[string]any{"id": id("A"), "action": "reject", "at": now})

	before := snapshot(t, filepath.Join(f.dir, "learning"))
	var items []proposalView
	f.get("/api/proposals", &items)
	if len(items) != 3 || items[0].Text != `likes tea\u202e` || !items[0].Outside || !strings.Contains(items[1].Text, "Run the tests") || items[1].Detail != skill.Body || items[1].Verdict != `worse: slower\u202e` || items[2].Kind != "knowledge" {
		t.Fatalf("proposals = %+v", items)
	}
	if after := snapshot(t, filepath.Join(f.dir, "learning")); after != before {
		t.Fatalf("the page changed the learning files:\n%s\n%s", before, after)
	}
}

func snapshot(t *testing.T, dir string) string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var all strings.Builder
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasSuffix(e.Name(), ".json") {
			fmt.Fprintln(&all, e.Name(), string(data))
		}
	}
	return all.String()
}

func TestRunsAndApprovalsAreRecentAndTheOwners(t *testing.T) {
	f := start(t, loopback)
	f.signIn(f.client)
	now := time.Now().UTC()
	f.write("schedule/jobs.json", []schedule.Job{{ID: "job", Name: "backup", Kind: "script\u202e", Spec: "every 1h", Argv: []string{"copy"}, Hosts: []string{"example.invalid", "b\u202e.example.invalid"}, Budget: schedule.Budget{MaxIterations: 1, Timeout: time.Minute}, Created: now}})
	var lines strings.Builder
	for i := range recent + 5 {
		data, err := json.Marshal(schedule.Run{Job: "removed-job", Started: now, Finished: now, Status: "ok", Output: fmt.Sprintf("run %d\x1b[2J", i)})
		if err != nil {
			t.Fatal(err)
		}
		lines.Write(append(data, '\n'))
	}
	if err := os.WriteFile(filepath.Join(f.dir, "schedule", "runs.jsonl"), []byte(lines.String()), 0600); err != nil {
		t.Fatal(err)
	}
	status, raw := f.request(f.client, "GET", "/api/jobs", nil, nil)
	var jobs jobsView
	if err := json.Unmarshal([]byte(raw), &jobs); status != 200 || err != nil {
		t.Fatal(status, err, raw)
	}
	if len(jobs.Jobs) != 1 || jobs.Jobs[0].Kind != `script\u202e` || !slices.Equal(jobs.Jobs[0].Hosts, []string{"example.invalid", `b\u202e.example.invalid`}) {
		t.Fatalf("jobs = %+v", jobs.Jobs)
	}
	if len(jobs.Runs) != recent || jobs.Runs[0].Output != fmt.Sprintf(`run %d\x1b[2J`, recent+4) || jobs.Runs[0].Job != "removed-job" {
		t.Fatalf("%d runs, first %+v", len(jobs.Runs), jobs.Runs[0])
	}

	session, err := f.store.NewSession("owner", "cli", "local", "owner")
	if err != nil {
		t.Fatal(err)
	}
	for i := range recent + 5 {
		user := "owner"
		if i == recent+4 {
			user = "guest"
		}
		at := now.Add(time.Duration(i) * time.Second)
		request := approval.Request{ID: fmt.Sprint(i), User: user, Session: session.ID, Tool: "t", Effect: "write", Summary: "s", Created: at, Expires: at.Add(time.Minute)}
		if err := approval.Log(f.dir).Record(request, approval.Decision{By: "cli", At: at, Reason: "denied"}); err != nil {
			t.Fatal(err)
		}
	}
	var approvals []approvalView
	f.get("/api/approvals", &approvals)
	if len(approvals) != recent || approvals[0].ID != fmt.Sprint(recent+3) {
		t.Fatalf("%d approvals, first %+v", len(approvals), approvals[0])
	}
}

func TestEmptyRecordsAreEmptyLists(t *testing.T) {
	f := start(t, loopback)
	f.signIn(f.client)
	for _, path := range []string{"facts", "proposals", "approvals"} {
		if _, body := f.request(f.client, "GET", "/api/"+path, nil, nil); strings.TrimSpace(body) != "[]" {
			t.Errorf("%s = %s", path, body)
		}
	}
}
