package schedule

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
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
