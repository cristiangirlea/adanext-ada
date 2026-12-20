package learn

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/memory"
)

// remeasure is a skill measured better once, and a repeat whose eval waits for stamp+".done".
type remeasure struct {
	f      *skillFixture
	p      Proposal
	first  *Measurement
	stamp  string
	done   chan error
	cancel context.CancelFunc
}

// setCandidateDate pins the dates of Ada's candidate commits: git gets no GIT_ variable from Ada's environment.
func setCandidateDate(t *testing.T, date string) {
	t.Helper()
	candidateEnv = []string{"GIT_AUTHOR_DATE=" + date, "GIT_COMMITTER_DATE=" + date}
	t.Cleanup(func() { candidateEnv = nil })
}

func measureBetter(t *testing.T, f *skillFixture, sameCommit bool) *remeasure {
	t.Helper()
	setCandidateDate(t, "2026-12-01T12:00:00Z")
	r := &remeasure{f: f, p: f.propose(t), done: make(chan error, 1)}
	first, err := f.MeasureSkill(t.Context(), "owner", r.p.ID, f.opts)
	if err != nil || first.Measure == nil || first.Measure.Verdict != "better" {
		t.Fatal(first.Measure, err)
	}
	r.first = first.Measure
	if testGit(t, f.repo, "rev-parse", r.first.Branch) != r.first.Commit {
		t.Fatal("first candidate branch missing")
	}
	if !sameCommit {
		// The repeat has the same tree and parent. Give it a distinct Git timestamp.
		setCandidateDate(t, "2026-12-01T12:00:01Z")
	}
	return r
}

// start runs the repeat until its eval waits, then checks it left the earlier candidate alone.
func (r *remeasure) start(t *testing.T, sameCommit bool, then string) {
	t.Helper()
	t.Setenv("HRN_TEST_SKILL_HELPER", "wait")
	t.Setenv("HRN_TEST_SKILL_WAIT_THEN", then)
	r.stamp = filepath.Join(r.f.dir, "ready")
	t.Setenv("HRN_TEST_SKILL_STAMP", r.stamp)
	ctx, cancel := context.WithCancel(t.Context())
	r.cancel = cancel
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		_, err := r.f.MeasureSkill(ctx, "owner", r.p.ID, r.f.opts)
		r.done <- err
	}()
	// The repeat must end before the fixture is torn down, even when the test fails early.
	t.Cleanup(func() { cancel(); <-finished })
	for until := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(r.stamp); err == nil {
			break
		}
		if time.Now().After(until) {
			t.Fatal("eval did not start")
		}
	}
	var op measureIntent
	data, err := os.ReadFile(filepath.Join(r.f.dir, "learning", measureJournal(r.p.ID)))
	if err != nil || json.Unmarshal(data, &op) != nil || op.Commit == "" || (op.Commit == r.first.Commit) != sameCommit {
		t.Fatalf("repeat commit %q, first %s, same %v: %v", op.Commit, r.first.Commit, sameCommit, err)
	}
	if testGit(t, r.f.repo, "rev-parse", r.first.Branch) != r.first.Commit {
		t.Fatal("earlier candidate branch moved during the repeat")
	}
}

func (r *remeasure) finish(t *testing.T) error {
	t.Helper()
	if err := os.WriteFile(r.stamp+".done", nil, 0600); err != nil {
		t.Fatal(err)
	}
	return <-r.done
}

func (r *remeasure) worktrees(t *testing.T) int {
	t.Helper()
	return strings.Count(testGit(t, r.f.repo, "worktree", "list", "--porcelain"), "worktree ")
}

func (r *remeasure) tip(t *testing.T) string {
	t.Helper()
	return testGit(t, r.f.repo, "branch", "--list", "--format=%(objectname)", r.first.Branch)
}

func (r *remeasure) journalGone(t *testing.T) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(r.f.dir, "learning", measureJournal(r.p.ID))); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("journal left: %v", err)
	}
}

// A repeat measurement that ends without a result leaves the earlier better result and its branch usable.
func TestFailedRemeasureKeepsEarlierCandidate(t *testing.T) {
	// Reproducible builds can pin the dates inherited by every git commit.
	t.Setenv("GIT_AUTHOR_DATE", "2026-03-10T12:23:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2026-03-10T12:23:00Z")
	for _, commit := range []string{"new", "same"} {
		for _, how := range []string{"failed", "canceled", "recovered", "canceled during finish"} {
			t.Run(commit+" commit "+how, func(t *testing.T) {
				f := newSkillFixture(t)
				same := commit == "same"
				r := measureBetter(t, f, same)
				switch how {
				case "failed":
					t.Setenv("HRN_TEST_SKILL_HELPER", "error")
					if _, err := f.MeasureSkill(t.Context(), "owner", r.p.ID, f.opts); err == nil {
						t.Fatal("failed eval accepted")
					}
				case "canceled":
					r.start(t, same, "error")
					r.cancel()
					if err := <-r.done; !errors.Is(err, context.Canceled) {
						t.Fatal(err)
					}
				case "canceled during finish":
					r.start(t, same, "worse")
					err := f.Memory.WithLearningFiles(func(root *os.Root) error {
						if err := os.WriteFile(r.stamp+".done", nil, 0600); err != nil {
							return err
						}
						// Wait for the finished outcome so cancellation cannot interrupt the eval.
						for until := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
							data, err := root.ReadFile(measureJournal(r.p.ID))
							var op measureIntent
							if err == nil && json.Unmarshal(data, &op) == nil && op.Outcome != nil {
								r.cancel()
								break
							}
							if time.Now().After(until) {
								t.Fatal("repeat outcome was not journaled")
							}
						}
						if err := <-r.done; !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "learning.lock") {
							t.Fatalf("measure error = %v", err)
						}
						return nil
					})
					if err != nil {
						t.Fatal(err)
					}
				case "recovered":
					r.start(t, same, "error")
					// The failed repeat cannot record its end, so recovery cleans up after it.
					err := f.Memory.WithLearningFiles(func(*os.Root) error {
						if err := r.finish(t); err == nil || !strings.Contains(err.Error(), "learning.lock") {
							t.Fatalf("measure error = %v", err)
						}
						return nil
					})
					if err != nil {
						t.Fatal(err)
					}
				}
				var notes []string
				f.Diagnose = func(s string) { notes = append(notes, s) }
				list, err := f.List("owner", true)
				if err != nil || len(list) != 1 || list[0].Measure == nil || *list[0].Measure != *r.first || len(notes) != 0 {
					t.Fatal("earlier result changed", list, err, notes)
				}
				if tip := r.tip(t); tip != r.first.Commit {
					t.Fatalf("earlier candidate branch at %q, want %s", tip, r.first.Commit)
				}
				if n := r.worktrees(t); n != 1 {
					t.Fatalf("%d worktrees", n)
				}
				r.journalGone(t)
				if _, err := f.Decide("owner", r.p.ID, "keep", true, time.Now()); err != nil {
					t.Fatal("keep refused after the failed repeat: ", err)
				}
			})
		}
	}
}

// Recovery still needs the outcome if the branch may have changed or clearing the journal failed.
func TestCanceledFinishRetainsRecoverableOutcome(t *testing.T) {
	for _, how := range []string{"apply started", "write failed"} {
		t.Run(how, func(t *testing.T) {
			f := newSkillFixture(t)
			r := measureBetter(t, f, false)
			r.start(t, false, "worse")
			err := f.Memory.WithLearningFiles(func(root *os.Root) error {
				if err := r.finish(t); err == nil || !strings.Contains(err.Error(), "learning.lock") {
					t.Fatalf("measure error = %v", err)
				}
				data, err := root.ReadFile(measureJournal(r.p.ID))
				if err != nil {
					return err
				}
				var op measureIntent
				if err := json.Unmarshal(data, &op); err != nil || op.Outcome == nil {
					t.Fatal("no outcome journaled", err)
				}
				write := func() error {
					if how == "write failed" {
						return os.ErrPermission
					}
					return memory.WriteJSON(root, measureJournal(r.p.ID), op)
				}
				err = op.cancelFinish(context.Canceled, how == "apply started", write)
				if how == "write failed" {
					if !errors.Is(err, os.ErrPermission) || !errors.Is(err, context.Canceled) {
						t.Fatalf("cancel error = %v", err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			list, err := f.List("owner", true)
			if err != nil || len(list) != 1 || list[0].Measure == nil || list[0].Measure.Verdict != "worse" || r.tip(t) != "" {
				t.Fatal("outcome not recovered", list, err)
			}
			r.journalGone(t)
		})
	}
}

// A repeat's result that cannot move or remove the candidate branch yet is saved once the branch is free.
func TestRemeasureWaitsForBusyBranch(t *testing.T) {
	for _, busy := range []string{"checked out", "locked"} {
		for _, verdict := range []string{"better", "worse"} {
			t.Run(busy+" "+verdict, func(t *testing.T) {
				f := newSkillFixture(t)
				r := measureBetter(t, f, false)
				r.start(t, false, verdict)
				var release func()
				if busy == "checked out" {
					// The owner looks at the earlier candidate in a checkout of their own.
					look := filepath.Join(t.TempDir(), "look")
					testGit(t, f.repo, "worktree", "add", "-q", look, r.first.Branch)
					release = func() { testGit(t, f.repo, "worktree", "remove", look) }
				} else {
					// Another git command holds the branch's ref lock.
					lock := filepath.Join(f.repo, ".git", "refs", "heads", filepath.FromSlash(r.first.Branch)+".lock")
					if err := os.WriteFile(lock, nil, 0600); err != nil {
						t.Fatal(err)
					}
					release = func() {
						if err := os.Remove(lock); err != nil {
							t.Fatal(err)
						}
					}
				}
				if err := r.finish(t); err == nil || !strings.Contains(err.Error(), "needs retry") {
					t.Fatalf("measure error = %v", err)
				}
				var notes []string
				f.Diagnose = func(s string) { notes = append(notes, s) }
				list, err := f.List("owner", true)
				if err != nil || *list[0].Measure != *r.first || len(notes) != 1 || !strings.Contains(notes[0], "Deferred") {
					t.Fatal("deferred step", list, err, notes)
				}
				if r.tip(t) != r.first.Commit {
					t.Fatal("busy branch changed")
				}
				// The repeat's worktree keeps its commit until the branch points at it.
				want := 2
				if busy == "checked out" {
					want = 3
				}
				if n := r.worktrees(t); n != want {
					t.Fatalf("%d worktrees while deferred, want %d", n, want)
				}
				release()
				notes = nil
				list, err = f.List("owner", true)
				m := list[0].Measure
				if err != nil || len(notes) != 0 || m == nil || m.Verdict != verdict || m.Commit == r.first.Commit {
					t.Fatal("result not saved once the branch was free", list, err, notes)
				}
				if tip := r.tip(t); verdict == "better" && tip != m.Commit || verdict == "worse" && tip != "" {
					t.Fatalf("branch at %q after a %s repeat", tip, verdict)
				}
				if n := r.worktrees(t); n != 1 {
					t.Fatalf("%d worktrees", n)
				}
				r.journalGone(t)
			})
		}
	}
}

// Keep waits for a running repeat; reject wins over it and removes the earlier candidate.
func TestDecideDuringRemeasure(t *testing.T) {
	f := newSkillFixture(t)
	r := measureBetter(t, f, false)
	r.start(t, false, "better")
	if _, err := f.Decide("owner", r.p.ID, "keep", true, time.Now()); err == nil || !strings.Contains(err.Error(), "being measured") {
		t.Fatal("keep during the repeat: ", err)
	}
	var notes []string
	f.Diagnose = func(s string) { notes = append(notes, s) }
	if _, err := f.Decide("owner", r.p.ID, "reject", false, time.Now()); err != nil {
		t.Fatal(err)
	}
	if r.tip(t) != "" || len(notes) != 0 {
		t.Fatal("earlier candidate branch left after reject", notes)
	}
	if err := r.finish(t); err == nil || !strings.Contains(err.Error(), "decided during measurement") {
		t.Fatalf("measure error = %v", err)
	}
	list, err := f.List("owner", true)
	if err != nil || list[0].Status != "rejected" || r.tip(t) != "" || r.worktrees(t) != 1 || len(notes) != 0 {
		t.Fatal(list, err, notes)
	}
	r.journalGone(t)
}

// Recovery never force-removes a checkout at the measurement path that another run or the owner made.
func TestRecoveryLeavesReplacedWorktree(t *testing.T) {
	f := newSkillFixture(t)
	r := measureBetter(t, f, false)
	r.start(t, false, "error")
	var op measureIntent
	err := f.Memory.WithLearningFiles(func(root *os.Root) error {
		if err := r.finish(t); err == nil || !strings.Contains(err.Error(), "learning.lock") {
			t.Fatalf("measure error = %v", err)
		}
		data, err := root.ReadFile(measureJournal(r.p.ID))
		if err != nil {
			return err
		}
		return json.Unmarshal(data, &op)
	})
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.dir, "learning", "skills", op.Work)
	testGit(t, f.repo, "worktree", "remove", "--force", dir)
	testGit(t, f.repo, "-c", "user.email=owner@localhost", "-c", "core.logAllRefUpdates=always", "worktree", "add", "-q", "--detach", dir, op.Base)
	work := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(work, []byte("unsaved"), 0600); err != nil {
		t.Fatal(err)
	}
	var notes []string
	f.Diagnose = func(s string) { notes = append(notes, s) }
	list, err := f.List("owner", true)
	if err != nil || *list[0].Measure != *r.first || len(notes) != 1 || !strings.Contains(notes[0], "changed outside Ada") {
		t.Fatal(list, err, notes)
	}
	if _, err := os.Stat(work); err != nil {
		t.Fatal("the other checkout's work was removed: ", err)
	}
	if r.tip(t) != r.first.Commit {
		t.Fatal("earlier candidate branch changed")
	}
}

// cancelLater is a request that is canceled from its second check on.
type cancelLater struct {
	context.Context
	checks int
}

func (c *cancelLater) Err() error {
	if c.checks++; c.checks > 1 {
		return context.Canceled
	}
	return nil
}

// A cancel drops a finished repeat's result while its branch step or cleanup is deferred, unless the branch step may have run.
func TestCancelDuringDeferredFinish(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	for _, deferred := range []string{"branch step", "cleanup", "cleanup deadline"} {
		t.Run(deferred, func(t *testing.T) {
			f := newSkillFixture(t)
			r := measureBetter(t, f, false)
			r.start(t, false, "better")
			// The finished repeat cannot record its end, so its outcome stays in the journal.
			err := f.Memory.WithLearningFiles(func(*os.Root) error {
				if err := r.finish(t); err == nil || !strings.Contains(err.Error(), "learning.lock") {
					t.Fatalf("measure error = %v", err)
				}
				return nil
			})
			if err != nil {
				t.Fatal(err)
			}
			// A held ref lock defers the branch step, here and in the recovery that runs first.
			lock := filepath.Join(f.repo, ".git", "refs", "heads", filepath.FromSlash(r.first.Branch)+".lock")
			if err := os.WriteFile(lock, nil, 0600); err != nil {
				t.Fatal(err)
			}
			var clean, request context.Context = t.Context(), &cancelLater{Context: t.Context()}
			switch deferred {
			case "cleanup":
				request = canceled
			case "cleanup deadline":
				clean = canceled
			}
			f.Diagnose = func(string) {}
			var dir string
			err = f.withUser("owner", func(tx *transaction) error {
				item, err := tx.find(r.p.ID)
				if err != nil {
					return err
				}
				data, err := tx.root.ReadFile(measureJournal(r.p.ID))
				if err != nil {
					return err
				}
				var op measureIntent
				if err := json.Unmarshal(data, &op); err != nil || op.Outcome == nil {
					t.Fatal("no outcome journaled", err)
				}
				dir = filepath.Join(f.dir, "learning", "skills", op.Work)
				if deferred == "cleanup" {
					testGit(t, f.repo, "worktree", "lock", dir)
				}
				return tx.applyMeasurement(clean, request, item, &op)
			})
			if err == nil || deferred == "branch step" && !errors.Is(err, context.Canceled) {
				t.Fatalf("apply error = %v", err)
			}
			if err := os.Remove(lock); err != nil {
				t.Fatal(err)
			}
			if deferred == "cleanup" {
				testGit(t, f.repo, "worktree", "unlock", dir)
			}
			var notes []string
			f.Diagnose = func(s string) { notes = append(notes, s) }
			list, err := f.List("owner", true)
			if err != nil || len(notes) != 0 {
				t.Fatal(list, err, notes)
			}
			m := list[0].Measure
			if deferred == "cleanup deadline" {
				// The branch step's result is unknown, so the next command saves the result.
				if m.Verdict != "better" || m.Commit == r.first.Commit || r.tip(t) != m.Commit {
					t.Fatal("unknown branch step not retried", m, r.tip(t))
				}
			} else if *m != *r.first || r.tip(t) != r.first.Commit {
				t.Fatal("canceled result recorded later", m, r.tip(t))
			}
			if r.worktrees(t) != 1 {
				t.Fatal("worktree left")
			}
			r.journalGone(t)
		})
	}
}

// Ada's own identity marks its measurement worktree even when the repository sets a committer.
func TestMeasureWithConfiguredCommitter(t *testing.T) {
	f := newSkillFixture(t)
	testGit(t, f.repo, "config", "committer.email", "someone@example.invalid")
	testGit(t, f.repo, "config", "committer.name", "Someone")
	r := measureBetter(t, f, false)
	t.Setenv("HRN_TEST_SKILL_HELPER", "same")
	var notes []string
	f.Diagnose = func(s string) { notes = append(notes, s) }
	got, err := f.MeasureSkill(t.Context(), "owner", r.p.ID, f.opts)
	if err != nil || got.Measure == nil || got.Measure.Verdict != "same" || len(notes) != 0 {
		t.Fatal(got.Measure, err, notes)
	}
	if r.tip(t) != "" || r.worktrees(t) != 1 {
		t.Fatal("repeat not cleaned up")
	}
	r.journalGone(t)
}
