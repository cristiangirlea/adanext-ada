package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrintErrorEscapes(t *testing.T) {
	bad := errors.New("bad\x1b[2J" + rlo + "\nfake line")
	second := errors.New("two\x1b]0;t\x07" + rlo + "\nmore")
	badLine := "bad" + bs + "x1b[2J" + bs + "u202e" + bs + "nfake line"
	secondLine := "two" + bs + "x1b]0;t" + bs + "a" + bs + "u202e" + bs + "nmore"
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"single", bad, badLine + "\n"},
		{"joined", errors.Join(bad, second), badLine + "\n" + secondLine + "\n"},
		{"nested join", errors.Join(errors.Join(bad, second), errors.New("third")), badLine + "\n" + secondLine + "\nthird\n"},
		{"wrapped join", fmt.Errorf("context: %w", errors.Join(bad, second)), "context: " + badLine + bs + "n" + secondLine + "\n"},
		{"two verbs", fmt.Errorf("%w for session %s: %w", second, "s1", bad), secondLine + " for session s1: " + badLine + "\n"},
	} {
		var out bytes.Buffer
		printError(&out, tc.err)
		if out.String() != tc.want {
			t.Errorf("%s: printError = %q, want %q", tc.name, out.String(), tc.want)
		}
	}
}

func TestMainPrintsEscapedError(t *testing.T) {
	config := filepath.Join(t.TempDir(), "missing\x1b[2J"+rlo+"x\ny", "settings.json")
	cmd := exec.Command(os.Args[0], "ada-run-main", "sessions", "-config", config)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("exit = %v, stderr = %q", err, stderr.String())
	}
	got := stderr.String()
	if stdout.Len() != 0 || strings.Count(got, "\n") != 1 || !strings.HasSuffix(got, "\n") || strings.ContainsAny(got, "\x1b"+rlo) || !strings.Contains(got, "missing"+bs+"x1b[2J"+bs+"u202ex"+bs+"ny") {
		t.Fatalf("stdout = %q, stderr = %q", stdout.String(), got)
	}
}

type nilParts struct{}

func (nilParts) Error() string   { return "x\ny" }
func (nilParts) Unwrap() []error { return []error{nil} }

func TestPrintErrorNilPartStaysOneLine(t *testing.T) {
	var out bytes.Buffer
	printError(&out, nilParts{})
	if want := "x" + bs + "ny\n"; out.String() != want {
		t.Fatalf("printError = %q, want %q", out.String(), want)
	}
}
