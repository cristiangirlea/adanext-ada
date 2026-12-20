package main

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"testing"
)

// runMain runs the real ada command in a subprocess and returns its stdout, stderr and exit status.
func runMain(t *testing.T, args ...string) (string, string, int) {
	t.Helper()
	cmd := exec.Command(os.Args[0], append([]string{"ada-run-main"}, args...)...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return stdout.String(), stderr.String(), 0
	case errors.As(err, &exit):
		return stdout.String(), stderr.String(), exit.ExitCode()
	}
	t.Fatal(args, err)
	return "", "", 0
}

func TestFlagErrorsPrintOneEscapedLine(t *testing.T) {
	bad := "x\x1b[2J" + rlo + "\ny"
	unknown := "flag provided but not defined: -x" + bs + "x1b[2J" + bs + "u202e" + bs + "ny\n"
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"sessions", "-" + bad}, unknown},
		{[]string{"learn", "list", "-" + bad}, unknown},
		{[]string{"schedule", "list", "-" + bad}, unknown},
		{[]string{"learn", "reject", "id", "-" + bad}, unknown},
		{[]string{"sessions", "-n", bad}, `invalid value "x` + bs + `x1b[2J` + bs + `u202e` + bs + `ny" for flag -n: parse error` + "\n"},
		{[]string{"learn", "propose", "-session", bad}, `invalid value "x` + bs + `x1b[2J` + bs + `u202e` + bs + `ny" for flag -session: invalid session ID` + "\n"},
	} {
		stdout, stderr, status := runMain(t, tc.args...)
		if status != 1 || stdout != "" || stderr != tc.want {
			t.Errorf("%q: status = %d, stdout = %q, stderr = %q, want stderr %q", tc.args, status, stdout, stderr, tc.want)
		}
	}
}

func TestHelpFlagPrintsUsage(t *testing.T) {
	config := "  -config string\n    \tsettings file\n"
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"sessions", "-h"}, "Usage of sessions:\n" + config + "  -n int\n    \tmaximum number of sessions (default 20)\n"},
		{[]string{"learn", "list", "-h"}, "Usage of learn list:\n  -all\n    \tinclude decided proposals\n" + config},
		{[]string{"schedule", "list", "-h"}, "Usage of schedule list:\n" + config},
		{[]string{"learn", "reject", "id", "-h"}, "Usage of learn reject:\n" + config},
	} {
		stdout, stderr, status := runMain(t, tc.args...)
		if status != 0 || stdout != tc.want || stderr != "" {
			t.Errorf("%q: status = %d, stdout = %q, stderr = %q, want stdout %q", tc.args, status, stdout, stderr, tc.want)
		}
	}
}
