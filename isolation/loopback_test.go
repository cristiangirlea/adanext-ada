package isolation

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/internal/execgate"
	"github.com/cristiangirlea/adanext-ada/internal/execgate/gatetest"
	"github.com/cristiangirlea/adanext-ada/isolation/isolationtest"
)

// freePort is a loopback port nothing listens on now.
func freePort(t *testing.T) int { return isolationtest.FreePort(t) }

// ask sends a proxy a CONNECT for target and returns its status line.
func ask(t *testing.T, port int, target string) string {
	t.Helper()
	c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	line, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(line)
}

func userSettings(t *testing.T, egress string, port int) Settings {
	t.Helper()
	if !accountMode {
		t.Skip("isolation.mode user is not available here")
	}
	return Settings{Mode: User, Account: "ada-work", Work: t.TempDir(), Egress: egress, ProxyPort: port}
}

func TestUserModeEgressSettings(t *testing.T) {
	work := t.TempDir()
	if !accountMode {
		t.Skip("isolation.mode user is not available here")
	}
	for _, s := range []Settings{
		{Mode: User, Account: "ada-work", Work: work, Egress: EgressAda},
		{Mode: User, Account: "ada-work", Work: work, Egress: EgressGate, ProxyPort: 8443},
	} {
		if err := s.Validate(); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}
	for want, s := range map[string]Settings{
		"isolation.egress must be":            {Mode: User, Account: "ada-work", Work: work, Egress: "squid"},
		"isolation.proxy is the program":      {Mode: User, Account: "ada-work", Work: work, Egress: EgressAda, Proxy: work},
		"must be a port number":               {Mode: User, Account: "ada-work", Work: work, Egress: EgressAda, ProxyPort: 65536},
		"is for isolation.mode user":          {Mode: Container, Image: "alpine", Gate: work, Egress: EgressAda, ProxyPort: 3128},
		"isolation.account must name the low": {Mode: User, Work: work, Egress: EgressAda},
	} {
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: %v, want %q", s, err, want)
		}
	}
}

func TestUserModeJobReachesOnlyListedHostsThroughAdasProxy(t *testing.T) {
	port := freePort(t)
	s := userSettings(t, EgressAda, port)
	r := &Run{Env: []string{"PATH=/bin"}}
	if err := r.HoldTo(s, *gatetest.Install(t, gatetest.Allow), t.TempDir(), nil, []string{"api.example.com"}); err != nil {
		t.Fatal(err)
	}
	url := "http://127.0.0.1:" + strconv.Itoa(port)
	if has := slices.Contains(r.Env, "HTTPS_PROXY="+url); has == (runtime.GOOS == "windows") {
		t.Fatalf("the account's variables %q on %s", r.Env, runtime.GOOS)
	}
	if line := ask(t, port, "other.example.com:443"); !strings.Contains(line, " 403 ") {
		t.Fatalf("an unlisted host: %s", line)
	}
	if err := r.Remove(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.Notes, `egress proxy refused "other.example.com:443"`) {
		t.Fatalf("notes %q", r.Notes)
	}
	// Stopped with the job: the port is free again.
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatalf("the proxy still holds its port: %v", err)
	}
	l.Close()
}

func TestUserModeProxyOnATakenPortRefusesTheJob(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	for _, egress := range []string{EgressAda, EgressGate} {
		s := userSettings(t, egress, l.Addr().(*net.TCPAddr).Port)
		r := &Run{}
		err := r.HoldTo(s, *gatetest.Install(t, gatetest.Allow), t.TempDir(), nil, []string{"api.example.com"})
		if err == nil || r.loopback != nil {
			t.Fatalf("%s on a taken port: %v", egress, err)
		}
		if egress == EgressAda && !strings.Contains(err.Error(), "isolation.proxy_port") {
			t.Fatalf("%s: %v", egress, err)
		}
	}
}

func TestUserModeJobThroughTheGatesProxyIsAudited(t *testing.T) {
	port := freePort(t)
	s := userSettings(t, EgressGate, port)
	state := t.TempDir()
	r := &Run{}
	if err := r.HoldTo(s, *gatetest.Install(t, gatetest.Allow), state, nil, []string{"api.example.com", "*.example.net"}); err != nil {
		t.Fatal(err)
	}
	if line := ask(t, port, "other.example.com:443"); !strings.Contains(line, " 403 ") {
		t.Fatalf("an unlisted host: %s", line)
	}
	if err := r.Remove(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(r.Notes, `egress proxy refused "other.example.com:443"`) {
		t.Fatalf("notes %q", r.Notes)
	}
	files, _ := filepath.Glob(filepath.Join(state, "adanext-exec", "audit", "*.jsonl"))
	if len(files) != 1 {
		t.Fatalf("audit files %q", files)
	}
	data, err := os.ReadFile(files[0])
	if err != nil || !strings.Contains(string(data), `"outcome":"listening"`) || !strings.Contains(string(data), "127.0.0.1:"+strconv.Itoa(port)) {
		t.Fatalf("the gate's proxy audit %q, %v", data, err)
	}
	portFree(t, port)
	noFolders(t, state)
}

// portFree fails unless nothing listens on the loopback port any more.
func portFree(t *testing.T, port int) {
	t.Helper()
	l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Fatalf("the proxy still holds its port: %v", err)
	}
	l.Close()
}

// noFolders fails if a proxy's audit folder is left in state.
func noFolders(t *testing.T, state string) {
	t.Helper()
	for _, pattern := range []string{loopbackPrefix + "*", "done-*"} {
		if left, _ := filepath.Glob(filepath.Join(state, pattern)); len(left) != 0 {
			t.Fatalf("folders left: %q", left)
		}
	}
}

// egressMode makes the fake gate's proxy behave as mode says.
func egressMode(t *testing.T, mode string) execgate.Gate {
	t.Helper()
	gate := gatetest.Install(t, gatetest.Allow)
	if err := os.WriteFile(filepath.Join(filepath.Dir(gate.Path), "egress-mode"), []byte(mode), 0600); err != nil {
		t.Fatal(err)
	}
	return *gate
}

func TestUserModeProxyThatEndsDuringTheJobIsReported(t *testing.T) {
	for _, egress := range []string{EgressAda, EgressGate} {
		t.Run(egress, func(t *testing.T) {
			port, state := freePort(t), t.TempDir()
			r := &Run{}
			if err := r.HoldTo(userSettings(t, egress, port), egressMode(t, gatetest.EgressEnds), state, nil, []string{"api.example.com"}); err != nil {
				t.Fatal(err)
			}
			if egress == EgressAda {
				r.loopback.listener.Close()
			}
			select {
			case <-r.loopback.ended:
			case <-time.After(10 * time.Second):
				t.Fatal("the proxy did not end")
			}
			// Ended by itself: its port is free before the job ends.
			for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
				if l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port))); err == nil {
					l.Close()
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("the proxy did not end")
				}
			}
			if err := r.Remove(); err == nil || !strings.Contains(err.Error(), "ended during the job") {
				t.Fatalf("%v", err)
			}
			noFolders(t, state)
		})
	}
}

func TestUserModeGateProxyThatNeverSaysItListensIsStopped(t *testing.T) {
	old := gateReady
	gateReady = time.Second
	t.Cleanup(func() { gateReady = old })
	port, state := freePort(t), t.TempDir()
	r := &Run{}
	err := r.HoldTo(userSettings(t, EgressGate, port), egressMode(t, gatetest.EgressSilent), state, nil, []string{"api.example.com"})
	if err == nil || !strings.Contains(err.Error(), "did not start within") || r.loopback != nil {
		t.Fatalf("%v", err)
	}
	portFree(t, port)
	noFolders(t, state)
	if _, err := os.Stat(filepath.Join(state, "adanext-exec", "audit")); err != nil {
		t.Fatalf("what the proxy wrote before it was stopped was not kept: %v", err)
	}
}

// holdEnv makes this test binary stand in for an Ada that holds a job to its hosts until killed.
const holdEnv = "ADA_TEST_HOLD_GATE_PROXY"

// An Ada killed during a job takes the gate's proxy with it, so the port is free for the next
// job: at once on Linux and Windows, elsewhere at the proxy's first write, as the docs say.
func TestUserModeGateProxyEndsWithAda(t *testing.T) {
	if spec := os.Getenv(holdEnv); spec != "" {
		parts := strings.Split(spec, "\n")
		if len(parts) != 5 {
			t.Fatalf("%s: %q", holdEnv, spec)
		}
		port, _ := strconv.Atoi(parts[0])
		if !accountMode {
			t.Skip("isolation.mode user is not available here")
		}
		// Started twice under load (this stand-in, then the gate), so it has longer to listen.
		gateReady = 30 * time.Second
		s := Settings{Mode: User, Account: "ada-work", Work: parts[4], Egress: EgressGate, ProxyPort: port}
		r := &Run{}
		if err := r.HoldTo(s, execgate.Gate{Path: parts[1], Policy: parts[2]}, parts[3], nil, []string{"api.example.com"}); err != nil {
			t.Fatal(err)
		}
		fmt.Println("holding")
		time.Sleep(time.Minute)
		return
	}
	port, state := freePort(t), t.TempDir()
	gate := egressMode(t, "")
	spec := strings.Join([]string{strconv.Itoa(port), gate.Path, gate.Policy, state, t.TempDir()}, "\n")
	ada := exec.Command(os.Args[0], "-test.run=^TestUserModeGateProxyEndsWithAda$")
	ada.Env = append(os.Environ(), holdEnv+"="+spec)
	ada.Stderr = os.Stderr
	out, err := ada.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := ada.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ada.Process.Kill()
		ada.Wait()
	})
	lines := bufio.NewReader(out)
	if line, err := lines.ReadString('\n'); err != nil || strings.TrimSpace(line) != "holding" {
		ada.Process.Kill()
		rest, _ := io.ReadAll(lines)
		t.Fatalf("the stand-in Ada did not start the proxy: %v\n%s%s", err, line, rest)
	}
	if got := ask(t, port, "other.example.com:443"); !strings.Contains(got, " 403 ") {
		t.Fatalf("the gate's proxy did not answer: %q", got)
	}
	ada.Process.Kill()
	ada.Wait()
	free := func() bool {
		l, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err == nil {
			l.Close()
		}
		return err == nil
	}
	if runtime.GOOS != "linux" && runtime.GOOS != "windows" {
		// Nothing ends it with Ada here: it holds the port until it writes to Ada's closed pipe.
		time.Sleep(time.Second)
		if free() {
			t.Fatal("the gate's proxy ended with Ada, which the docs say it cannot here")
		}
		c, err := net.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(c, "CONNECT other.example.com:443 HTTP/1.1\r\nHost: other.example.com:443\r\n\r\n")
		c.Close()
	}
	for deadline := time.Now().Add(10 * time.Second); !free(); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the gate's proxy outlived the Ada that started it")
		}
	}
}

func TestUserModeGateProxyThatIgnoresAStopIsKilled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("on Windows the proxy is never asked, only ended")
	}
	old := gateStop
	gateStop = time.Second
	t.Cleanup(func() { gateStop = old })
	port, state := freePort(t), t.TempDir()
	r := &Run{}
	if err := r.HoldTo(userSettings(t, EgressGate, port), egressMode(t, gatetest.EgressStubborn), state, nil, []string{"api.example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Remove(); err == nil || !strings.Contains(err.Error(), "was killed") {
		t.Fatalf("%v", err)
	}
	portFree(t, port)
	noFolders(t, state)
}

func TestUserModeProxyListensOnLoopbackOnly(t *testing.T) {
	var outside string
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && n.IP.To4() != nil {
			outside = n.IP.String()
			break
		}
	}
	if outside == "" {
		t.Skip("this computer has no address but loopback")
	}
	for _, egress := range []string{EgressAda, EgressGate} {
		port := freePort(t)
		r := &Run{}
		if err := r.HoldTo(userSettings(t, egress, port), *gatetest.Install(t, gatetest.Allow), t.TempDir(), nil, []string{"api.example.com"}); err != nil {
			t.Fatal(err)
		}
		c, err := net.DialTimeout("tcp", net.JoinHostPort(outside, strconv.Itoa(port)), 3*time.Second)
		if err == nil {
			c.Close()
		}
		if rerr := r.Remove(); rerr != nil {
			t.Fatal(rerr)
		}
		if err == nil {
			t.Fatalf("%s: the proxy answers on %s", egress, outside)
		}
	}
}

func TestUserModeGateProxyAuditOfAStoppedAdaIsKept(t *testing.T) {
	state := t.TempDir()
	stale := filepath.Join(state, loopbackPrefix+"0123456789abcdef", "adanext-exec", "audit")
	if err := os.MkdirAll(stale, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, auditDay), []byte(`{"kind":"connection","target":"left.example.com:443","outcome":"refused"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	r := &Run{}
	if err := r.HoldTo(userSettings(t, EgressGate, freePort(t)), *gatetest.Install(t, gatetest.Allow), state, nil, []string{"api.example.com"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Remove(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(state, "adanext-exec", "audit", auditDay))
	if err != nil || !strings.Contains(string(data), "left.example.com") {
		t.Fatalf("the stopped Ada's audit was not kept: %q, %v", data, err)
	}
	noFolders(t, state)
}

func TestUserModeGateWithoutEgressRefusesTheJob(t *testing.T) {
	s := userSettings(t, EgressGate, freePort(t))
	gate := gatetest.Install(t, gatetest.Allow)
	if err := os.WriteFile(filepath.Join(filepath.Dir(gate.Path), "egress-mode"), []byte(gatetest.OldEgress), 0600); err != nil {
		t.Fatal(err)
	}
	r := &Run{}
	err := r.HoldTo(s, *gate, t.TempDir(), nil, []string{"api.example.com"})
	if err == nil || !strings.Contains(err.Error(), `unknown command "egress"`) || r.loopback != nil {
		t.Fatalf("%v", err)
	}
}

func TestUserModeHoldToNeedsEgressAndHosts(t *testing.T) {
	r := &Run{}
	if err := r.HoldTo(userSettings(t, "", 0), *gatetest.Install(t, gatetest.Allow), t.TempDir(), nil, nil); err != nil || r.loopback != nil {
		t.Fatalf("no hosts: %v", err)
	}
	err := r.HoldTo(userSettings(t, "", 0), *gatetest.Install(t, gatetest.Allow), t.TempDir(), nil, []string{"api.example.com"})
	if err == nil || !strings.Contains(err.Error(), "isolation.egress is not set") {
		t.Fatalf("no egress: %v", err)
	}
	err = r.HoldTo(userSettings(t, EgressAda, freePort(t)), *gatetest.Install(t, gatetest.Allow), t.TempDir(), nil, []string{"10.0.0.1"})
	if err == nil || r.loopback != nil {
		t.Fatalf("a host that is an address: %v", err)
	}
}
