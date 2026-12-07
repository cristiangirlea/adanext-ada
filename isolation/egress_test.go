package isolation

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/cristiangirlea/adanext-ada/internal/execgate"
	"github.com/cristiangirlea/adanext-ada/isolation/isolationtest"
)

func egressSettings(t *testing.T, dir string) Settings {
	t.Helper()
	return Settings{Mode: Container, Image: "alpine", Runtime: isolationtest.Install(t), Gate: filepath.Join(dir, "gate"),
		Egress: EgressAda, Proxy: isolationtest.LinuxProgram(t, false)}
}

// markers lists the egress markers left in state.
func markers(t *testing.T, state string) []string {
	t.Helper()
	found, err := filepath.Glob(filepath.Join(state, egressMarker+"*"))
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func TestEgressThatFailsToStartLeavesNothing(t *testing.T) {
	defer func(d time.Duration) { proxyReady = d }(proxyReady)
	proxyReady = 300 * time.Millisecond
	for _, step := range isolationtest.EgressSteps {
		t.Run(step, func(t *testing.T) {
			dir, state := t.TempDir(), t.TempDir()
			s := egressSettings(t, dir)
			isolationtest.FailStep(t, s.Runtime, step)
			if _, err := s.Prepare(execgate.Gate{Policy: filepath.Join(dir, "policy.json")}, dir, state, nil, []string{"api.example.com"}); err == nil {
				t.Fatal("prepared work whose way out did not start")
			}
			if step == "version" || step == "old engine" {
				// Refused before anything is made.
				if n, rm, m := isolationtest.Calls(t, s.Runtime, "network"), isolationtest.Calls(t, s.Runtime, "rm"), markers(t, state); len(n)+len(rm)+len(m) != 0 {
					t.Fatalf("made or removed %q %q, markers %q", n, rm, m)
				}
				return
			}
			// What was made is removed, and the marker with it, so the next job finds nothing.
			var removed []string
			for _, call := range isolationtest.Calls(t, s.Runtime, "network") {
				if call[0] == "rm" {
					removed = append(removed, call[1])
				}
			}
			if len(removed) != 2 || !strings.HasPrefix(removed[0], "ada-in-") || !strings.HasPrefix(removed[1], "ada-out-") {
				t.Fatalf("networks removed: %q", removed)
			}
			rm := isolationtest.Calls(t, s.Runtime, "rm")
			if len(rm) != 1 || !slices.Contains(rm[0], "ada-proxy-"+strings.TrimPrefix(removed[0], "ada-in-")) {
				t.Fatalf("proxy removed: %q", rm)
			}
			if m := markers(t, state); len(m) != 0 {
				t.Fatalf("markers left: %q", m)
			}
		})
	}
}

func TestEgressNotesAreTheLastShortRefusals(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	s := egressSettings(t, dir)
	var log strings.Builder
	log.WriteString("tunnel to \"api.example.com:443\"\n")
	for i := range 25 {
		log.WriteString("refused \"h" + string(rune('a'+i)) + ".example.com:443\": the job does not list this host\n")
	}
	// A line longer than a note is cut, not dropped, and never in the middle of a character.
	log.WriteString("refused \"" + strings.Repeat("é", 400) + "\": the job does not list this host\n")
	isolationtest.ProxyLog(t, s.Runtime, log.String())
	r, err := s.Prepare(execgate.Gate{Policy: filepath.Join(dir, "policy.json")}, dir, state, nil, []string{"api.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	if m := markers(t, state); len(m) != 1 {
		t.Fatalf("markers while the job runs: %q", m)
	}
	if err := r.Remove(); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(r.Notes, "\n")
	if len(lines) != 20 || lines[0] != `egress proxy refused "hg.example.com:443": the job does not list this host` ||
		!strings.HasPrefix(lines[18], `egress proxy refused "hy.example.com:443"`) || strings.Contains(r.Notes, "tunnel") ||
		!strings.HasPrefix(lines[19], `egress proxy refused "éé`) || !strings.HasSuffix(lines[19], "é...") ||
		len(lines[19]) > len("egress proxy ")+noteLimit+3 || !utf8.ValidString(r.Notes) {
		t.Fatalf("notes:\n%s", r.Notes)
	}
	if m := markers(t, state); len(m) != 0 {
		t.Fatalf("markers left: %q", m)
	}
}

func TestEgressAsksForANetworkWithoutTheHost(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	s := egressSettings(t, dir)
	r, err := s.Prepare(execgate.Gate{Policy: filepath.Join(dir, "policy.json")}, dir, state, nil, []string{"api.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Remove()
	calls := isolationtest.Calls(t, s.Runtime, "network")
	if len(calls) < 2 || !slices.Contains(calls[0], "--internal") || !slices.Contains(calls[0], "com.docker.network.bridge.gateway_mode_ipv4=isolated") ||
		calls[1][0] != "inspect" || calls[1][1] != calls[0][len(calls[0])-1] {
		t.Fatalf("network calls: %q", calls)
	}
}

func TestNetworkSubnets(t *testing.T) {
	for out, want := range map[string]string{
		`[{"IPAM":{"Config":[{"Subnet":"172.18.0.0/16","Gateway":"172.18.0.1"},{"Subnet":"fd00:1::/64"}]}}]`: "172.18.0.0/16 fd00:1::/64",
		`[{"name":"ada-in-1","subnets":[{"subnet":"10.89.0.0/24","gateway":"10.89.0.1"}]}]`:                  "10.89.0.0/24",
	} {
		got, err := networkSubnets(out)
		if err != nil {
			t.Fatalf("%s: %v", out, err)
		}
		var texts []string
		for _, p := range got {
			texts = append(texts, p.String())
		}
		if strings.Join(texts, " ") != want {
			t.Errorf("%s: %q, want %q", out, texts, want)
		}
	}
	for _, out := range []string{``, `null`, `[]`, `[{"IPAM":{"Config":[]}}]`, `[{"IPAM":{"Config":[{"Subnet":"nonsense"}]}}]`, `{"IPAM":{}}`} {
		if _, err := networkSubnets(out); err == nil {
			t.Errorf("%q: no error", out)
		}
	}
}

func TestEgressRefusesPodman(t *testing.T) {
	if podman(filepath.Join("bin", "docker")) || !podman(filepath.Join("bin", "podman")) || !podman(filepath.Join("bin", "Podman.exe")) {
		t.Fatal("podman is told by its program's name")
	}
	dir, state := t.TempDir(), t.TempDir()
	s := egressSettings(t, dir)
	s.Runtime = filepath.Join(dir, "podman")
	if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "under podman") {
		t.Fatalf("Validate: %v", err)
	}
	if _, err := s.Prepare(execgate.Gate{Policy: filepath.Join(dir, "policy.json")}, dir, state, nil, []string{"api.example.com"}); err == nil || !strings.Contains(err.Error(), "under podman") {
		t.Fatalf("Prepare: %v", err)
	}
}

// TestEgressRefusesAPlainInternalNetworkOnARealEngine makes an internal network without the
// isolated option, whose bridge has an address on this computer, and expects the check to refuse it.
func TestEgressRefusesAPlainInternalNetworkOnARealEngine(t *testing.T) {
	if os.Getenv("ADA_TEST_CONTAINER_IMAGE") == "" {
		if os.Getenv("CI") != "" && runtime.GOOS == "linux" {
			t.Fatal("ADA_TEST_CONTAINER_IMAGE is not set in CI")
		}
		t.Skip("ADA_TEST_CONTAINER_IMAGE is not set")
	}
	rt := os.Getenv("ADA_TEST_CONTAINER_RUNTIME")
	if rt == "" {
		rt = "docker"
	}
	env := os.Environ()
	name := "ada-test-plain-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	if _, err := runtimeCall(rt, env, "network", "create", "--internal", name); err != nil {
		t.Fatal(err)
	}
	defer runtimeCall(rt, env, "network", "rm", name)
	if err := apartFromHost(rt, env, name); err == nil || !strings.Contains(err.Error(), "holds this computer's address") {
		t.Fatalf("a plain internal network passed: %v", err)
	}
	if err := engineVersion(rt, env); err != nil {
		t.Fatalf("CI's engine: %v", err)
	}
}

func TestEgressNoticesAProxyThatExitedAtOnce(t *testing.T) {
	defer func(d time.Duration) { proxyReady = d }(proxyReady)
	proxyReady = 30 * time.Second
	dir, state := t.TempDir(), t.TempDir()
	s := egressSettings(t, dir)
	isolationtest.FailStep(t, s.Runtime, "exited")
	_, err := s.Prepare(execgate.Gate{Policy: filepath.Join(dir, "policy.json")}, dir, state, nil, []string{"api.example.com"})
	if err == nil || !strings.Contains(err.Error(), "its container exited") {
		t.Fatal(err)
	}
	// Noticed on the first look, not by polling until the wait runs out. Counted in calls, not
	// time: each call of the fake runtime starts the test binary, slow under the race detector.
	if logs, states := isolationtest.Calls(t, s.Runtime, "logs"), isolationtest.Calls(t, s.Runtime, "inspect"); len(logs) != 1 || len(states) != 1 {
		t.Fatalf("polled the proxy %d times and its state %d times", len(logs), len(states))
	}
}

func TestEgressOfAnUnfinishedRunIsRemovedByTheNext(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(state, egressMarker+"0123456789abcdef"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	s := egressSettings(t, dir)
	r, err := s.Prepare(execgate.Gate{Policy: filepath.Join(dir, "policy.json")}, dir, state, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Remove(); err != nil {
		t.Fatal(err)
	}
	if rm := isolationtest.Calls(t, s.Runtime, "rm"); !slices.ContainsFunc(rm, func(c []string) bool { return slices.Contains(c, "ada-proxy-0123456789abcdef") }) {
		t.Fatalf("the unfinished run's proxy was not removed: %q", rm)
	}
	if m := markers(t, state); len(m) != 0 {
		t.Fatalf("markers left: %q", m)
	}
}
