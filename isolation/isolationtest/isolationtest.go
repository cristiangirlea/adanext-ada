// Package isolationtest is a fake container runtime for tests: the test binary, copied as docker,
// records each call and runs the command on the host with the container's paths mapped back
// through its bind mounts.
package isolationtest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// MissingImage is an image the fake runtime cannot find, as a runtime answers for a typo.
const MissingImage = "ada-test-missing-image"

// Main acts as the runtime when the running binary is the copy Install made; call it first in TestMain.
func Main() {
	if strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe") == "docker" {
		os.Exit(fake(os.Args[1:]))
	}
}

func record(kind string, args []string) {
	exe, _ := os.Executable()
	f, err := os.OpenFile(exe+"."+kind, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, "%s\n\n", strings.Join(args, "\n"))
}

func fake(args []string) int {
	if len(args) == 0 {
		return 125
	}
	record(args[0], args[1:])
	record(args[0]+"-env", os.Environ())
	exe, _ := os.Executable()
	if args[0] == "rm" {
		if _, err := os.Stat(exe + ".rm-fails"); err == nil {
			// The first container is gone, as one with --rm is; the others cannot be removed.
			fmt.Fprintln(os.Stderr, "Error response from daemon: No such container:", args[2])
			fmt.Fprintln(os.Stderr, "Error: the daemon is busy")
			return 1
		}
		return 0
	}
	if args[0] != "run" {
		return 0
	}
	if !strings.Contains(strings.Join(args, "\n"), "--pull\nnever") {
		fmt.Fprintln(os.Stderr, "docker: run without --pull never would fetch a missing image")
		return 125
	}
	mounts := map[string]string{}
	env := os.Environ()
	var dir string
	i := 1
	for ; i < len(args) && strings.HasPrefix(args[i], "--"); i++ {
		switch args[i] {
		case "--rm", "--read-only", "--interactive":
			continue
		case "--mount":
			var source, target string
			for _, part := range strings.Split(args[i+1], ",") {
				k, v, _ := strings.Cut(part, "=")
				switch k {
				case "source":
					source = v
				case "target":
					target = v
				}
			}
			mounts[target] = source
		case "--env":
			env = append(env, args[i+1])
		case "--workdir":
			dir = args[i+1]
		}
		i++
	}
	if i >= len(args) || args[i] == MissingImage {
		fmt.Fprintln(os.Stderr, "docker: Error response from daemon: no such image")
		return 125
	}
	argv := args[i+1:]
	targets := make([]string, 0, len(mounts))
	for t := range mounts {
		targets = append(targets, t)
	}
	// Longer targets first, so a mount inside another maps to its own source.
	sort.Slice(targets, func(a, b int) bool { return len(targets[a]) > len(targets[b]) })
	host := func(p string) string {
		for _, t := range targets {
			if p == t || strings.HasPrefix(p, t+"/") {
				return filepath.Join(mounts[t], filepath.FromSlash(strings.TrimPrefix(p, t)))
			}
		}
		return p
	}
	for j := range argv {
		argv[j] = host(argv[j])
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	cmd.Dir, cmd.Env = host(dir), env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		if exit, ok := err.(*exec.ExitError); ok {
			return exit.ExitCode()
		}
		fmt.Fprintln(os.Stderr, "docker:", err)
		return 127
	}
	return 0
}

// Install copies the test binary in as the runtime and returns its path.
func Install(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "docker")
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
	return path
}

// FailRemove makes the runtime at path fail every rm.
func FailRemove(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path+".rm-fails", nil, 0600); err != nil {
		t.Fatal(err)
	}
}

// Calls returns the arguments of each call of kind ("run" or "rm") the runtime at path received;
// kind "run-env" or "rm-env" returns the runtime's own environment for each call.
func Calls(t *testing.T, path, kind string) [][]string {
	t.Helper()
	data, err := os.ReadFile(path + "." + kind)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	var calls [][]string
	for _, call := range strings.Split(strings.TrimRight(string(data), "\n"), "\n\n") {
		if call != "" {
			calls = append(calls, strings.Split(call, "\n"))
		}
	}
	return calls
}
