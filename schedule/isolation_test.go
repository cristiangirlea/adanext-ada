package schedule

import (
	"context"
	"errors"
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
	"github.com/cristiangirlea/adanext-ada/isolation"
	"github.com/cristiangirlea/adanext-ada/isolation/isolationtest"
)

func containerRunner(t *testing.T, mode string) (*Runner, *time.Time, string) {
	t.Helper()
	r, now := fixture(t)
	r.Gate = gatetest.Install(t, mode)
	rt := isolationtest.Install(t)
	r.Isolation = &isolation.Settings{Mode: isolation.Container, Runtime: rt, Image: "ada-test-image", Gate: r.Gate.Path}
	return r, now, rt
}

func flagValues(args []string, flag string) []string {
	var values []string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == flag {
			values = append(values, args[i+1])
		}
	}
	return values
}

func TestScriptRunsInAContainerWithTheGateInside(t *testing.T) {
	r, now, rt := containerRunner(t, gatetest.Allow)
	t.Setenv("ADA_TEST_PRIVATE", "never inside")
	j := helperJob(t, r, *now, 90*time.Second, "exit", "7")
	run, err := r.RunLocal(context.Background(), j.ID)
	if err != nil || run.Status != "exit 7" || !strings.Contains(run.Output, "own output") {
		t.Fatalf("%+v, %v", run, err)
	}
	calls := isolationtest.Calls(t, rt, "run")
	if len(calls) != 2 {
		t.Fatalf("want the handshake and the run, got %d calls", len(calls))
	}
	var names []string
	for _, args := range calls {
		joined := strings.Join(args, "\n")
		name := flagValues(args, "--name")
		if len(name) != 1 {
			t.Fatalf("names %q", name)
		}
		for _, want := range []string{"--rm", "--interactive", "--pull\nnever", "--network\nnone", "--read-only", "--cap-drop\nALL", "--security-opt\nno-new-privileges", "--workdir\n/work", "ada-test-image\n/opt/adanext-exec/adanext-exec"} {
			if !strings.Contains(joined, want) {
				t.Fatalf("container arguments lack %q:\n%s", want, joined)
			}
		}
		mounts := flagValues(args, "--mount")
		var work, gate, policy, state bool
		for _, m := range mounts {
			switch {
			case strings.Contains(m, "target=/work") && strings.HasSuffix(m, ",readonly"):
				work = true
			case strings.Contains(m, "source="+r.Gate.Path+",target=/opt/adanext-exec/adanext-exec,readonly"):
				gate = true
			case strings.Contains(m, "source="+r.Gate.Policy+",target=/etc/adanext-exec/policy.json,readonly"):
				policy = true
			case strings.Contains(m, "gate-state"+string(filepath.Separator)+name[0]+",target=/var/lib/ada-gate") && !strings.Contains(m, "readonly"):
				state = true
			default:
				t.Fatalf("unexpected mount %q", m)
			}
		}
		if !work || !gate || !policy || !state {
			t.Fatalf("mounts %q", mounts)
		}
		for _, env := range flagValues(args, "--env") {
			if !slices.Contains([]string{"HOME=/tmp", "XDG_STATE_HOME=/var/lib/ada-gate", "XDG_CONFIG_HOME=/tmp/.config"}, env) {
				t.Fatalf("the container got %q", env)
			}
		}
		if user := flagValues(args, "--user"); len(user) != 1 || strings.HasPrefix(user[0], "0:") {
			t.Fatalf("the container user is %q", user)
		}
		names = append(names, name...)
	}
	for _, env := range isolationtest.Calls(t, rt, "run-env") {
		if slices.ContainsFunc(env, func(e string) bool { return strings.HasPrefix(e, "ADA_TEST_PRIVATE=") }) {
			t.Fatal("the runtime got a variable nobody named")
		}
	}
	if !strings.Contains(strings.Join(calls[1], "\n"), "--session\nschedule:"+j.ID+"\n--timeout\n1m30s\n--policy\n/etc/adanext-exec/policy.json\n--\n"+j.Argv[0]) {
		t.Fatalf("gate arguments inside the container:\n%s", strings.Join(calls[1], "\n"))
	}
	removed := isolationtest.Calls(t, rt, "rm")
	if len(names) != 2 || names[0] == names[1] || len(removed) != 1 || !slices.Equal(removed[0], append([]string{"--force"}, names...)) {
		t.Fatalf("names %q, removed %q", names, removed)
	}
}

func TestScriptContainerWriteSetting(t *testing.T) {
	r, now, rt := containerRunner(t, gatetest.Allow)
	r.Isolation.Write = true
	if _, err := r.RunLocal(context.Background(), helperJob(t, r, *now, time.Minute, "exit", "0").ID); err != nil {
		t.Fatal(err)
	}
	for _, m := range flagValues(isolationtest.Calls(t, rt, "run")[1], "--mount") {
		if strings.Contains(m, "target=/work") && strings.Contains(m, "readonly") {
			t.Fatalf("write: true still mounts the work read-only: %q", m)
		}
	}
}

func TestScriptContainerRefusalsAndFailures(t *testing.T) {
	cases := []struct {
		name, mode, image, status, want string
	}{
		{"refused inside", gatetest.Refuse, "ada-test-image", "refused", "rule ada-test"},
		{"missing image", gatetest.Allow, isolationtest.MissingImage, "error", "no such image"},
		{"gate cannot contain it", gatetest.NotRun, "ada-test-image", "error", "did not run the script"},
	}
	for _, c := range cases {
		r, now, _ := containerRunner(t, c.mode)
		r.Isolation.Image = c.image
		j := helperJob(t, r, *now, time.Minute, "marker", filepath.Join(t.TempDir(), "ran"))
		run, err := r.RunLocal(context.Background(), j.ID)
		if err != nil || run.Status != c.status || !strings.Contains(run.Output, c.want) {
			t.Fatalf("%s: %+v, %v", c.name, run, err)
		}
		if _, err := os.Stat(j.Argv[len(j.Argv)-1]); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: the script ran: %v", c.name, err)
		}
	}
	r, now, _ := containerRunner(t, gatetest.Allow)
	r.Isolation.Runtime = filepath.Join(t.TempDir(), "no-runtime")
	run, err := r.RunLocal(context.Background(), helperJob(t, r, *now, time.Minute, "exit", "0").ID)
	if err != nil || run.Status != "error" || !strings.Contains(run.Output, "isolation.runtime") {
		t.Fatalf("missing runtime: %+v, %v", run, err)
	}
}

// TestScriptInARealContainer runs scripts through a real runtime with the real gate inside, to show
// what the container cannot reach. CI runs it on Linux; elsewhere it needs a Linux gate and an image.
func TestScriptInARealContainer(t *testing.T) {
	image, gate := os.Getenv("ADA_TEST_CONTAINER_IMAGE"), os.Getenv("ADA_TEST_CONTAINER_GATE")
	if image == "" || gate == "" {
		if os.Getenv("CI") != "" && runtime.GOOS == "linux" {
			t.Fatal("ADA_TEST_CONTAINER_IMAGE and ADA_TEST_CONTAINER_GATE are not set in CI")
		}
		t.Skip("ADA_TEST_CONTAINER_IMAGE and ADA_TEST_CONTAINER_GATE are not set")
	}
	policy := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(policy, []byte(`{"version":1,"rules":[{"name":"ada-test-refuse","match":"refuse-me","decision":"refuse"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	r, now := fixture(t)
	r.Gate = &execgate.Gate{Path: gate, Policy: policy}
	r.Isolation = &isolation.Settings{Mode: isolation.Container, Runtime: os.Getenv("ADA_TEST_CONTAINER_RUNTIME"), Image: image, Gate: gate}
	var files string
	if err := r.Store.Memory.WithScheduleFiles(func(root *os.Root) error {
		files = root.Name()
		if err := root.MkdirAll("work", 0700); err != nil {
			return err
		}
		if err := root.WriteFile("ada-sentinel-data", []byte("Ada's own data"), 0600); err != nil {
			return err
		}
		return root.WriteFile("work/ada-sentinel-work", []byte("the work"), 0600)
	}); err != nil {
		t.Fatal(err)
	}
	script := func(text string) Job {
		j, err := r.Store.Add(Job{Kind: "script", Spec: "every 1m", Argv: []string{"sh", "-c", text}, Budget: Budget{Timeout: time.Minute}}, *now)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	run, err := r.RunLocal(context.Background(), script(`set -e
test "$(ls /sys/class/net)" = lo
test "$(find / \( -path /proc -o -path /sys \) -prune -o -name 'ada-sentinel-*' -print)" = /work/ada-sentinel-work
! touch /work/written 2>/dev/null
! touch /written 2>/dev/null
touch /tmp/scratch
echo all-held`).ID)
	if err != nil || run.Status != "exit 0" || !strings.Contains(run.Output, "all-held") {
		t.Fatalf("isolation did not hold: %+v, %v", run, err)
	}
	run, err = r.RunLocal(context.Background(), script("touch /work/refuse-me").ID)
	if err != nil || run.Status != "refused" || !strings.Contains(run.Output, "ada-test-refuse") {
		t.Fatalf("refused inside: %+v, %v", run, err)
	}
	r.Isolation.Write = true
	run, err = r.RunLocal(context.Background(), script("touch /work/written").ID)
	if err != nil || run.Status != "exit 0" {
		t.Fatalf("write: %+v, %v", run, err)
	}
	if _, err := os.Stat(filepath.Join(files, "work", "written")); err != nil {
		t.Fatal("write: true did not reach the work folder", err)
	}
	audit, _ := filepath.Glob(filepath.Join(files, "gate-state", "adanext-exec", "audit", "*"))
	if len(audit) == 0 {
		t.Fatal("the gate inside the container wrote no audit line under Ada's data")
	}
}

func TestScriptContainerBackstopRemovesBothContainers(t *testing.T) {
	r, now, rt := containerRunner(t, gatetest.Hang)
	old := gateGrace
	gateGrace = 200 * time.Millisecond
	t.Cleanup(func() { gateGrace = old })
	run, err := r.RunLocal(context.Background(), helperJob(t, r, *now, time.Second, "sleep").ID)
	if err != nil || run.Status != "timeout" {
		t.Fatalf("%+v, %v", run, err)
	}
	var names []string
	for _, args := range isolationtest.Calls(t, rt, "run") {
		names = append(names, flagValues(args, "--name")...)
	}
	removed := isolationtest.Calls(t, rt, "rm")
	if len(names) != 2 || len(removed) != 1 || !slices.Equal(removed[0], append([]string{"--force"}, names...)) {
		t.Fatalf("after the backstop: names %q, removed %q", names, removed)
	}
}

func TestScriptContainerMissingImageRemovesTheHandshake(t *testing.T) {
	r, now, rt := containerRunner(t, gatetest.Allow)
	r.Isolation.Image = isolationtest.MissingImage
	if _, err := r.RunLocal(context.Background(), helperJob(t, r, *now, time.Minute, "exit", "0").ID); err != nil {
		t.Fatal(err)
	}
	calls, removed := isolationtest.Calls(t, rt, "run"), isolationtest.Calls(t, rt, "rm")
	if len(calls) != 1 || len(removed) != 1 || !slices.Equal(removed[0], []string{"--force", flagValues(calls[0], "--name")[0]}) {
		t.Fatalf("runs %q, removed %q", calls, removed)
	}
}

func TestScriptContainerUsesTheUsersDefaultPolicy(t *testing.T) {
	r, now, rt := containerRunner(t, gatetest.Allow)
	config := t.TempDir()
	switch runtime.GOOS {
	case "windows":
		t.Setenv("APPDATA", config)
	case "darwin":
		t.Setenv("HOME", config)
		config = filepath.Join(config, "Library", "Application Support")
	default:
		t.Setenv("XDG_CONFIG_HOME", config)
	}
	policy := filepath.Join(config, "adanext-exec", "policy.json")
	if err := os.MkdirAll(filepath.Dir(policy), 0700); err != nil {
		t.Fatal(err)
	}
	// The fake gate's policy file holds its mode: the user's own policy refuses.
	if err := os.WriteFile(policy, []byte(gatetest.Refuse), 0600); err != nil {
		t.Fatal(err)
	}
	r.Gate.Policy = ""
	run, err := r.RunLocal(context.Background(), helperJob(t, r, *now, time.Minute, "exit", "0").ID)
	if err != nil || run.Status != "refused" {
		t.Fatalf("the user's default policy was not used inside: %+v, %v", run, err)
	}
	if !slices.Contains(flagValues(isolationtest.Calls(t, rt, "run")[0], "--mount"), "type=bind,source="+policy+",target=/etc/adanext-exec/policy.json,readonly") {
		t.Fatal("the default policy was not mounted")
	}
}

func TestScriptContainerReportsAFailedCleanup(t *testing.T) {
	r, now, rt := containerRunner(t, gatetest.Allow)
	isolationtest.FailRemove(t, rt)
	var logged []string
	r.Status = func(line string) { logged = append(logged, line) }
	run, err := r.RunLocal(context.Background(), helperJob(t, r, *now, time.Minute, "exit", "0").ID)
	if err != nil || run.Status != "exit 0" || !strings.Contains(run.Output, "the daemon is busy") || len(logged) == 0 || !strings.Contains(strings.Join(logged, "\n"), "remove containers") {
		t.Fatalf("%+v, %v, %q", run, err, logged)
	}
}

func TestScriptContainerReportsAFailedCleanupWithAnError(t *testing.T) {
	r, now, rt := containerRunner(t, gatetest.Allow)
	r.Isolation.Image = isolationtest.MissingImage
	isolationtest.FailRemove(t, rt)
	// As under ada schedule run: no status line, so the job's own record must carry it.
	run, err := r.RunLocal(context.Background(), helperJob(t, r, *now, time.Minute, "exit", "0").ID)
	if err != nil || run.Status != "error" || !strings.Contains(run.Output, "no such image") || !strings.Contains(run.Output, "the daemon is busy") {
		t.Fatalf("%+v, %v", run, err)
	}
}

// ADA_TEST_ACCOUNT names a low-privilege account this user may start the gate as through sudo, with
// a gate and a policy only root can change and a work folder the account can read; CI sets them up.
func TestScriptAsARealAccount(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has its own test of a real account")
	}
	name, gate, policy, work := os.Getenv("ADA_TEST_ACCOUNT"), os.Getenv("ADA_TEST_ACCOUNT_GATE"), os.Getenv("ADA_TEST_ACCOUNT_POLICY"), os.Getenv("ADA_TEST_ACCOUNT_WORK")
	if name == "" || gate == "" || policy == "" || work == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("ADA_TEST_ACCOUNT and its gate, policy and work folder are not set in CI")
		}
		t.Skip("ADA_TEST_ACCOUNT and its gate, policy and work folder are not set")
	}
	// The account must not reach the home; the test's own is a folder closed to everyone else.
	t.Setenv("HOME", t.TempDir())
	if err := os.Chmod(os.Getenv("HOME"), 0700); err != nil {
		t.Fatal(err)
	}
	r, now := fixture(t)
	r.Gate = &execgate.Gate{Path: gate, Policy: policy}
	r.Isolation = &isolation.Settings{Mode: isolation.User, Account: name, Work: work}
	var data string
	if err := r.Store.Memory.WithScheduleFiles(func(root *os.Root) error {
		data = filepath.Join(root.Name(), "ada-sentinel-data")
		return root.WriteFile("ada-sentinel-data", []byte("Ada's own data"), 0644)
	}); err != nil {
		t.Fatal(err)
	}
	script := func(timeout time.Duration, text string) Job {
		j, err := r.Store.Add(Job{Kind: "script", Spec: "every 1m", Argv: []string{"sh", "-c", text}, Budget: Budget{Timeout: timeout}}, *now)
		if err != nil {
			t.Fatal(err)
		}
		return j
	}
	run, err := r.RunLocal(context.Background(), script(time.Minute, `set -e
test "$(id -un)" = "`+name+`"
test "$(pwd -P)" = "`+work+`"
! cat "`+data+`" 2>/dev/null
! touch written 2>/dev/null
! sh -c 'echo "{\"version\":1}" > "`+policy+`"' 2>/dev/null
! cp /bin/sh "`+gate+`" 2>/dev/null
echo all-held`).ID)
	if err != nil || run.Status != "exit 0" || !strings.Contains(run.Output, "all-held") {
		t.Fatalf("isolation did not hold: %+v, %v", run, err)
	}
	run, err = r.RunLocal(context.Background(), script(time.Minute, "echo refuse-me").ID)
	if err != nil || run.Status != "refused" || !strings.Contains(run.Output, "ada-test-refuse") {
		t.Fatalf("refused as the account: %+v, %v", run, err)
	}
	left := func() string {
		out, _ := exec.Command("ps", "-u", name, "-o", "args=").Output()
		for _, line := range strings.Split(string(out), "\n") {
			if strings.Contains(line, "sleep 30") {
				return line
			}
		}
		return ""
	}
	run, err = r.RunLocal(context.Background(), script(2*time.Second, "sleep 301 & sleep 302").ID)
	if err != nil || run.Status != "timeout" || left() != "" {
		t.Fatalf("timeout: %+v, %v, left running: %q", run, err, left())
	}
	// Ada cannot signal the account's processes: a canceled job is stopped through the gate.
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for left() == "" && ctx.Err() == nil {
			time.Sleep(100 * time.Millisecond)
		}
		cancel()
	}()
	started := time.Now()
	run, err = r.RunLocal(ctx, script(5*time.Minute, "sleep 303 & sleep 304").ID)
	cancel()
	if err != nil || run.Status != "canceled" || time.Since(started) > time.Minute {
		t.Fatalf("cancel: %+v, %v after %v", run, err, time.Since(started))
	}
	for deadline := time.Now().Add(10 * time.Second); left() != ""; time.Sleep(200 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("a canceled job left %q running as the account", left())
		}
	}
	accountEgress(t, r, *now, name)
	// A work folder the account can write is refused while isolation.write is off, and the reverse.
	r.Isolation.Write = true
	run, err = r.RunLocal(context.Background(), script(time.Minute, "true").ID)
	if err != nil || run.Status != "error" || !strings.Contains(run.Output, "isolation.write is on") {
		t.Fatalf("write on over a read-only work folder: %+v, %v", run, err)
	}
}

// accountEgress runs a job with hosts as the real account, through each proxy on loopback, where
// ADA_TEST_ACCOUNT_PROXY_PORT names the only port the account's firewall rules let it reach and
// sudo passes it the proxy's address (CI sets both up as docs/security.md says). It checks from
// inside the job that the proxy is its only way out. Nothing here reaches the internet.
func accountEgress(t *testing.T, r *Runner, now time.Time, name string) {
	t.Helper()
	port := os.Getenv("ADA_TEST_ACCOUNT_PROXY_PORT")
	if port == "" {
		if os.Getenv("CI") != "" {
			t.Fatal("ADA_TEST_ACCOUNT_PROXY_PORT is not set in CI")
		}
		t.Log("ADA_TEST_ACCOUNT_PROXY_PORT is not set: the account's network is not checked")
		return
	}
	// A service on every address of this computer: the account must reach it on none of them.
	listener, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	reached := make(chan struct{}, 1)
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			c.Close()
			select {
			case reached <- struct{}{}:
			default:
			}
		}
	}()
	service := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	outside := ""
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && n.IP.To4() != nil {
			outside = n.IP.String()
			break
		}
	}
	if outside == "" {
		t.Fatal("this computer has no address but loopback to probe")
	}
	n, err := strconv.Atoi(port)
	if err != nil {
		t.Fatal(err)
	}
	old := *r.Isolation
	defer func() { *r.Isolation = old }()
	// Traced, so a failed check names its line. A probe that must fail is written "probe && exit 1".
	// localhost is refused either way: a static gate may find no address for it at all (502).
	// pf drops what it blocks, and macOS nc times out a connect only with -G. The probe that must
	// reach the proxy shows the options work, so a failing probe means a blocked one.
	script := `set -ex
test "$HTTPS_PROXY" = http://127.0.0.1:PORT
connect=; [ "$(uname)" = Darwin ] && connect='-G 3'
ask() { printf 'CONNECT %s:443 HTTP/1.1\r\nHost: %s:443\r\n\r\n' "$1" "$1" | nc -w 5 127.0.0.1 PORT | head -n 1; }
ask other.example.invalid | grep -q ' 403 '
ask localhost | grep -qE ' (403|502) '
probe() { nc -z $connect -w 3 "$@"; }
probe 127.0.0.1 PORT
probe 127.0.0.1 SERVICE && exit 1
probe OUTSIDE SERVICE && exit 1
probe ::1 SERVICE && exit 1
echo egress-held`
	script = strings.NewReplacer("PORT", port, "SERVICE", service, "OUTSIDE", outside).Replace(script)
	for _, egress := range []string{isolation.EgressAda, isolation.EgressGate} {
		r.Isolation.Egress, r.Isolation.ProxyPort = egress, n
		j, err := r.Store.Add(Job{Kind: "script", Spec: "every 1m", Hosts: []string{"localhost", "api.example.invalid"}, Budget: Budget{Timeout: time.Minute},
			Argv: []string{"sh", "-c", script}}, now)
		if err != nil {
			t.Fatal(err)
		}
		run, err := r.RunLocal(context.Background(), j.ID)
		if err != nil || run.Status != "exit 0" || !strings.Contains(run.Output, "egress-held") || proxyFailed(run.Output) ||
			!strings.Contains(run.Output, `egress proxy refused "other.example.invalid:443": the job does not list this host`) {
			t.Fatalf("%s: egress did not hold: %+v, %v", egress, run, err)
		}
		select {
		case <-reached:
			t.Fatalf("%s: the account reached a service on this computer", egress)
		default:
		}
		if egress == isolation.EgressGate {
			files, _ := filepath.Glob(filepath.Join(gateState(t, r), "adanext-exec", "audit", "*.jsonl"))
			var audit strings.Builder
			for _, f := range files {
				data, _ := os.ReadFile(f)
				audit.Write(data)
			}
			for _, part := range []string{`"outcome":"listening"`, `"target":"other.example.invalid:443","outcome":"refused"`, `"target":"localhost:443","outcome":"refused"`} {
				if !strings.Contains(audit.String(), part) {
					t.Fatalf("the gate's proxy audit lacks %s:\n%s", part, audit.String())
				}
			}
		}
	}
}

// proxyFailed reports output in which the job's proxy says it failed or would not stop: a job's
// status does not show it.
func proxyFailed(out string) bool {
	return strings.Contains(out, "egress proxy ended") || strings.Contains(out, "the gate's egress proxy")
}

// accountRunner stands in for a second account: the fake gate runs as the user, in a work folder
// of the account's own, and interrupt is what Ada asks the gate with.
func accountRunner(t *testing.T, mode string, interrupt func(*os.Process) error) (*Runner, *time.Time, string) {
	t.Helper()
	r, now := fixture(t)
	r.Gate = gatetest.Install(t, mode)
	work := t.TempDir()
	r.Isolation = &isolation.Settings{Mode: isolation.User, Account: "ada-work", Work: work}
	old, oldGrace := prepareAccount, stopGrace
	prepareAccount = func(s isolation.Settings, gate execgate.Gate, private, without []string) (*isolation.Run, error) {
		if s.Account != "ada-work" || len(private) != 1 || gate.Path != r.Gate.Path {
			t.Errorf("prepared with %+v, %q, %+v", s, private, gate)
		}
		return &isolation.Run{Gate: gate, Env: os.Environ(), Work: work, Interrupt: interrupt}, nil
	}
	t.Cleanup(func() { prepareAccount, stopGrace = old, oldGrace })
	return r, now, work
}

// A user-mode job that lists hosts reaches them through a proxy on loopback, Ada's own or the
// gate's, which is gone when the job ends.
func TestScriptAsAnAccountReachesItsHostsThroughALoopbackProxy(t *testing.T) {
	for _, egress := range []string{isolation.EgressAda, isolation.EgressGate} {
		t.Run(egress, func(t *testing.T) {
			r, now, _ := accountRunner(t, gatetest.Allow, nil)
			port := isolationtest.FreePort(t)
			r.Isolation.Egress, r.Isolation.ProxyPort = egress, port
			addr := "127.0.0.1:" + strconv.Itoa(port)
			run, err := r.RunLocal(context.Background(), hostsJob(t, r, *now, []string{"api.example.com"}, "connect", addr, "other.example.com:443").ID)
			if err != nil || run.Status != "exit 0" || !strings.Contains(run.Output, `proxy answered "HTTP/1.1 403 Forbidden"`) || proxyFailed(run.Output) ||
				!strings.Contains(run.Output, `egress proxy refused "other.example.com:443"`) {
				t.Fatalf("%+v, %v", run, err)
			}
			// sudo hands the account the proxy's address; on Windows the account's own environment holds it.
			if want := `proxy variable "http://` + addr + `"`; strings.Contains(run.Output, want) == (runtime.GOOS == "windows") {
				t.Fatalf("on %s the output is %q", runtime.GOOS, run.Output)
			}
			audit, _ := filepath.Glob(filepath.Join(gateState(t, r), "adanext-exec", "audit", "*.jsonl"))
			if (len(audit) == 1) != (egress == isolation.EgressGate) {
				t.Fatalf("the proxy's audit files %q", audit)
			}
			if l, err := net.Listen("tcp", addr); err != nil {
				t.Fatalf("the proxy outlived the job: %v", err)
			} else {
				l.Close()
			}
		})
	}
}

func TestScriptAsAnAccountStartsInItsOwnWorkFolder(t *testing.T) {
	r, now, work := accountRunner(t, gatetest.Allow, nil)
	run, err := r.RunLocal(context.Background(), helperJob(t, r, *now, time.Minute, "marker", "ran").ID)
	if err != nil || run.Status != "exit 0" {
		t.Fatalf("%+v, %v", run, err)
	}
	if _, err := os.Stat(filepath.Join(work, "ran")); err != nil {
		t.Fatal("the script did not start in the account's work folder", err)
	}
	prepareAccount = func(isolation.Settings, execgate.Gate, []string, []string) (*isolation.Run, error) {
		return nil, errors.New("the account can reach the home")
	}
	run, err = r.RunLocal(context.Background(), helperJob(t, r, *now, time.Minute, "marker", "again").ID)
	if err != nil || run.Status != "error" || !strings.Contains(run.Output, "can reach the home") {
		t.Fatalf("a refused account: %+v, %v", run, err)
	}
	if _, err := os.Stat(filepath.Join(work, "again")); err == nil {
		t.Fatal("the script ran though the account was refused")
	}
}

// A canceled job is stopped by asking the gate first; Ada kills what it started only when the gate
// does not end within the grace, or cannot be asked. The script's child writes its file two
// seconds in, which shows whether the tree was still alive then.
func TestCanceledAccountScriptAsksTheGateBeforeKilling(t *testing.T) {
	for name, c := range map[string]struct {
		interrupt func(*os.Process) error
		grace     time.Duration
		atLeast   time.Duration
		child     bool
	}{
		"the gate ends when asked":           {func(p *os.Process) error { return p.Kill() }, time.Minute, 0, false},
		"the tree lives on through a grace":  {func(*os.Process) error { return nil }, 20 * time.Second, 0, true},
		"a gate that ignores it is killed":   {func(*os.Process) error { return nil }, 500 * time.Millisecond, 500 * time.Millisecond, false},
		"a gate that cannot be asked is too": {func(*os.Process) error { return errors.New("no such process") }, time.Minute, 0, false},
	} {
		t.Run(name, func(t *testing.T) {
			asked := make(chan time.Time, 1)
			r, now, _ := accountRunner(t, gatetest.Hang, func(p *os.Process) error {
				asked <- time.Now()
				return c.interrupt(p)
			})
			stopGrace = c.grace
			child := filepath.Join(t.TempDir(), "child")
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go func() {
				for ctx.Err() == nil {
					if _, err := os.Stat(child + ".ready"); err == nil {
						cancel()
					}
					time.Sleep(20 * time.Millisecond)
				}
			}()
			run, err := r.RunLocal(ctx, helperJob(t, r, *now, time.Minute, "parent", child).ID)
			ended := time.Now()
			if err != nil || run.Status != "canceled" {
				t.Fatalf("%+v, %v", run, err)
			}
			select {
			case at := <-asked:
				if waited := ended.Sub(at); waited < c.atLeast || waited > 15*time.Second {
					t.Fatalf("ended %v after asking the gate, want at least %v and well under the grace of %v", waited, c.atLeast, c.grace)
				}
			default:
				t.Fatal("the gate was not asked to stop")
			}
			if !c.child {
				time.Sleep(2500 * time.Millisecond)
			}
			if _, err := os.Stat(child); (err == nil) != c.child {
				t.Fatalf("the script's child wrote its file: %v, want %v", err == nil, c.child)
			}
		})
	}
}

func hostsJob(t *testing.T, r *Runner, now time.Time, hosts []string, args ...string) Job {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	j, err := r.Store.Add(Job{Kind: "script", Spec: "every 1m", Argv: append([]string{exe, "-test.run=TestScriptHelper", "--", "--schedule-helper"}, args...),
		Hosts: hosts, Budget: Budget{Timeout: time.Minute}}, now)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func gateState(t *testing.T, r *Runner) string {
	t.Helper()
	var dir string
	if err := r.Store.Memory.WithScheduleFiles(func(root *os.Root) error {
		dir = filepath.Join(root.Name(), "gate-state")
		return root.MkdirAll("gate-state", 0700)
	}); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestScriptContainerReachesItsHostsOnlyThroughTheProxy(t *testing.T) {
	r, now, rt := containerRunner(t, gatetest.Allow)
	r.Isolation.Egress = isolation.EgressAda
	r.Isolation.Proxy = isolationtest.LinuxProgram(t, false)
	isolationtest.ProxyLog(t, rt, "tunnel to \"api.example.com:443\"\nrefused \"other.example.com:443\": the job does not list this host\n")
	j := hostsJob(t, r, *now, []string{"api.example.com", "*.example.net"}, "exit", "0")
	run, err := r.RunLocal(context.Background(), j.ID)
	if err != nil || run.Status != "exit 0" || !strings.Contains(run.Output, `egress proxy refused "other.example.com:443": the job does not list this host`) {
		t.Fatalf("%+v, %v", run, err)
	}
	if strings.Contains(run.Output, "tunnel to") {
		t.Fatalf("the output lists the tunnels too: %q", run.Output)
	}
	networks := isolationtest.Calls(t, rt, "network")
	if len(networks) != 6 || len(networks[0]) != 5 || !strings.HasPrefix(networks[0][4], "ada-in-") {
		t.Fatalf("network calls %q", networks)
	}
	id := strings.TrimPrefix(networks[0][4], "ada-in-")
	inside, outside, proxy := "ada-in-"+id, "ada-out-"+id, "ada-proxy-"+id
	want := [][]string{{"create", "--internal", "--opt", "com.docker.network.bridge.gateway_mode_ipv4=isolated", inside}, {"inspect", inside},
		{"create", outside}, {"connect", "--alias", "ada-proxy", inside, proxy}, {"rm", inside}, {"rm", outside}}
	for i := range want {
		if !slices.Equal(networks[i], want[i]) {
			t.Fatalf("network call %d is %q, want %q", i, networks[i], want[i])
		}
	}
	calls := isolationtest.Calls(t, rt, "run")
	if len(calls) != 3 {
		t.Fatalf("want the proxy, the handshake and the run, got %d calls", len(calls))
	}
	joined := strings.Join(calls[0], "\n")
	for _, part := range []string{"--detach", "--name\n" + proxy, "--pull\nnever", "--network\n" + outside, "--read-only", "--cap-drop\nALL",
		"--security-opt\nno-new-privileges", "--user\n65534:65534", "--mount\ntype=bind,source=" + r.Isolation.Proxy + ",target=/opt/ada/ada,readonly",
		"--entrypoint\n/opt/ada/ada\nada-test-image\negress-proxy\n-listen\n:3128\n-host\napi.example.com\n-host\n*.example.net"} {
		if !strings.Contains(joined, part) {
			t.Fatalf("the proxy's arguments lack %q:\n%s", part, joined)
		}
	}
	// Ada's own proxy writes no audit, so it gets no folder for one.
	if strings.Contains(joined, "target=/var/lib/ada-gate") {
		t.Fatalf("Ada's proxy has an audit folder:\n%s", joined)
	}
	if left, _ := filepath.Glob(filepath.Join(gateState(t, r), "*proxy*")); len(left) != 0 {
		t.Fatalf("proxy folders %q", left)
	}
	for _, args := range calls[1:] {
		if n := flagValues(args, "--network"); !slices.Equal(n, []string{inside}) {
			t.Fatalf("the work's networks are %q, want only %s", n, inside)
		}
		env := flagValues(args, "--env")
		for _, e := range []string{"HTTPS_PROXY=http://ada-proxy:3128", "https_proxy=http://ada-proxy:3128", "NO_PROXY="} {
			if !slices.Contains(env, e) {
				t.Fatalf("the work's variables %q lack %s", env, e)
			}
		}
	}
	if rm := isolationtest.Calls(t, rt, "rm"); len(rm) != 2 || !slices.Equal(rm[1], []string{"--force", proxy}) {
		t.Fatalf("rm calls %q", rm)
	}
	if left, _ := filepath.Glob(filepath.Join(gateState(t, r), "egress-*")); len(left) != 0 {
		t.Fatalf("markers left: %q", left)
	}
}

func TestScriptContainerCanUseTheGateAsItsProxy(t *testing.T) {
	r, now, rt := containerRunner(t, gatetest.Allow)
	r.Isolation.Egress = isolation.EgressGate
	isolationtest.ProxyLog(t, rt, "refused \"other.example.com:443\": the job does not list this host\n")
	j := hostsJob(t, r, *now, []string{"api.example.com", "*.example.net"}, "exit", "0")
	run, err := r.RunLocal(context.Background(), j.ID)
	if err != nil || run.Status != "exit 0" || !strings.Contains(run.Output, `egress proxy refused "other.example.com:443"`) {
		t.Fatalf("%+v, %v", run, err)
	}
	calls := isolationtest.Calls(t, rt, "run")
	if len(calls) != 3 {
		t.Fatalf("want the proxy, the handshake and the run, got %d calls", len(calls))
	}
	proxy := flagValues(calls[0], "--name")[0]
	state := gateState(t, r)
	// The gate's proxy writes its audit as the work's gate does, into a folder of its own.
	user := "65534:65534"
	if uid := os.Getuid(); uid > 0 {
		user = strconv.Itoa(uid) + ":" + strconv.Itoa(os.Getgid())
	}
	joined := strings.Join(calls[0], "\n")
	for _, part := range []string{"--detach", "--name\n" + proxy, "--pull\nnever", "--network\nada-out-" + strings.TrimPrefix(proxy, "ada-proxy-"),
		"--read-only", "--cap-drop\nALL", "--security-opt\nno-new-privileges", "--pids-limit\n64", "--user\n" + user,
		"--mount\ntype=bind,source=" + r.Gate.Path + ",target=/opt/adanext-exec/adanext-exec,readonly",
		"--mount\ntype=bind,source=" + filepath.Join(state, proxy) + ",target=/var/lib/ada-gate\n",
		"--entrypoint\n/opt/adanext-exec/adanext-exec\nada-test-image\negress\n--listen\n:3128\n--audit-dir\n/var/lib/ada-gate/adanext-exec/audit\n--host\napi.example.com\n--host\n*.example.net"} {
		if !strings.Contains(joined, part) {
			t.Fatalf("the proxy's arguments lack %q:\n%s", part, joined)
		}
	}
	kept, err := os.ReadFile(filepath.Join(state, "adanext-exec", "audit", "2026-01-01.jsonl"))
	if err != nil || !strings.Contains(string(kept), `"outcome":"listening"`) {
		t.Fatalf("the proxy's audit was not kept: %q, %v", kept, err)
	}
	if left, _ := filepath.Glob(filepath.Join(state, "*proxy*")); len(left) != 0 {
		t.Fatalf("the proxy's audit folder is left: %q", left)
	}
}

func TestScriptHostsAreRefusedWhereNothingHoldsTheJobToThem(t *testing.T) {
	for name, c := range map[string]struct {
		set  func(r *Runner)
		want string
	}{
		"no isolation":      {func(r *Runner) { r.Isolation = nil }, "isolation.mode none does not limit its network"},
		"user mode":         {func(r *Runner) { r.Isolation = &isolation.Settings{Mode: isolation.User} }, "isolation.mode user does not limit its network"},
		"no egress setting": {func(r *Runner) {}, "isolation.egress is not set"},
		"a dynamic proxy": {func(r *Runner) {
			r.Isolation.Egress, r.Isolation.Proxy = isolation.EgressAda, isolationtest.LinuxProgram(t, true)
		}, "needs the system's C library"},
		"a proxy that is none": {func(r *Runner) {
			r.Isolation.Egress, r.Isolation.Proxy = isolation.EgressAda, filepath.Join(t.TempDir(), "none")
		}, "is not a Linux program"},
	} {
		t.Run(name, func(t *testing.T) {
			r, now, rt := containerRunner(t, gatetest.Allow)
			c.set(r)
			marker := filepath.Join(t.TempDir(), "ran")
			run, err := r.RunLocal(context.Background(), hostsJob(t, r, *now, []string{"api.example.com"}, "marker", marker).ID)
			if err != nil || run.Status != "error" || !strings.Contains(run.Output, c.want) {
				t.Fatalf("%+v, %v, want %q", run, err, c.want)
			}
			if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the script ran: %v", err)
			}
			if calls := isolationtest.Calls(t, rt, "run"); len(calls) != 0 {
				t.Fatalf("the runtime started %d containers", len(calls))
			}
		})
	}
}

func TestScriptEgressThatFailsToStartRunsNothing(t *testing.T) {
	r, now, rt := containerRunner(t, gatetest.Allow)
	r.Isolation.Egress = isolation.EgressAda
	r.Isolation.Proxy = isolationtest.LinuxProgram(t, false)
	isolationtest.FailStep(t, rt, "network connect")
	marker := filepath.Join(t.TempDir(), "ran")
	run, err := r.RunLocal(context.Background(), hostsJob(t, r, *now, []string{"api.example.com"}, "marker", marker).ID)
	if err != nil || run.Status != "error" || !strings.Contains(run.Output, "connect the egress proxy") {
		t.Fatalf("%+v, %v", run, err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the script ran: %v", err)
	}
	if calls := isolationtest.Calls(t, rt, "run"); len(calls) != 1 || !slices.Contains(calls[0], "--detach") {
		t.Fatalf("the runtime started more than the proxy: %q", calls)
	}
}

func TestScriptContainerRemovesTheNetworksOfAnUnfinishedRun(t *testing.T) {
	r, now, rt := containerRunner(t, gatetest.Allow)
	if err := os.WriteFile(filepath.Join(gateState(t, r), "egress-0123abcd"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if run, err := r.RunLocal(context.Background(), helperJob(t, r, *now, time.Minute, "exit", "0").ID); err != nil || run.Status != "exit 0" {
		t.Fatalf("%+v, %v", run, err)
	}
	networks := isolationtest.Calls(t, rt, "network")
	if len(networks) != 2 || !slices.Equal(networks[0], []string{"rm", "ada-in-0123abcd"}) || !slices.Equal(networks[1], []string{"rm", "ada-out-0123abcd"}) {
		t.Fatalf("network calls %q", networks)
	}
	if rm := isolationtest.Calls(t, rt, "rm"); len(rm) != 2 || !slices.Equal(rm[1], []string{"--force", "ada-proxy-0123abcd"}) {
		t.Fatalf("rm calls %q", rm)
	}
	if _, err := os.Stat(filepath.Join(gateState(t, r), "egress-0123abcd")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the marker is left: %v", err)
	}
}

// TestScriptEgressInARealContainer shows, with a real runtime, the real gate and each proxy,
// that a job with hosts has no way out but the proxy, and that the proxy turns away a host the job
// does not list and a listed name that leads to the host itself. CI runs it on Linux. Nothing here
// reaches the internet: the one listed host that resolves is localhost.
func TestScriptEgressInARealContainer(t *testing.T) {
	for _, egress := range []string{isolation.EgressAda, isolation.EgressGate} {
		t.Run(egress, func(t *testing.T) { realEgress(t, egress) })
	}
}

// realEgress runs a job that lists hosts in a real container, its proxy chosen by egress.
func realEgress(t *testing.T, egress string) {
	image, gate, proxy := os.Getenv("ADA_TEST_CONTAINER_IMAGE"), os.Getenv("ADA_TEST_CONTAINER_GATE"), os.Getenv("ADA_TEST_CONTAINER_PROXY")
	if image == "" || gate == "" || proxy == "" {
		if os.Getenv("CI") != "" && runtime.GOOS == "linux" {
			t.Fatal("ADA_TEST_CONTAINER_IMAGE, ADA_TEST_CONTAINER_GATE and ADA_TEST_CONTAINER_PROXY are not set in CI")
		}
		t.Skip("ADA_TEST_CONTAINER_IMAGE, ADA_TEST_CONTAINER_GATE and ADA_TEST_CONTAINER_PROXY are not set")
	}
	policy := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(policy, []byte(`{"version":1,"rules":[{"name":"ada-test-refuse","match":"refuse-me","decision":"refuse"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	r, now := fixture(t)
	r.Gate = &execgate.Gate{Path: gate, Policy: policy}
	rt := os.Getenv("ADA_TEST_CONTAINER_RUNTIME")
	r.Isolation = &isolation.Settings{Mode: isolation.Container, Runtime: rt, Image: image, Gate: gate, Egress: egress}
	if egress == isolation.EgressAda {
		r.Isolation.Proxy = proxy
	}
	if rt == "" {
		rt = "docker"
	}
	// A service on every address of the host: the job's network must not lead to it.
	listener, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	reached := make(chan struct{}, 1)
	go func() {
		if c, err := listener.Accept(); err == nil {
			c.Close()
			reached <- struct{}{}
		}
	}()
	port := strconv.Itoa(listener.Addr().(*net.TCPAddr).Port)
	// Traced, so a failed check names its line in the job's output. A probe that must fail is
	// written "probe && exit 1": set -e ignores a command that starts with "!".
	script := `set -ex
test "$HTTPS_PROXY" = http://ada-proxy:3128
test "$(ls /sys/class/net | sort | tr '\n' ' ')" = "eth0 lo "
nc -w 3 192.0.2.1 443 </dev/null 2>/dev/null && exit 1
timeout 5 nslookup -type=a ada-proxy.
timeout 5 nslookup -type=a example.com. && exit 1
gw=$(ip -4 route | awk '/dev eth0/ { split($1, n, "[./]"); print n[1] "." n[2] "." n[3] "." n[4] + 1; exit }')
test -n "$gw"
nc -w 3 "$gw" HOST_PORT </dev/null 2>/dev/null && exit 1
test -z "$(ip -6 addr show dev eth0 | grep inet6)"
ask() { printf 'CONNECT %s:443 HTTP/1.1\r\nHost: %s:443\r\n\r\n' "$1" "$1" | nc -w 5 ada-proxy 3128 | head -n 1; }
ask other.example.invalid | grep -q ' 403 '
ask localhost | grep -q ' 403 '
ask api.example.invalid | grep -q ' 502 '
echo egress-held`
	j, err := r.Store.Add(Job{Kind: "script", Spec: "every 1m", Hosts: []string{"localhost", "api.example.invalid"}, Budget: Budget{Timeout: time.Minute},
		Argv: []string{"sh", "-c", strings.ReplaceAll(script, "HOST_PORT", port)}}, *now)
	if err != nil {
		t.Fatal(err)
	}
	run, err := r.RunLocal(context.Background(), j.ID)
	if err != nil || run.Status != "exit 0" || !strings.Contains(run.Output, "egress-held") {
		t.Fatalf("egress did not hold: %+v, %v", run, err)
	}
	select {
	case <-reached:
		t.Fatal("the job reached a service on the host")
	default:
	}
	for _, line := range []string{`egress proxy refused "other.example.invalid:443": the job does not list this host`,
		`egress proxy refused "localhost:443": the name resolves to no public address`} {
		if !strings.Contains(run.Output, line) {
			t.Fatalf("the output lacks %q:\n%s", line, run.Output)
		}
	}
	if egress == isolation.EgressGate {
		// The gate's proxy wrote a line for each connection, kept with the gate's own audit.
		files, _ := filepath.Glob(filepath.Join(gateState(t, r), "adanext-exec", "audit", "*.jsonl"))
		var audit strings.Builder
		for _, f := range files {
			data, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			audit.Write(data)
		}
		for _, part := range []string{`"outcome":"listening"`, `"target":"other.example.invalid:443","outcome":"refused"`, `"target":"localhost:443","outcome":"refused"`} {
			if !strings.Contains(audit.String(), part) {
				t.Fatalf("the kept audit lacks %s:\n%s", part, audit.String())
			}
		}
		if left, _ := filepath.Glob(filepath.Join(gateState(t, r), "*proxy*")); len(left) != 0 {
			t.Fatalf("proxy folders left: %q", left)
		}
	}
	for _, args := range [][]string{{"ps", "--all", "--quiet", "--filter", "name=ada-proxy-"}, {"network", "ls", "--quiet", "--filter", "name=ada-in-"}, {"network", "ls", "--quiet", "--filter", "name=ada-out-"}} {
		if out, err := exec.Command(rt, args...).CombinedOutput(); err != nil || strings.TrimSpace(string(out)) != "" {
			t.Fatalf("%s %q left: %s, %v", rt, args, out, err)
		}
	}
}
