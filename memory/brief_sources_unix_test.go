//go:build darwin || dragonfly || freebsd || linux || netbsd || openbsd

package memory_test

import (
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/memory"
)

func TestProjectBriefPipe(t *testing.T) {
	sel, read := sources(t)
	if err := syscall.Mkfifo(filepath.Join(sel.Root.Name(), "pipe.md"), 0600); err != nil {
		t.Fatal(err)
	}
	sel.Records[2].Source.Path = "pipe.md"
	done := make(chan error, 1)
	go func() {
		_, err := read.Build(kiln)
		done <- err
	}()
	select {
	case err := <-done:
		if err != memory.ErrBriefUnavailable {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waiting for a pipe writer")
	}
}
