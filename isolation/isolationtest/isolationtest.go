// Package isolationtest is a fake container runtime for tests: the test binary, copied as docker,
// records each call and runs the command on the host with the container's paths mapped back
// through its bind mounts.
package isolationtest

import (
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"
)

// FreePort is a loopback port free now, below every system's ephemeral range: a port the system
// handed out once can be handed to another test's connection before the proxy binds it.
func FreePort(t *testing.T) int {
	t.Helper()
	for range 100 {
		port := 20000 + rand.IntN(10000)
		if l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port)); err == nil {
			l.Close()
			return port
		}
	}
	t.Fatal("no free loopback port between 20000 and 30000")
	return 0
}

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
		if _, err := os.Stat(exe + ".rm-proxy-fails"); err == nil && strings.HasPrefix(args[len(args)-1], "ada-proxy-") {
			fmt.Fprintln(os.Stderr, "Error: the daemon is busy")
			return 1
		}
		if _, err := os.Stat(exe + ".rm-fails"); err == nil {
			// The first container is gone, as one with --rm is; the others cannot be removed.
			fmt.Fprintln(os.Stderr, "Error response from daemon: No such container:", args[2])
			fmt.Fprintln(os.Stderr, "Error: the daemon is busy")
			return 1
		}
		return 0
	}
	if step := failing(exe, args); step != "" {
		fmt.Fprintln(os.Stderr, "Error response from daemon: "+step+" failed")
		return 1
	}
	if args[0] == "version" {
		// A Docker Engine that gives internal networks no address on the host, or, for "old engine", one before.
		if _, err := os.Stat(exe + ".fails-old engine"); err == nil {
			fmt.Println("27.5.1")
		} else {
			fmt.Println("29.4.2")
		}
		return 0
	}
	if args[0] == "inspect" {
		if _, err := os.Stat(exe + ".fails-exited"); err == nil {
			fmt.Println("exited")
		} else {
			fmt.Println("running")
		}
		return 0
	}
	if args[0] == "logs" {
		// What the egress proxy said: its ready line, then whatever the test put in.
		for _, step := range []string{"not ready", "exited"} {
			if _, err := os.Stat(exe + ".fails-" + step); err == nil {
				// An exited proxy's last words show only from the second read on, as when it ends
				// between Ada's read of its log and of its state.
				if calls, err := os.ReadFile(exe + ".logs"); step == "exited" && err == nil && strings.Count(string(calls), "\n\n") > 1 {
					if data, err := os.ReadFile(exe + ".proxy-log"); err == nil {
						os.Stdout.Write(data)
					}
				}
				return 0
			}
		}
		fmt.Println("egress proxy ready on [::]:3128 for the job's hosts")
		if data, err := os.ReadFile(exe + ".proxy-log"); err == nil {
			os.Stdout.Write(data)
		}
		return 0
	}
	if args[0] == "network" {
		if len(args) > 1 && args[1] == "inspect" {
			// A subnet no host holds, or, for "host reachable", one this computer has an address in.
			subnet := "198.51.100.0/24"
			if _, err := os.Stat(exe + ".fails-host reachable"); err == nil {
				subnet = "127.0.0.0/8"
			}
			fmt.Printf(`[{"Name":%q,"IPAM":{"Config":[{"Subnet":%q}]}}]`+"\n", args[len(args)-1], subnet)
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
	if slices.Contains(args, "--detach") {
		// The egress proxy's container: it runs in the background, here not at all. The gate's
		// writes its first audit line into the folder mounted for it.
		for i := 0; i+1 < len(args); i++ {
			if source, ok := strings.CutSuffix(strings.TrimPrefix(args[i+1], "type=bind,source="), ",target=/var/lib/ada-gate"); args[i] == "--mount" && ok {
				audit := filepath.Join(source, "adanext-exec", "audit")
				if err := os.MkdirAll(audit, 0700); err != nil {
					fmt.Fprintln(os.Stderr, err)
					return 125
				}
				if err := os.WriteFile(filepath.Join(audit, "2026-01-01.jsonl"), []byte(`{"kind":"connection","outcome":"listening"}`+"\n"), 0600); err != nil {
					fmt.Fprintln(os.Stderr, err)
					return 125
				}
			}
		}
		return 0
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

// FailProxyRemove makes the runtime at path fail to remove an egress proxy, which stays running,
// until AllowProxyRemove.
func FailProxyRemove(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path+".rm-proxy-fails", nil, 0600); err != nil {
		t.Fatal(err)
	}
}

// AllowProxyRemove undoes FailProxyRemove.
func AllowProxyRemove(t *testing.T, path string) {
	t.Helper()
	if err := os.Remove(path + ".rm-proxy-fails"); err != nil {
		t.Fatal(err)
	}
}

// ProxyLog makes the runtime's egress proxy print text after its ready line.
func ProxyLog(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path+".proxy-log", []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

// Steps of starting the egress proxy that FailStep can make fail.
var EgressSteps = []string{"version", "old engine", "network create --internal", "host reachable", "network inspect", "network create", "run --detach", "network connect", "logs", "not ready", "exited"}

// FailStep makes the runtime at path fail one step of starting the egress proxy; "old engine"
// reports a Docker Engine before 28; "not ready" and "exited" make the proxy never say it listens,
// still running or ended; "host reachable" gives the job's network a subnet this computer has an
// address in.
func FailStep(t *testing.T, path, step string) {
	t.Helper()
	if err := os.WriteFile(path+".fails-"+step, nil, 0600); err != nil {
		t.Fatal(err)
	}
}

// failing names the step of args that the test made fail, if any.
func failing(exe string, args []string) string {
	var step string
	switch {
	case len(args) > 2 && args[0] == "network" && args[1] == "create" && args[2] == "--internal":
		step = "network create --internal"
	case len(args) > 1 && args[0] == "network" && args[1] == "create":
		step = "network create"
	case len(args) > 1 && args[0] == "network" && args[1] == "connect":
		step = "network connect"
	case len(args) > 1 && args[0] == "network" && args[1] == "inspect":
		step = "network inspect"
	case args[0] == "version":
		step = "version"
	case args[0] == "run" && slices.Contains(args, "--detach"):
		step = "run --detach"
	case args[0] == "logs":
		step = "logs"
	default:
		return ""
	}
	if _, err := os.Stat(exe + ".fails-" + step); err != nil {
		return ""
	}
	return step
}

// LinuxProgram writes the header of a Linux program, enough for Ada to tell whether it needs the
// system's C library (dynamic) or not, and returns its path.
func LinuxProgram(t *testing.T, dynamic bool) string {
	t.Helper()
	var phnum uint16
	if dynamic {
		phnum = 1
	}
	b := []byte{0x7f, 'E', 'L', 'F', 2, 1, 1}
	b = append(b, make([]byte, 9)...)
	b = binary.LittleEndian.AppendUint16(b, 2)  // an executable
	b = binary.LittleEndian.AppendUint16(b, 62) // x86-64
	b = binary.LittleEndian.AppendUint32(b, 1)
	b = binary.LittleEndian.AppendUint64(b, 0)  // entry
	b = binary.LittleEndian.AppendUint64(b, 64) // program headers right after this one
	b = binary.LittleEndian.AppendUint64(b, 0)  // no sections
	b = binary.LittleEndian.AppendUint32(b, 0)
	b = binary.LittleEndian.AppendUint16(b, 64)
	b = binary.LittleEndian.AppendUint16(b, 56)
	b = binary.LittleEndian.AppendUint16(b, phnum)
	b = binary.LittleEndian.AppendUint16(b, 64)
	b = binary.LittleEndian.AppendUint16(b, 0)
	b = binary.LittleEndian.AppendUint16(b, 0)
	if dynamic {
		b = binary.LittleEndian.AppendUint32(b, 3) // PT_INTERP: the loader of the system's libraries
		b = append(b, make([]byte, 52)...)
	}
	path := filepath.Join(t.TempDir(), "ada-linux")
	if err := os.WriteFile(path, b, 0700); err != nil {
		t.Fatal(err)
	}
	return path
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
