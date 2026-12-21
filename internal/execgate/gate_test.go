package execgate

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestJudge(t *testing.T) {
	cases := []struct {
		code   int
		stderr string
		past   bool
		want   Outcome
	}{
		{125, "adanext-exec: refused: rule git-push\n", false, Refused},
		{125, "the command's own text\n", false, Ran},
		{125, "adanext-exec: refused\nthe command wrote after it\n", false, Ran},
		{124, "", true, TimedOut},
		{124, "", false, Ran},
		{126, "adanext-exec: the binary runs elevated\r\n", false, NotRun},
		{121, "adanext-exec run: --timeout: bad duration\n", false, NotRun},
		{127, "adanext-exec: program not found\n", false, NotRun},
		{120, "adanext-exec: the audit cannot be written\n", false, After},
		{3, "adanext-exec: something\n", false, Ran},
	}
	for _, c := range cases {
		if got, _ := Judge(c.code, c.stderr, c.past); got != c.want {
			t.Errorf("Judge(%d, %q, %t) = %q, want %q", c.code, c.stderr, c.past, got, c.want)
		}
	}
}

func TestCommandRefusals(t *testing.T) {
	if _, err := (Gate{}).Command(nil, nil, Options{}); err == nil {
		t.Fatal("an empty command was accepted")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (Gate{Path: exe, Policy: "policy.json"}).Command([]string{"x"}, nil, Options{}); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("a relative policy: %v", err)
	}
	if err := (Gate{Path: exe, Policy: "policy.json"}).Check(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "absolute") {
		t.Fatalf("a relative policy in the check: %v", err)
	}
	if runtime.GOOS == "windows" {
		for _, ext := range []string{".bat", ".CMD"} {
			batch := filepath.Join(t.TempDir(), "adanext-exec"+ext)
			if err := os.WriteFile(batch, []byte("@echo off"), 0700); err != nil {
				t.Fatal(err)
			}
			if _, err := (Gate{Path: batch}).Command([]string{"x"}, nil, Options{}); err == nil || !strings.Contains(err.Error(), "batch file") {
				t.Fatalf("%s: %v", ext, err)
			}
		}
	}
}
