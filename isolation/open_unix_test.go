//go:build unix

package isolation

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

func TestReadAtMostDoesNotWaitOnAFIFO(t *testing.T) {
	dir := t.TempDir()
	// As if the work swapped a file for a FIFO after the folder was listed.
	if err := syscall.Mkfifo(filepath.Join(dir, "day.jsonl"), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	type result struct {
		data []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		data, _, err := readAtMost(root, "day.jsonl", 10)
		done <- result{data, err}
	}()
	select {
	case got := <-done:
		if got.err != nil || got.data != nil {
			t.Fatalf("%q, %v", got.data, got.err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("readAtMost waited for a FIFO's writer")
	}
}
