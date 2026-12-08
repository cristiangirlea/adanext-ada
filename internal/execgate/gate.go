// Package execgate runs Ada's commands through the adanext-exec binary: its policy, timeout,
// whole-tree stop and audit line. There is no path that starts such a command without it.
package execgate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Protocol is the adanext-exec protocol version Ada speaks.
const Protocol = "adanext-exec/1"

// Gate names the adanext-exec binary and the policy it judges Ada's commands by.
type Gate struct {
	// Path is the binary, a name looked up in PATH or a path; empty means adanext-exec.
	Path string `json:"path"`
	// Policy is a policy file; empty means the gate's own default policy.
	Policy string `json:"policy"`
	// Wrap, when set, starts the gate inside another program, such as a container runtime: it
	// gets the gate's command line, with Path as the gate's path in there, and returns the one to run.
	Wrap func(gate []string) ([]string, error) `json:"-"`
	// PlainEnv leaves out the user's own gate folders, for a gate that runs as another account.
	PlainEnv bool `json:"-"`
}

// Options say who asked, for the audit line, and how long the command may run.
type Options struct {
	Session string
	Timeout time.Duration
}

// gateEnv are passed to the gate even when the command's environment leaves them out, so it finds
// the user's policy and audit directory.
var gateEnv = []string{"XDG_CONFIG_HOME", "XDG_STATE_HOME"}

// Binary returns the gate's absolute path on this computer.
func (g Gate) Binary() (string, error) {
	// The gate starts in the command's working directory, where a relative policy names another file.
	if g.Policy != "" && !filepath.IsAbs(g.Policy) {
		return "", fmt.Errorf("exec.policy must be an absolute path")
	}
	name := g.Path
	if name == "" {
		name = "adanext-exec"
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("adanext-exec is required to run commands and was not found (exec.path): %w", err)
	}
	if path, err = filepath.Abs(path); err != nil {
		return "", err
	}
	// Windows runs a batch file through cmd.exe, which would read the arguments again.
	if ext := strings.ToLower(filepath.Ext(path)); runtime.GOOS == "windows" && (ext == ".bat" || ext == ".cmd") {
		return "", fmt.Errorf("exec.path %s is a batch file; name the adanext-exec program", path)
	}
	return path, nil
}

// command returns the gate with args, started directly or through Wrap.
func (g Gate) command(ctx context.Context, args ...string) (*exec.Cmd, string, error) {
	if g.Wrap != nil {
		argv, err := g.Wrap(append([]string{g.Path}, args...))
		if err != nil {
			return nil, "", err
		}
		return exec.CommandContext(ctx, argv[0], argv[1:]...), g.Path, nil
	}
	path, err := g.Binary()
	if err != nil {
		return nil, "", err
	}
	return exec.CommandContext(ctx, path, args...), path, nil
}

func (g Gate) policyArgs() []string {
	if g.Policy == "" {
		return nil
	}
	return []string{"--policy", g.Policy}
}

// Check asks the gate for a decision on a harmless command, so a binary that is not the gate, speaks
// another protocol or cannot use the policy stops a command before it starts.
func (g Gate) Check(ctx context.Context, env []string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd, path, err := g.command(ctx, append([]string{"check", "--json"}, g.policyArgs()...)...)
	if err != nil {
		return err
	}
	cmd.Env = g.env(env)
	cmd.Stdin = strings.NewReader(`{"version":"` + Protocol + `","args":["ada-gate-check"]}`)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	cmd.WaitDelay = time.Second
	runErr := cmd.Run()
	var answer struct {
		Version  string `json:"version"`
		Decision string `json:"decision"`
		Error    string `json:"error"`
	}
	if err := json.Unmarshal(bytes.TrimSpace(stdout.Bytes()), &answer); err != nil || answer.Version != Protocol {
		return fmt.Errorf("%s does not answer %s: %s", path, Protocol, firstLine(stderr.String(), runErr))
	}
	if runErr != nil || answer.Decision == "" {
		return fmt.Errorf("adanext-exec cannot judge commands: %s", firstLine(answer.Error, runErr))
	}
	return nil
}

func firstLine(text string, err error) string {
	if line, _, _ := strings.Cut(strings.TrimSpace(text), "\n"); line != "" {
		return line
	}
	if err != nil {
		return err.Error()
	}
	return "no answer"
}

// Command returns a command that runs argv through the gate with the given environment.
func (g Gate) Command(argv []string, env []string, opts Options) (*exec.Cmd, error) {
	if len(argv) == 0 || argv[0] == "" {
		return nil, errors.New("no command to run")
	}
	args := []string{"run", "--agent", "ada"}
	if opts.Session != "" {
		args = append(args, "--session", opts.Session)
	}
	if opts.Timeout > 0 {
		args = append(args, "--timeout", opts.Timeout.String())
	}
	args = append(append(append(args, g.policyArgs()...), "--"), argv...)
	cmd, _, err := g.command(context.Background(), args...)
	if err != nil {
		return nil, err
	}
	cmd.Env = g.env(env)
	return cmd, nil
}

// Env returns env with what the gate itself needs from the user's environment, as every call to
// the gate gets it.
func (g Gate) Env(env []string) []string {
	return g.env(env)
}

func (g Gate) env(env []string) []string {
	if g.PlainEnv {
		return env
	}
	return withGateEnv(env)
}

func withGateEnv(env []string) []string {
	env = append([]string{}, env...)
	for _, name := range gateEnv {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	return env
}

// Outcome is what the gate's exit code says when the gate itself ended the command.
type Outcome string

const (
	Ran      Outcome = ""        // the code is the command's own
	Refused  Outcome = "refused" // the policy refused it, or asked and nobody approved
	TimedOut Outcome = "timeout" // it ran past its timeout and its tree was killed
	NotRun   Outcome = "not run" // the gate could not start, contain or audit it
	After    Outcome = "after"   // it ran, but the gate failed afterwards (output, audit or cleanup)
)

// Judge reads an exit code with the command's standard error. A gate code counts as the gate's only
// when its own message ends standard error, since the command may exit with the same code; a timeout
// prints no message, so 124 counts as one when the command ran at least its timeout.
func Judge(code int, stderr string, pastTimeout bool) (Outcome, string) {
	message := gateMessage(stderr)
	if code == 124 && pastTimeout {
		return TimedOut, message
	}
	if message == "" {
		return Ran, ""
	}
	switch code {
	case 125:
		return Refused, message
	case 121, 123, 126, 127:
		return NotRun, message
	case 120:
		return After, message
	}
	return Ran, ""
}

func gateMessage(stderr string) string {
	lines := strings.Split(strings.TrimRight(stderr, "\r\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "adanext-exec: ") || strings.HasPrefix(line, "adanext-exec run: ") {
			return line
		}
		return ""
	}
	return ""
}
