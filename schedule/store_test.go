package schedule

import (
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/memory"
)

func TestConcurrentEditsAndInterruptedRunAppend(t *testing.T) {
	dir := t.TempDir()
	var group sync.WaitGroup
	for i := range 8 {
		m, err := memory.NewStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { m.Close() })
		group.Go(func() {
			_, err := (Store{m}).Add(Job{Name: fmt.Sprint(i), Kind: "prompt", Spec: "every 5m", Prompt: "report"}, time.Now())
			if err != nil {
				t.Error(err)
			}
		})
	}
	group.Wait()
	m, err := memory.NewStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	store := Store{m}
	jobs, err := store.List()
	if err != nil || len(jobs) != 8 {
		t.Fatal(jobs, err)
	}
	for i := range 5 {
		if i == 3 {
			err = m.WithScheduleFiles(func(root *os.Root) error {
				f, err := root.OpenFile("runs.jsonl", os.O_APPEND|os.O_WRONLY, 0600)
				if err != nil {
					return err
				}
				defer f.Close()
				_, err = f.WriteString("{")
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		if err = store.record(Run{Job: jobs[i].ID, Output: fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
	}
	runs, err := store.Runs(3)
	if err != nil || len(runs) != 3 {
		t.Fatal(runs, err)
	}
	for i, r := range runs {
		if r.Output != fmt.Sprint(4-i) {
			t.Fatal(runs)
		}
	}
	if runs, err = store.Runs(10); err != nil || len(runs) != 5 || runs[4].Output != "0" {
		t.Fatal("history shorter than asked", runs, err)
	}
}

// The history only grows, so a page must not read all of it to show the end.
func TestRunsReadsOnlyTheEnd(t *testing.T) {
	m, err := memory.NewStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	store := Store{m}
	if runs, err := store.Runs(3); err != nil || len(runs) != 0 {
		t.Fatal("no history", runs, err)
	}
	err = m.WithScheduleFiles(func(root *os.Root) error { return root.WriteFile("runs.jsonl", []byte("not a run\n"), 0600) })
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("x", 50<<10) // lines that cross the 64 KiB blocks
	for i := range 6 {
		if err := store.record(Run{Job: fmt.Sprint(i), Output: long}); err != nil {
			t.Fatal(err)
		}
	}
	runs, err := store.Runs(6)
	if err != nil || len(runs) != 6 {
		t.Fatal(len(runs), err)
	}
	for i, r := range runs {
		if r.Job != fmt.Sprint(5-i) || r.Output != long {
			t.Fatal("wrong run", i, r.Job, len(r.Output))
		}
	}
	if _, err := store.Runs(7); err == nil {
		t.Fatal("a broken line among the runs asked for must be reported")
	}
}
