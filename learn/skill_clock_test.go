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
)

// A wall clock that steps back, as a VM's clock can, must not turn a finished measurement into an unsafe journal.
func TestMeasureAfterClockStepsBack(t *testing.T) {
	for _, path := range []string{"direct", "recovered", "busy", "reject"} {
		t.Run(path, func(t *testing.T) {
			f := newSkillFixture(t)
			p := f.propose(t)
			// The proposal looks an hour newer than the clock now reads.
			err := f.withUser("owner", func(tx *transaction) error {
				item, err := tx.find(p.ID)
				if err != nil {
					return err
				}
				item.Created = item.Created.Add(time.Hour)
				return tx.save()
			})
			if err != nil {
				t.Fatal(err)
			}
			var notes []string
			f.Diagnose = func(s string) { notes = append(notes, s) }
			measured := func(list []Proposal) bool { return len(list) == 1 && list[0].Measure != nil }
			if path == "direct" {
				if _, err := f.MeasureSkill(t.Context(), "owner", p.ID, f.opts); err != nil {
					t.Fatal(err)
				}
			} else {
				t.Setenv("HRN_TEST_SKILL_HELPER", "wait")
				stamp := filepath.Join(f.dir, "ready")
				t.Setenv("HRN_TEST_SKILL_STAMP", stamp)
				ctx, cancel := context.WithCancel(t.Context())
				done, finished := make(chan error, 1), make(chan struct{})
				go func() {
					defer close(finished)
					_, err := f.MeasureSkill(ctx, "owner", p.ID, f.opts)
					done <- err
				}()
				// The measurement must end before the fixture is torn down, even when the test fails early.
				defer func() { cancel(); <-finished }()
				for until := time.Now().Add(20 * time.Second); ; time.Sleep(10 * time.Millisecond) {
					if _, err := os.Stat(stamp); err == nil {
						break
					}
					if time.Now().After(until) {
						t.Fatal("eval did not start")
					}
				}
				if path == "reject" {
					if _, err := f.Decide("owner", p.ID, "reject", false, time.Now().Add(2*time.Hour)); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(stamp+".done", nil, 0600); err != nil {
						t.Fatal(err)
					}
					if err := <-done; err == nil || !strings.Contains(err.Error(), "decided during measurement") {
						t.Fatalf("measure error = %v", err)
					}
				} else {
					// Holding the learning lock leaves the finished measurement to recovery.
					var op measureIntent
					err := f.Memory.WithLearningFiles(func(root *os.Root) error {
						if err := os.WriteFile(stamp+".done", nil, 0600); err != nil {
							return err
						}
						if err := <-done; err == nil || !strings.Contains(err.Error(), "learning.lock") {
							t.Fatalf("measure error = %v", err)
						}
						data, err := root.ReadFile(measureJournal(p.ID))
						if err != nil {
							return err
						}
						return json.Unmarshal(data, &op)
					})
					if err != nil {
						t.Fatal(err)
					}
					if path == "busy" {
						// The checkout is gone but Git still holds its locked registration.
						dir := filepath.Join(f.dir, "learning", "skills", op.Work)
						testGit(t, f.repo, "worktree", "lock", dir)
						if err := os.RemoveAll(dir); err != nil {
							t.Fatal(err)
						}
						defer func() {
							if _, err := os.Stat(op.Admin); !errors.Is(err, os.ErrNotExist) {
								t.Errorf("admin entry survived: %v", err)
							}
						}()
					}
				}
			}
			list, err := f.List("owner", true)
			if err != nil || len(list) != 1 || len(notes) != 0 || measured(list) == (path == "reject") {
				t.Fatal(list, err, notes)
			}
			if m := list[0].Measure; m != nil && (m.Verdict != "better" || m.At.Before(list[0].Created)) {
				t.Fatal("measurement", m, list[0].Created)
			}
			if path == "reject" && testGit(t, f.repo, "branch", "--list", "ada/*") != "" {
				t.Fatal("candidate branch left after reject")
			}
			if n := strings.Count(testGit(t, f.repo, "worktree", "list", "--porcelain"), "worktree "); n != 1 {
				t.Fatalf("%d worktrees", n)
			}
			if _, err := os.Stat(filepath.Join(f.dir, "learning", measureJournal(p.ID))); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("journal left: %v", err)
			}
			// A second load reads what recovery saved, not the proposal it updated in memory.
			if again, err := f.List("owner", true); err != nil || measured(again) != measured(list) || len(notes) != 0 {
				t.Fatal("not saved", again, err, notes)
			}
		})
	}
}
