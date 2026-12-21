package desktop

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/learn"
	"github.com/cristiangirlea/adanext-ada/memory"
	"github.com/cristiangirlea/adanext-ada/schedule"
)

func (f *fixture) act(path string, body map[string]any, want int) string {
	f.t.Helper()
	status, text := f.request(f.client, "POST", "/api/"+path, body, nil)
	if status != want {
		f.t.Fatalf("%s = %d %s, want %d", path, status, text, want)
	}
	return text
}

func TestEveryActionNeedsASignInAndThisPage(t *testing.T) {
	f := start(t, loopback)
	fact, err := f.store.AddFact("owner", "likes tea", "test")
	if err != nil {
		t.Fatal(err)
	}
	job, err := schedule.Store{Memory: f.store}.Add(schedule.Job{Name: "backup", Spec: "every 1h", Kind: "prompt", Prompt: "hi"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	code, err := f.store.OfferPairing(memory.Pairing{Channel: "echo", Chat: "room", Sender: "bob", Name: "Bob"})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.Link("echo", "carol", "owner"); err != nil {
		t.Fatal(err)
	}
	// Those that name a real record would change something if they were let through.
	bodies := map[string]map[string]any{
		"pair": {"code": code}, "unpair": {"id": linkID(memory.Link{Channel: "echo", Sender: "carol"})},
		"jobs/enable": {"id": job.ID, "enabled": false}, "jobs/remove": {"id": job.ID},
		"facts/add": {"text": "likes coffee"}, "facts/remove": {"id": fact.ID},
		"proposals/keep": {"id": "A"}, "proposals/reject": {"id": "A"},
		"talk/say": {"text": "/hold"}, "talk/answer": {"id": "A", "approve": true}, "talk/dismiss": {"id": "A"},
	}
	signedIn := f.browser()
	f.signIn(signedIn)
	for path := range f.server.data.actions() {
		body, ok := bodies[path]
		if !ok {
			t.Errorf("no request for %s", path)
		}
		if status, _ := f.request(f.client, "POST", "/api/"+path, body, nil); status != 401 {
			t.Errorf("%s without a sign-in = %d", path, status)
		}
		foreign := func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:1") }
		if status, _ := f.request(signedIn, "POST", "/api/"+path, body, foreign); status != 403 {
			t.Errorf("%s from another page = %d", path, status)
		}
		if status, _ := f.request(signedIn, "GET", "/api/"+path, body, nil); status == 200 {
			t.Errorf("%s changes records on a read", path)
		}
	}
	if facts, err := f.store.ReadFacts("owner"); err != nil || len(facts) != 1 || facts[0].ID != fact.ID {
		t.Fatal("facts changed", facts, err)
	}
	if jobs, err := (schedule.Store{Memory: f.store}).List(); err != nil || len(jobs) != 1 || !jobs[0].Enabled {
		t.Fatal("jobs changed", jobs, err)
	}
	if _, ok := f.store.Resolve("echo", "bob"); ok {
		t.Fatal("paired without permission")
	}
	if held, err := f.store.DelegationHeld("owner", "cli", "desktop"); err != nil || held {
		t.Fatal("a message was taken without permission", err)
	}
	if _, ok := f.store.Resolve("echo", "carol"); !ok {
		t.Fatal("unpaired without permission")
	}
}

func TestAnActionMayOutlastTheWriteLimit(t *testing.T) {
	f := start(t, loopback)
	slow := func(action) (string, error) { time.Sleep(300 * time.Millisecond); return "Rejected.", nil }
	server := httptest.NewUnstartedServer(f.server.act("slow", slow))
	server.Config.WriteTimeout = 50 * time.Millisecond
	server.Start()
	defer server.Close()
	resp, err := server.Client().Post(server.URL, "application/json", strings.NewReader("{}"))
	if err != nil {
		t.Fatal("the answer was lost: ", err)
	}
	defer resp.Body.Close()
	if body, err := io.ReadAll(resp.Body); err != nil || !strings.Contains(string(body), "Rejected.") {
		t.Fatal(string(body), err)
	}
	if !strings.Contains(f.logged(), "desktop slow: Rejected.") {
		t.Fatal("the change is not in the log", f.logged())
	}
}

func TestActionFaultStaysInTheLog(t *testing.T) {
	f := start(t, loopback)
	f.signIn(f.client)
	if err := os.WriteFile(filepath.Join(f.dir, "pairing.json"), []byte("broken"), 0600); err != nil {
		t.Fatal(err)
	}
	if text := f.act("pair", map[string]any{"code": "ABCDEF"}, 500); strings.Contains(text, "invalid") || !strings.Contains(text, "Ada's log") {
		t.Fatal("the fault reached the page", text)
	}
	if !strings.Contains(f.logged(), "desktop pair: ") {
		t.Fatal("the fault is not in the log", f.logged())
	}
}

func TestDamagedDecisionRecordIsAFault(t *testing.T) {
	f := start(t, loopback)
	f.signIn(f.client)
	const session = "20260101T000000-ABCDEFGHIJKLMNOPQRSTUVWXYZ"
	now := time.Now().UTC()
	id, missing := strings.Repeat("A", 26), strings.Repeat("Z", 26)
	f.write("learning/owner.json", map[string]any{"reviewed": map[string]int{session: 1},
		"proposals": []learn.Proposal{{ID: id, Kind: "fact", Text: "x", Session: session, Messages: []int{0}, Status: "pending", Created: now}}})
	f.write("learning/.intent-owner.json", map[string]any{"id": missing, "action": "reject", "at": now})
	if text := f.act("proposals/reject", map[string]any{"id": id}, 500); strings.Contains(text, missing) {
		t.Fatal(text)
	}
	if !strings.Contains(f.logged(), missing) {
		t.Fatal("the fault is not in the log", f.logged())
	}
}

func TestRefusalIsEscaped(t *testing.T) {
	f := start(t, loopback)
	f.signIn(f.client)
	path := f.server.act("refuse", func(action) (string, error) { return "", memory.Refusal("no \u202e") })
	w := httptest.NewRecorder()
	path(w, httptest.NewRequest("POST", "/", strings.NewReader("{}")))
	if body := w.Body.String(); w.Code != 409 || strings.Contains(body, "\u202e") || !strings.Contains(body, "no ") {
		t.Fatal(w.Code, body)
	}
}

func TestPairAndUnpair(t *testing.T) {
	f := start(t, loopback)
	f.signIn(f.client)
	sender := "bob\u202e"
	code, err := f.store.OfferPairing(memory.Pairing{Channel: "echo", Chat: "room", Sender: sender, Name: "Bob"})
	if err != nil {
		t.Fatal(err)
	}
	f.act("pair", map[string]any{"code": "WRONG1"}, 409)
	if _, ok := f.store.Resolve("echo", sender); ok {
		t.Fatal("a wrong code paired someone")
	}
	if text := f.act("pair", map[string]any{"code": " " + strings.ToLower(code) + " "}, 200); strings.Contains(text, sender) {
		t.Fatal("hidden character in the answer", text)
	}
	if user, ok := f.store.Resolve("echo", sender); !ok || user != "owner" {
		t.Fatal("not paired", user)
	}
	f.act("pair", map[string]any{"code": code}, 409)

	var view pairingsView
	f.get("/api/pairings", &view)
	if len(view.Paired) != 1 || view.Paired[0].ID == "" {
		t.Fatalf("paired = %+v", view.Paired)
	}
	f.act("unpair", map[string]any{"id": "other"}, 409)
	f.act("unpair", map[string]any{"id": view.Paired[0].ID}, 200)
	if _, ok := f.store.Resolve("echo", sender); ok {
		t.Fatal("still paired")
	}
	f.act("unpair", map[string]any{"id": view.Paired[0].ID}, 409)
}

func TestManageJobs(t *testing.T) {
	f := start(t, loopback)
	f.signIn(f.client)
	jobs := schedule.Store{Memory: f.store}
	job, err := jobs.Add(schedule.Job{Name: "backup", Spec: "every 1h", Kind: "prompt", Prompt: "hi"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	enabled := func() bool {
		t.Helper()
		list, err := jobs.List()
		if err != nil || len(list) != 1 {
			t.Fatal(list, err)
		}
		return list[0].Enabled
	}
	f.act("jobs/enable", map[string]any{"id": job.ID, "enabled": false}, 200)
	if enabled() {
		t.Fatal("still on")
	}
	f.act("jobs/enable", map[string]any{"id": job.ID}, 409)
	if enabled() {
		t.Fatal("a request without a state turned the job on")
	}
	f.act("jobs/enable", map[string]any{"id": job.ID, "enabled": true}, 200)
	if !enabled() {
		t.Fatal("still off")
	}
	f.act("jobs/remove", map[string]any{"id": "other"}, 409)
	f.act("jobs/remove", map[string]any{"id": job.ID}, 200)
	if list, err := jobs.List(); err != nil || len(list) != 0 {
		t.Fatal(list, err)
	}
}

func TestManageFacts(t *testing.T) {
	f := start(t, loopback)
	f.signIn(f.client)
	f.act("facts/add", map[string]any{"text": " likes tea "}, 200)
	f.act("facts/add", map[string]any{"text": "two\nlines"}, 409)
	f.act("facts/add", map[string]any{"text": strings.Repeat("x", maxActionBody)}, 400)
	f.act("facts/add", map[string]any{"text": "x", "user": "guest"}, 400)
	facts, err := f.store.ReadFacts("owner")
	if err != nil || len(facts) != 1 || facts[0].Text != "likes tea" || facts[0].Source != "desktop" {
		t.Fatalf("facts = %+v, %v", facts, err)
	}
	theirs, err := f.store.AddFact("guest", "likes coffee", "test")
	if err != nil {
		t.Fatal(err)
	}
	f.act("facts/remove", map[string]any{"id": theirs.ID}, 409)
	f.act("facts/remove", map[string]any{"id": facts[0].ID}, 200)
	if facts, err = f.store.ReadFacts("owner"); err != nil || len(facts) != 0 {
		t.Fatal(facts, err)
	}
}

func TestDecideProposals(t *testing.T) {
	f := start(t, loopback)
	f.signIn(f.client)
	now := time.Now().UTC()
	id := func(letter string) string { return strings.Repeat(letter, 26) }
	const session, run = "20260101T000000-ABCDEFGHIJKLMNOPQRSTUVWXYZ", "20260101-000000-abcdef"
	fact := func(letter string, outside bool) learn.Proposal {
		return learn.Proposal{ID: id(letter), Kind: "fact", Text: "fact " + letter, Session: session, Messages: []int{0}, Outside: outside, Status: "pending", Created: now}
	}
	repo := t.TempDir()
	skill := learn.Skill{Name: "go-tests", Description: "Run the tests", Body: "Step one"}
	items := []learn.Proposal{fact("A", false), fact("B", true), fact("C", false),
		{ID: id("D"), Kind: "skill", Skill: &skill, Text: fmt.Sprintf("skill %q for %s: %s", skill.Name, filepath.Base(repo), skill.Description), Repo: repo, SourceRuns: []string{run}, Messages: []int{}, Outside: true, Status: "pending", Created: now}}
	f.write("learning/owner.json", map[string]any{"proposals": items, "reviewed": map[string]int{session: 1}, "skill_reviewed_runs": map[string]bool{run: true}})

	f.act("proposals/keep", map[string]any{"id": id("A")}, 200)
	// Text that came from outside needs the owner to say so, as with the command.
	f.act("proposals/keep", map[string]any{"id": id("B")}, 409)
	f.act("proposals/keep", map[string]any{"id": id("B"), "outside": true}, 200)
	f.act("proposals/reject", map[string]any{"id": id("C")}, 200)
	f.act("proposals/keep", map[string]any{"id": id("C")}, 409)
	// A skill needs a measurement that found it better.
	f.act("proposals/keep", map[string]any{"id": id("D"), "outside": true}, 409)

	facts, err := f.store.ReadFacts("owner")
	if err != nil || len(facts) != 2 || facts[0].Text != "fact A" || facts[1].Text != "fact B" {
		t.Fatalf("facts = %+v, %v", facts, err)
	}
	var waiting []proposalView
	f.get("/api/proposals", &waiting)
	if len(waiting) != 1 || waiting[0].ID != id("D") {
		t.Fatalf("waiting = %+v", waiting)
	}
}

func TestDecideKnowledgeAndOtherUsersProposals(t *testing.T) {
	f := start(t, loopback)
	f.signIn(f.client)
	const session, run = "20260101T000000-ABCDEFGHIJKLMNOPQRSTUVWXYZ", "20260101-000000-abcdef"
	now := time.Now().UTC()
	mine, theirs := strings.Repeat("A", 26), strings.Repeat("B", 26)
	draft := "learning/knowledge/" + mine + ".json"
	f.write("learning/owner.json", map[string]any{"reviewed": map[string]int{}, "reviewed_runs": map[string]bool{run: true},
		"proposals": []learn.Proposal{{ID: mine, Kind: "knowledge", Text: "note", Draft: draft, SourceRuns: []string{run}, Messages: []int{}, Status: "pending", Created: now}}})
	f.write("learning/guest.json", map[string]any{"reviewed": map[string]int{session: 1},
		"proposals": []learn.Proposal{{ID: theirs, Kind: "fact", Text: "x", Session: session, Messages: []int{0}, Status: "pending", Created: now}}})

	if text := f.act("proposals/keep", map[string]any{"id": mine}, 409); !strings.Contains(text, "ada learn keep") {
		t.Fatal(text)
	}
	f.act("proposals/keep", map[string]any{"id": theirs}, 409)
	f.act("proposals/reject", map[string]any{"id": theirs}, 409)
	for user, id := range map[string]string{"owner": mine, "guest": theirs} {
		if items, err := f.server.data.Learn.Pending(user); err != nil || len(items) != 1 || items[0].ID != id {
			t.Fatal(user, items, err)
		}
	}
}

func TestDecideMeasuredSkills(t *testing.T) {
	f := start(t, loopback)
	f.signIn(f.client)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "gitconfig"))
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	repo, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	git := func(args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", repo, "-c", "user.name=Test", "-c", "user.email=t@localhost", "-c", "core.autocrlf=false"}, args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	git("init", "-q", "-b", "main")
	git("commit", "--allow-empty", "-qm", "base")
	base := git("rev-parse", "HEAD")
	skill := learn.Skill{Name: "go-tests", Description: "Run the tests", Body: "Step one"}
	path := filepath.Join(repo, ".claude", "skills", skill.Name)
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "SKILL.md"), []byte("---\nname: go-tests\ndescription: \"Run the tests\"\n---\n\nStep one\n"), 0600); err != nil {
		t.Fatal(err)
	}
	git("add", ".")
	git("commit", "-qm", "skill")
	commit := git("rev-parse", "HEAD")
	keep, left := strings.Repeat("A", 26), strings.Repeat("B", 26)
	branch := func(id string) string { return "ada/skill-" + strings.ToLower(id) }
	git("branch", branch(keep))
	git("switch", "-qc", branch(left)) // a checked-out branch is left behind
	now, run := time.Now().UTC(), "20260101-000000-abcdef"
	proposal := func(id string) learn.Proposal {
		return learn.Proposal{ID: id, Kind: "skill", Skill: &skill, Text: fmt.Sprintf("skill %q for %s: %s", skill.Name, filepath.Base(repo), skill.Description),
			Repo: repo, SourceRuns: []string{run}, Messages: []int{}, Outside: true, Status: "pending", Created: now,
			Measure: &learn.Measurement{Verdict: "better", Reason: "more passed", Base: base, Commit: commit, Branch: branch(id), Eval: "e1", BaselineEval: "e0", SpecSHA256: strings.Repeat("a", 64), At: now}}
	}
	f.write("learning/owner.json", map[string]any{"proposals": []learn.Proposal{proposal(keep), proposal(left)}, "reviewed": map[string]int{}, "skill_reviewed_runs": map[string]bool{run: true}})
	learnStore := learn.Store{Memory: f.store, Roots: []string{repo}}
	act := func(path, decision, id string) string {
		t.Helper()
		w := httptest.NewRecorder()
		change := func(a action) (string, error) { return Data{Owner: "owner", Learn: learnStore}.decide(a, decision) }
		f.server.act(path, change)(w, httptest.NewRequest("POST", "/", strings.NewReader(fmt.Sprintf(`{"id":%q,"outside":true}`, id))))
		if w.Code != 200 {
			t.Fatal(w.Code, w.Body, f.logged())
		}
		return w.Body.String()
	}
	if text := act("proposals/keep", "keep", keep); !strings.Contains(text, "Kept. Merge branch "+branch(keep)) {
		t.Fatal(text)
	}
	if text := act("proposals/reject", "reject", left); !strings.Contains(text, "Rejected. Left branch "+branch(left)) {
		t.Fatal(text)
	}
}
