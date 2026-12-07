package schedule

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/internal/execgate"
	"github.com/cristiangirlea/adanext-ada/internal/execgate/gatetest"
	"github.com/cristiangirlea/adanext-ada/isolation"
	"github.com/cristiangirlea/adanext-ada/isolation/isolationtest"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == isolation.RunAsCommand {
		// The test binary as the launcher that starts the gate as the account on Windows.
		os.Exit(isolation.RunAs(os.Args[2:]))
	}
	gatetest.Main()
	isolationtest.Main()
	os.Exit(m.Run())
}

func helperJob(t *testing.T, r *Runner, now time.Time, timeout time.Duration, args ...string) Job {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	j, err := r.Store.Add(Job{Kind: "script", Spec: "every 1m", Argv: append([]string{exe, "-test.run=TestScriptHelper", "--", "--schedule-helper"}, args...), Budget: Budget{Timeout: timeout}}, now)
	if err != nil {
		t.Fatal(err)
	}
	return j
}

func TestScriptRunsOnlyThroughTheGate(t *testing.T) {
	r, now := fixture(t)
	j := helperJob(t, r, *now, time.Minute, "marker", filepath.Join(t.TempDir(), "ran"))
	marker := j.Argv[len(j.Argv)-1]
	cases := []struct {
		name string
		gate *execgate.Gate
		want string
	}{
		{"no gate", nil, "only through adanext-exec"},
		{"missing binary", &execgate.Gate{Path: filepath.Join(t.TempDir(), "adanext-exec")}, "exec.path"},
		{"another protocol", gatetest.Install(t, gatetest.Old), "does not answer adanext-exec/1"},
		{"unusable policy", gatetest.Install(t, gatetest.Unusable), "cannot judge commands: the policy cannot be used"},
		{"not run", gatetest.Install(t, gatetest.NotRun), "did not run the script: adanext-exec: the command cannot be contained"},
	}
	for _, c := range cases {
		r.Gate = c.gate
		run, err := r.RunLocal(context.Background(), j.ID)
		if err != nil || run.Status != "error" || !strings.Contains(run.Output, c.want) {
			t.Fatalf("%s: %+v, %v", c.name, run, err)
		}
		if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: the script ran without the gate: %v", c.name, err)
		}
	}
}

func TestScriptRefusedByThePolicy(t *testing.T) {
	r, now := fixture(t)
	r.Gate = gatetest.Install(t, gatetest.Refuse)
	j := helperJob(t, r, *now, time.Minute, "marker", filepath.Join(t.TempDir(), "ran"))
	run, err := r.RunLocal(context.Background(), j.ID)
	if err != nil || run.Status != "refused" || !strings.Contains(run.Output, "rule ada-test") {
		t.Fatalf("%+v, %v", run, err)
	}
	if _, err := os.Stat(j.Argv[len(j.Argv)-1]); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused script ran", err)
	}
}

func TestScriptGateArgumentsAndOwnExitCodes(t *testing.T) {
	r, now := fixture(t)
	r.Gate = gatetest.Install(t, gatetest.Allow)
	for _, code := range []string{"124", "125", "126", "120"} {
		run, err := r.RunLocal(context.Background(), helperJob(t, r, *now, 90*time.Second, "exit", code).ID)
		if err != nil || run.Status != "exit "+code || !strings.Contains(run.Output, "own message") || !strings.Contains(run.Output, "own output") {
			t.Fatalf("a script's own %s is the gate's: %+v, %v", code, run, err)
		}
	}
	j := helperJob(t, r, *now, 90*time.Second, "exit", "0")
	if _, err := r.RunLocal(context.Background(), j.ID); err != nil {
		t.Fatal(err)
	}
	args := gatetest.Args(t, r.Gate)
	for _, want := range []string{"run\n--agent\nada\n--session\nschedule:" + j.ID, "--timeout\n1m30s", "--policy\n" + r.Gate.Policy, "--\n" + j.Argv[0]} {
		if !strings.Contains(args, want) {
			t.Fatalf("gate arguments lack %q:\n%s", want, args)
		}
	}
}

func TestScriptBackstopWhenTheGateHangs(t *testing.T) {
	r, now := fixture(t)
	r.Gate = gatetest.Install(t, gatetest.Hang)
	old := gateGrace
	// The child writes its file two seconds after it starts; the backstop must come well before.
	gateGrace = 200 * time.Millisecond
	t.Cleanup(func() { gateGrace = old })
	child := filepath.Join(t.TempDir(), "child")
	started := time.Now()
	run, err := r.RunLocal(context.Background(), helperJob(t, r, *now, time.Second, "parent", child).ID)
	if err != nil || run.Status != "timeout" || time.Since(started) > 30*time.Second {
		t.Fatalf("%+v, %v after %v", run, err, time.Since(started))
	}
	if _, err := os.Stat(child + ".ready"); err != nil {
		t.Fatal("the descendant did not start", err)
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(child); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the script's descendant survived the backstop", err)
	}
}

// ADA_TEST_ADANEXT_EXEC names a real adanext-exec binary; CI installs the pinned release.
func TestScriptThroughTheRealGate(t *testing.T) {
	path := os.Getenv("ADA_TEST_ADANEXT_EXEC")
	if path == "" {
		// CI installs the gate on Linux and macOS, so a skip there would hide a failure.
		if os.Getenv("CI") != "" && runtime.GOOS != "windows" {
			t.Fatal("ADA_TEST_ADANEXT_EXEC is not set in CI")
		}
		t.Skip("ADA_TEST_ADANEXT_EXEC is not set")
	}
	state := t.TempDir()
	// The gate's audit goes under the user's state directory; keep it out of the real one.
	t.Setenv("LOCALAPPDATA", state)
	t.Setenv("XDG_STATE_HOME", state)
	if runtime.GOOS == "darwin" {
		t.Setenv("HOME", state)
	}
	policy := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(policy, []byte(`{"version":1,"rules":[{"name":"ada-test-refuse","match":"refuse-me","decision":"refuse"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	r, now := fixture(t)
	r.Gate = &execgate.Gate{Path: path, Policy: policy}

	run, err := r.RunLocal(context.Background(), helperJob(t, r, *now, time.Minute, "exit", "3").ID)
	if err != nil || run.Status != "exit 3" || !strings.Contains(run.Output, "the script's own message") {
		t.Fatalf("allowed: %+v, %v", run, err)
	}
	marker := filepath.Join(t.TempDir(), "refuse-me")
	run, err = r.RunLocal(context.Background(), helperJob(t, r, *now, time.Minute, "marker", marker).ID)
	if err != nil || run.Status != "refused" || !strings.Contains(run.Output, "ada-test-refuse") {
		t.Fatalf("refused: %+v, %v", run, err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a refused script ran", err)
	}
	child := filepath.Join(t.TempDir(), "child")
	run, err = r.RunLocal(context.Background(), helperJob(t, r, *now, time.Second, "parent", child).ID)
	if err != nil || run.Status != "timeout" {
		t.Fatalf("timeout: %+v, %v", run, err)
	}
	if _, err := os.Stat(child + ".ready"); err != nil {
		t.Fatal("the descendant did not start", err)
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(child); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("the script's descendant survived the gate's timeout", err)
	}
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(bad, []byte(`{"version":9}`), 0600); err != nil {
		t.Fatal(err)
	}
	r.Gate = &execgate.Gate{Path: path, Policy: bad}
	run, err = r.RunLocal(context.Background(), helperJob(t, r, *now, time.Minute, "marker", marker).ID)
	if err != nil || run.Status != "error" || !strings.Contains(run.Output, "cannot judge commands") {
		t.Fatalf("unusable policy: %+v, %v", run, err)
	}
	if runtime.GOOS == "linux" {
		// The user's own policy is found through XDG_CONFIG_HOME, which Ada passes to the gate.
		config := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", config)
		if err := os.MkdirAll(filepath.Join(config, "adanext-exec"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(config, "adanext-exec", "policy.json"), []byte(`{"version":1,"rules":[{"name":"ada-user-policy","match":"refuse-me","decision":"refuse"}]}`), 0600); err != nil {
			t.Fatal(err)
		}
		r.Gate = &execgate.Gate{Path: path}
		run, err = r.RunLocal(context.Background(), helperJob(t, r, *now, time.Minute, "marker", marker).ID)
		if err != nil || run.Status != "refused" || !strings.Contains(run.Output, "ada-user-policy") {
			t.Fatalf("the user's policy: %+v, %v", run, err)
		}
	}
	base := state
	if runtime.GOOS == "darwin" {
		base = filepath.Join(state, "Library", "Application Support")
	}
	audit, _ := filepath.Glob(filepath.Join(base, "adanext-exec", "audit", "*"))
	if len(audit) == 0 {
		t.Fatal("the gate wrote no audit line under", state)
	}
}
