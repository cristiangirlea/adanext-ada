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
	for _, egress := range []string{EgressAda, EgressGate} {
		for _, step := range isolationtest.EgressSteps {
			t.Run(egress+"/"+step, func(t *testing.T) { failedStart(t, egress, step) })
		}
	}
}

// failedStart makes one step of starting egress's proxy fail and checks nothing is left.
func failedStart(t *testing.T, egress, step string) {
	dir, state := t.TempDir(), t.TempDir()
	s := egressSettings(t, dir)
	if egress == EgressGate {
		s.Egress, s.Proxy = EgressGate, ""
	}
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
	// The gate's proxy folder goes with it, and what the proxy wrote is kept at once.
	if left, _ := filepath.Glob(filepath.Join(state, "*proxy*")); len(left) != 0 {
		t.Fatalf("left %q", left)
	}
	if wrote := slices.Contains([]string{"network connect", "logs", "not ready", "exited"}, step); egress == EgressGate && wrote {
		kept, err := os.ReadFile(filepath.Join(state, "adanext-exec", "audit", "2026-01-01.jsonl"))
		if err != nil || !strings.Contains(string(kept), `"outcome":"listening"`) {
			t.Fatalf("the proxy's audit was not kept: %q, %v", kept, err)
		}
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
	// What an older gate says before it ends, which the first read of its log may miss.
	isolationtest.ProxyLog(t, s.Runtime, `adanext-exec: unknown command "egress"`+"\n")
	_, err := s.Prepare(execgate.Gate{Policy: filepath.Join(dir, "policy.json")}, dir, state, nil, []string{"api.example.com"})
	if err == nil || !strings.Contains(err.Error(), "its container exited") || !strings.Contains(err.Error(), `unknown command "egress"`) {
		t.Fatal(err)
	}
	// Noticed on the first look, not by polling until the wait runs out: its log is read once
	// more for its last words. Counted in calls, not time: each call of the fake runtime starts
	// the test binary, slow under the race detector.
	if logs, states := isolationtest.Calls(t, s.Runtime, "logs"), isolationtest.Calls(t, s.Runtime, "inspect"); len(logs) != 2 || len(states) != 1 {
		t.Fatalf("read the proxy's log %d times and its state %d times", len(logs), len(states))
	}
}

func TestTheGateProxyAuditWaitsWhileTheProxyMayRun(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	s := egressSettings(t, dir)
	s.Egress, s.Proxy = EgressGate, ""
	r, err := s.Prepare(execgate.Gate{Policy: filepath.Join(dir, "policy.json")}, dir, state, nil, []string{"api.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	folders, _ := filepath.Glob(filepath.Join(state, "ada-proxy-*"))
	if len(folders) != 1 {
		t.Fatalf("proxy folders %q", folders)
	}
	kept := filepath.Join(state, "adanext-exec", "audit", "2026-01-01.jsonl")
	// A proxy that could not be removed may still be writing: its folder is left as it is.
	isolationtest.FailProxyRemove(t, s.Runtime)
	if err := r.Remove(); err == nil || !strings.Contains(err.Error(), "tried again with the next job") {
		t.Fatalf("a failed removal was not reported: %v", err)
	}
	if _, err := os.Stat(folders[0]); err != nil {
		t.Fatalf("the folder of a proxy still there went: %v", err)
	}
	if _, err := os.Stat(kept); !os.IsNotExist(err) {
		t.Fatalf("kept while the proxy may run: %v", err)
	}
	// The next job removes the proxy and keeps its lines, once.
	isolationtest.AllowProxyRemove(t, s.Runtime)
	r, err = s.Prepare(execgate.Gate{Policy: filepath.Join(dir, "policy.json")}, dir, state, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Remove(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(kept)
	if err != nil || strings.Count(string(data), `"outcome":"listening"`) != 1 {
		t.Fatalf("kept %q, %v; want the line once", data, err)
	}
	if left, _ := filepath.Glob(filepath.Join(state, "*proxy*")); len(left) != 0 {
		t.Fatalf("left %q", left)
	}
}

func TestTheGateProxyAuditCutIsReported(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	s := egressSettings(t, dir)
	s.Egress, s.Proxy = EgressGate, ""
	r, err := s.Prepare(execgate.Gate{Policy: filepath.Join(dir, "policy.json")}, dir, state, nil, []string{"api.example.com"})
	if err != nil {
		t.Fatal(err)
	}
	folders, _ := filepath.Glob(filepath.Join(state, "ada-proxy-*"))
	if len(folders) != 1 {
		t.Fatalf("proxy folders %q", folders)
	}
	// A job that floods the proxy with refused connections pushes later lines past the cap.
	flood := strings.Repeat(`{"kind":"connection","outcome":"refused"}`+"\n", auditLimit/40+10)
	if err := os.WriteFile(filepath.Join(folders[0], "adanext-exec", "audit", "2026-01-02.jsonl"), []byte(flood), 0600); err != nil {
		t.Fatal(err)
	}
	if err := r.Remove(); err == nil || !strings.Contains(err.Error(), "the gate's audit of "+filepath.Base(folders[0])+" was cut at") {
		t.Fatalf("the cut was not reported: %v", err)
	}
}

func TestTheGateProxyAuditOfAnUnfinishedRunIsKept(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	id := "0123456789abcdef"
	if err := os.WriteFile(filepath.Join(state, egressMarker+id), nil, 0600); err != nil {
		t.Fatal(err)
	}
	audit := filepath.Join(state, "ada-proxy-"+id, "adanext-exec", "audit")
	if err := os.MkdirAll(audit, 0700); err != nil {
		t.Fatal(err)
	}
	line := `{"kind":"connection","outcome":"opened"}` + "\n"
	if err := os.WriteFile(filepath.Join(audit, "2026-01-02.jsonl"), []byte(line), 0600); err != nil {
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
	kept, err := os.ReadFile(filepath.Join(state, "adanext-exec", "audit", "2026-01-02.jsonl"))
	if err != nil || string(kept) != line {
		t.Fatalf("kept %q, %v", kept, err)
	}
	if left, _ := filepath.Glob(filepath.Join(state, "*proxy*")); len(left) != 0 {
		t.Fatalf("left %q", left)
	}
	if m := markers(t, state); len(m) != 0 {
		t.Fatalf("markers left: %q", m)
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
