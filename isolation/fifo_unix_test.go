//go:build unix

package isolation

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/internal/execgate"
)

func TestRemoveSkipsAFIFOInTheAudit(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	rt := filepath.Join(dir, "docker")
	if err := os.WriteFile(rt, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	r, err := Settings{Mode: Container, Image: "alpine", Runtime: rt, Gate: filepath.Join(dir, "gate")}.Prepare(execgate.Gate{Policy: filepath.Join(dir, "policy.json")}, dir, state, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	argv, err := r.Gate.Wrap([]string{gatePath, "run"})
	if err != nil {
		t.Fatal(err)
	}
	audit := filepath.Join(state, argv[slices.Index(argv, "--name")+1], "adanext-exec", "audit")
	if err := os.MkdirAll(audit, 0700); err != nil {
		t.Fatal(err)
	}
	// A FIFO the work planted is skipped as not a regular file, never opened.
	if err := syscall.Mkfifo(filepath.Join(audit, "2026-12-04.jsonl"), 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- r.Remove() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Remove hung on a FIFO in the audit")
	}
}

func TestRemoveKeepsTheRestAfterAnUnreadableFile(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root reads any file")
	}
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	rt := filepath.Join(dir, "docker")
	if err := os.WriteFile(rt, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	r, err := Settings{Mode: Container, Image: "alpine", Runtime: rt, Gate: filepath.Join(dir, "gate")}.Prepare(execgate.Gate{Policy: filepath.Join(dir, "policy.json")}, dir, state, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	argv, err := r.Gate.Wrap([]string{gatePath, "run"})
	if err != nil {
		t.Fatal(err)
	}
	audit := filepath.Join(state, argv[slices.Index(argv, "--name")+1], "adanext-exec", "audit")
	if err := os.MkdirAll(audit, 0700); err != nil {
		t.Fatal(err)
	}
	// The work can make a file the gate's user cannot read; the gate's own file must still be kept.
	if err := os.WriteFile(filepath.Join(audit, "2026-12-01.jsonl"), []byte("{}\n"), 0); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(audit, "2026-12-02.jsonl"), []byte("{\"gate\":true}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.Remove(); err == nil || !strings.Contains(err.Error(), "read the gate's audit") {
		t.Fatalf("an unreadable audit file was not reported: %v", err)
	}
	if kept, err := os.ReadFile(filepath.Join(state, "adanext-exec", "audit", "2026-12-02.jsonl")); err != nil || string(kept) != "{\"gate\":true}\n" {
		t.Fatalf("kept %q, %v", kept, err)
	}
}
