// Package gatetest is a fake adanext-exec for tests: the test binary, copied under the gate's
// name, acts as the gate as its policy file says.
package gatetest

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/internal/egress"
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
	if len(args) > 0 && args[0] == "egress" {
		return fakeEgress(args[1:])
	}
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

// Modes of the gate's egress proxy, written to the gate's folder as egress-mode.
const (
	OldEgress      = "old"      // a gate without egress
	EgressEnds     = "ends"     // says it listens, then ends
	EgressSilent   = "silent"   // listens without saying so
	EgressStubborn = "stubborn" // ignores a request to stop
)

// fakeEgress is the gate's egress proxy: Ada's own proxy, with an audit line when it listens and
// the gate's refusal lines. It ends when asked to stop.
func fakeEgress(args []string) int {
	data, _ := os.ReadFile(filepath.Join(filepath.Dir(os.Args[0]), "egress-mode"))
	mode := string(data)
	if mode == OldEgress {
		fmt.Fprintln(os.Stderr, `adanext-exec: unknown command "egress"`)
		return 121
	}
	if mode == EgressStubborn {
		signal.Ignore(os.Interrupt, syscall.SIGTERM)
	}
	var listen, audit string
	var hosts []string
	for i := 0; i+1 < len(args); i += 2 {
		switch args[i] {
		case "--listen":
			listen = args[i+1]
		case "--audit-dir":
			audit = args[i+1]
		case "--host":
			hosts = append(hosts, args[i+1])
		default:
			return 121
		}
	}
	l, err := net.Listen("tcp", listen)
	if err != nil {
		fmt.Fprintln(os.Stderr, "adanext-exec:", err)
		return 126
	}
	if audit != "" {
		line := fmt.Sprintf(`{"kind":"connection","address":%q,"outcome":"listening"}`+"\n", l.Addr().String())
		if err := os.MkdirAll(audit, 0700); err != nil {
			return 126
		}
		f, err := os.OpenFile(filepath.Join(audit, time.Now().UTC().Format("2006-01-02")+".jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		if err != nil {
			return 126
		}
		f.WriteString(line)
		f.Close()
	}
	if mode != EgressSilent {
		fmt.Println(egress.ReadyLine + l.Addr().String() + " for " + strings.Join(hosts, " "))
	}
	if mode == EgressEnds {
		fmt.Fprintln(os.Stderr, "adanext-exec: the proxy failed (test)")
		return 1
	}
	ctx, stop := context.Background(), func() {}
	if mode != EgressStubborn {
		ctx, stop = signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	}
	defer stop()
	// A test that fails to end it does not leave it holding the port for good.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := (&egress.Proxy{Hosts: hosts, Log: os.Stderr}).Serve(ctx, l); err != nil {
		return 1
	}
	return 0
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
