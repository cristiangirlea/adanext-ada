// Package gatetest is a fake adanext-exec for tests: the test binary, copied under the gate's
// name, acts as the gate as its policy file says.
package gatetest

import (
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/internal/execgate"
)

// Modes a fake gate's policy file can hold.
const (
	Allow    = "allow"    // runs the command, ending it with 124 at its timeout
	Refuse   = "refuse"   // refuses every command with 125
	Old      = "old"      // answers check with another protocol version
	Unusable = "unusable" // answers check with an error, as for a policy it cannot use
	NotRun   = "notrun"   // cannot contain the command: 126
	Hang     = "hang"     // runs the command and ignores the timeout
)

// Main acts as the gate when the running binary is the copy Install made; call it first in TestMain.
func Main() {
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == "adanext-exec" {
		os.Exit(fake(os.Args[1:]))
	}
}

func fake(args []string) int {
	var policy, timeout string
	var argv []string
	for i := 1; i < len(args); i++ {
		switch args[i] {
		case "--policy":
			policy, i = args[i+1], i+1
		case "--timeout":
			timeout, i = args[i+1], i+1
		case "--agent", "--session":
			i++
		case "--":
			argv = args[i+1:]
			i = len(args)
		}
	}
	data, _ := os.ReadFile(policy)
	mode := string(data)
	os.WriteFile(policy+".args", []byte(strings.Join(args, "\n")), 0600)
	switch args[0] {
	case "check":
		io.Copy(io.Discard, os.Stdin)
		switch mode {
		case Old:
			fmt.Println(`{"version":"adanext-exec/0","decision":"allow"}`)
		case Unusable:
			fmt.Println(`{"version":"adanext-exec/1","error":"the policy cannot be used: test"}`)
			return 125
		default:
			fmt.Println(`{"version":"adanext-exec/1","decision":"allow"}`)
		}
		return 0
	case "run":
	default:
		return 121
	}
	switch mode {
	case Refuse:
		fmt.Fprintln(os.Stderr, "adanext-exec: refused: rule ada-test (the test policy)")
		return 125
	case NotRun:
		fmt.Fprintln(os.Stderr, "adanext-exec: the command cannot be contained (test)")
		return 126
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		fmt.Fprintln(os.Stderr, "adanext-exec:", err)
		return 126
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	limit, _ := time.ParseDuration(timeout)
	if mode == Hang {
		limit = time.Hour
	}
	select {
	case <-done:
		return cmd.ProcessState.ExitCode()
	case <-time.After(limit):
		// The real gate prints nothing for a timeout; the caller kills what is left of the tree.
		return 124
	}
}

// Install copies the test binary in as the gate, with a policy file holding mode.
func Install(t *testing.T, mode string) *execgate.Gate {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "adanext-exec")
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	data, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0700); err != nil {
		t.Fatal(err)
	}
	policy := filepath.Join(dir, "policy")
	if err := os.WriteFile(policy, []byte(mode), 0600); err != nil {
		t.Fatal(err)
	}
	return &execgate.Gate{Path: path, Policy: policy}
}

// Args is what the gate was last called with, one argument a line.
func Args(t *testing.T, g *execgate.Gate) string {
	t.Helper()
	data, err := os.ReadFile(g.Policy + ".args")
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
