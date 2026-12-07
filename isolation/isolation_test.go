package isolation

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/cristiangirlea/adanext-ada/internal/execgate"
	"github.com/cristiangirlea/adanext-ada/isolation/isolationtest"
)

func TestValidate(t *testing.T) {
	gate := filepath.Join(t.TempDir(), "adanext-exec")
	ok := []Settings{{}, {Mode: None}, {Mode: Container, Image: "alpine", Gate: gate},
		{Mode: Container, Image: "alpine", Gate: gate, Egress: EgressAda}, {Mode: Container, Image: "alpine", Gate: gate, Egress: EgressAda, Proxy: gate},
		{Mode: Container, Image: "alpine", Gate: gate, Egress: EgressGate}}
	user := map[string]Settings{"not available on " + runtime.GOOS: {Mode: User, Account: "ada-work", Work: gate}}
	if accountMode {
		ok = append(ok, Settings{Mode: User, Account: "ada-work", Work: gate})
		user = map[string]Settings{
			"isolation.account must name": {Mode: User, Work: gate},
			"isolation.account must":      {Mode: User, Account: "-u", Work: gate},
			"isolation.account":           {Mode: User, Account: "a b", Work: gate},
			"isolation.work must be":      {Mode: User, Account: "ada-work", Work: "work"},
		}
	}
	for want, s := range user {
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%+v: %v", s, err)
		}
	}
	for _, s := range ok {
		if err := s.Validate(); err != nil {
			t.Fatalf("%+v: %v", s, err)
		}
	}
	for want, s := range map[string]Settings{
		"must be none, container":                {Mode: "vm"},
		"isolation.image":                        {Mode: Container, Gate: gate},
		"absolute path":                          {Mode: Container, Image: "alpine", Gate: "adanext-exec"},
		"must be none, contain":                  {Mode: "Container"},
		"isolation.egress must":                  {Mode: Container, Image: "alpine", Gate: gate, Egress: "squid"},
		"the gate (isolation.gate) is the proxy": {Mode: Container, Image: "alpine", Gate: gate, Egress: EgressGate, Proxy: gate},
		"isolation.proxy must":                   {Mode: Container, Image: "alpine", Gate: gate, Egress: EgressAda, Proxy: "ada"},
		"container only":                         {Mode: User, Account: "ada-work", Work: gate, Egress: EgressAda},
	} {
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%+v: %v", s, err)
		}
	}
	err := Settings{Mode: Container, Image: "alpine"}.Validate()
	if runtime.GOOS == "linux" && err != nil || runtime.GOOS != "linux" && (err == nil || !strings.Contains(err.Error(), "Linux adanext-exec")) {
		t.Fatalf("no isolation.gate on %s: %v", runtime.GOOS, err)
	}
}

func TestIsolated(t *testing.T) {
	on := Settings{Mode: Container, Image: "alpine"}
	ctx := context.Background()
	if !on.Isolated(ctx) || on.Isolated(WithLocal(ctx)) || (Settings{}).Isolated(ctx) {
		t.Fatal("only work from outside the desktop runs isolated, and only with a mode set")
	}
	if !(Settings{Mode: User}).Isolated(ctx) {
		t.Fatal("work for the low-privilege account does not count as isolated")
	}
}

func TestPrepareRefusals(t *testing.T) {
	dir := t.TempDir()
	s := Settings{Mode: Container, Image: "alpine", Runtime: filepath.Join(dir, "no-runtime"), Gate: filepath.Join(dir, "gate")}
	if _, err := s.Prepare(execgate.Gate{}, dir, dir, nil, nil); err == nil || !strings.Contains(err.Error(), "isolation.runtime") {
		t.Fatal(err)
	}
	for _, s := range []Settings{{Mode: "vm"}, {Mode: User, Account: "ada-work", Work: dir}} {
		if _, err := s.Prepare(execgate.Gate{}, dir, dir, nil, nil); err == nil {
			t.Fatalf("prepared a container for mode %q", s.Mode)
		}
	}
	if _, err := (Settings{Mode: Container, Image: "alpine", Gate: s.Gate}).PrepareAccount(execgate.Gate{}, nil, nil); err == nil {
		t.Fatal("prepared an account for container mode")
	}
}

func TestPrepareKeepsTheUserIDsUnderPodman(t *testing.T) {
	dir := t.TempDir()
	for name, want := range map[string]bool{"podman": true, "docker": false} {
		rt := filepath.Join(dir, name)
		if runtime.GOOS == "windows" {
			rt += ".exe"
		}
		if err := os.WriteFile(rt, nil, 0700); err != nil {
			t.Fatal(err)
		}
		s := Settings{Mode: Container, Image: "alpine", Runtime: rt, Gate: filepath.Join(dir, "gate")}
		r, err := s.Prepare(execgate.Gate{}, dir, dir, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		argv, err := r.Gate.Wrap([]string{gatePath, "check"})
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(argv, "--userns=keep-id") != want || !slices.Contains(argv, "--user") || argv[len(argv)-1] != "check" {
			t.Fatalf("%s: %q", name, argv)
		}
	}
}

func TestMain(m *testing.M) {
	isolationtest.Main()
	os.Exit(m.Run())
}

// auditDay is a name the gate gives its audit file for one day.
const auditDay = "2026-12-04.jsonl"

func TestRemoveKeepsTheAuditAndReportsFailures(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	rt := isolationtest.Install(t)
	// A call folder a stopped Ada left behind is merged and removed with this run's own.
	stale := filepath.Join(state, "ada-stale", "adanext-exec", "audit")
	if err := os.MkdirAll(stale, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, auditDay), []byte(`{"call":"stale"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s := Settings{Mode: Container, Image: "alpine", Runtime: rt, Gate: filepath.Join(dir, "gate")}
	r, err := s.Prepare(execgate.Gate{Policy: filepath.Join(dir, "policy.json")}, dir, state, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(dir, "outside")
	if err := os.WriteFile(secret, []byte("not audit"), 0600); err != nil {
		t.Fatal(err)
	}
	var calls []string
	for i := range 2 {
		argv, err := r.Gate.Wrap([]string{gatePath, "run"})
		if err != nil {
			t.Fatal(err)
		}
		name := argv[slices.Index(argv, "--name")+1]
		calls = append(calls, name)
		audit := filepath.Join(state, name, "adanext-exec", "audit")
		if err := os.MkdirAll(audit, 0700); err != nil {
			t.Fatal(err)
		}
		files := map[string]string{auditDay: `{"call":` + strconv.Itoa(i) + "}\n"}
		if i == 1 {
			// The cap is per call: the first file uses it up, so the second adds nothing.
			files[auditDay] += strings.Repeat("x", auditLimit+10)
			files["2026-12-05.jsonl"] = "{\"over\":true}\n"
		}
		// Only the gate's day files are kept, not whatever else the work left there.
		files["planted.txt"] = "not audit\n"
		for file, data := range files {
			if err := os.WriteFile(filepath.Join(audit, file), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		// A link the work planted must not pull a file from outside into the audit.
		if err := os.Symlink(secret, filepath.Join(audit, "2026-12-03.jsonl")); err != nil {
			if runtime.GOOS != "windows" {
				t.Fatal(err)
			}
			t.Logf("no link to test here: %v", err)
		}
		if err := os.Mkdir(filepath.Join(audit, "2026-12-02.jsonl"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	keptDir := filepath.Join(state, "adanext-exec", "audit")
	// A failed rm leaves every folder: the next run tries the same names again.
	isolationtest.FailRemove(t, rt)
	if err := r.Remove(); err == nil || !strings.Contains(err.Error(), "remove containers ada-stale "+calls[0]+" "+calls[1]) {
		t.Fatalf("a failed rm was not reported: %v", err)
	}
	for _, name := range append(calls, "ada-stale") {
		if _, err := os.Stat(filepath.Join(state, name)); err != nil {
			t.Fatalf("a call folder went after a failed rm: %v", err)
		}
	}
	if _, err := os.Stat(keptDir); !os.IsNotExist(err) {
		t.Fatalf("audit kept after a failed rm: %v", err)
	}
	if err := os.Remove(rt + ".rm-fails"); err != nil {
		t.Fatal(err)
	}
	r, err = s.Prepare(execgate.Gate{Policy: filepath.Join(dir, "policy.json")}, dir, state, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The over-cap call's cut is reported, not hidden.
	if err := r.Remove(); err == nil || !strings.Contains(err.Error(), "the gate's audit of "+calls[1]+" was cut at") {
		t.Fatalf("the cut was not reported: %v", err)
	}
	rms := isolationtest.Calls(t, rt, "rm")
	if len(rms) != 2 || len(rms[1]) != 4 || !slices.Contains(rms[1], calls[0]) || !slices.Contains(rms[1], calls[1]) || !slices.Contains(rms[1], "ada-stale") {
		t.Fatalf("rm calls %q", rms)
	}
	kept, err := os.ReadFile(filepath.Join(keptDir, auditDay))
	if err != nil || !strings.Contains(string(kept), `{"call":"stale"}`+"\n") || !strings.Contains(string(kept), `{"call":0}`+"\n") || !strings.Contains(string(kept), `{"call":1}`+"\n") {
		t.Fatalf("kept audit: %q, %v", kept[:min(len(kept), 80)], err)
	}
	// The cut line is ended and the cap holds: at most the limit, plus the added line end, per call.
	if small := len(`{"call":"stale"}`+"\n") + len(`{"call":0}`+"\n"); len(kept) > small+auditLimit+1 || !strings.Contains(string(kept), "x\n") {
		t.Fatalf("kept audit: %d bytes", len(kept))
	}
	entries, err := os.ReadDir(keptDir)
	if err != nil || len(entries) != 1 {
		t.Fatalf("kept files %v, %v: only the day file within the cap belongs there", entries, err)
	}
	for _, name := range append(calls, "ada-stale") {
		for _, folder := range []string{name, "done-" + strings.TrimPrefix(name, "ada-")} {
			if _, err := os.Stat(filepath.Join(state, folder)); !os.IsNotExist(err) {
				t.Fatalf("the call's own audit folder is left: %v", err)
			}
		}
	}
}

func TestRemoveListsOnlyPartOfACrowdedAudit(t *testing.T) {
	dir, state := t.TempDir(), t.TempDir()
	rt := isolationtest.Install(t)
	r, err := Settings{Mode: Container, Image: "alpine", Runtime: rt, Gate: filepath.Join(dir, "gate")}.Prepare(execgate.Gate{Policy: filepath.Join(dir, "policy.json")}, dir, state, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	argv, err := r.Gate.Wrap([]string{gatePath, "run"})
	if err != nil {
		t.Fatal(err)
	}
	audit := filepath.Join(state, argv[slices.Index(argv, "--name")+1], "adanext-exec", "audit")
	if err := os.MkdirAll(audit, 0700); err != nil {
		t.Fatal(err)
	}
	for i := range auditEntryLimit + 1 {
		if err := os.WriteFile(filepath.Join(audit, strconv.Itoa(i)), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.Remove(); err == nil || !strings.Contains(err.Error(), "the rest were not kept") {
		t.Fatalf("a crowded audit folder was not reported: %v", err)
	}
}

func TestPrepareRefusesWhatItCannotMount(t *testing.T) {
	dir := t.TempDir()
	rt := filepath.Join(dir, "docker")
	if runtime.GOOS == "windows" {
		rt += ".exe"
	}
	if err := os.WriteFile(rt, nil, 0700); err != nil {
		t.Fatal(err)
	}
	s := Settings{Mode: Container, Image: "alpine", Runtime: rt, Gate: filepath.Join(dir, "gate")}
	if _, err := s.Prepare(execgate.Gate{Policy: "policy.json"}, dir, dir, nil, nil); err == nil || !strings.Contains(err.Error(), "exec.policy must be an absolute path") {
		t.Fatal(err)
	}
	if _, err := s.Prepare(execgate.Gate{}, filepath.Join(dir, "a,readonly=false"), dir, nil, nil); err == nil || !strings.Contains(err.Error(), "comma") {
		t.Fatal(err)
	}
	if runtime.GOOS == "linux" {
		s.Gate = ""
		if _, err := s.Prepare(execgate.Gate{Path: filepath.Join(dir, "missing")}, dir, dir, nil, nil); err == nil || !strings.Contains(err.Error(), "exec.path") {
			t.Fatal(err)
		}
	}
}

func TestRemoveReportsAnAuditFolderItCannotDelete(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs a folder the test's user cannot write to")
	}
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	rt := filepath.Join(dir, "docker")
	if err := os.WriteFile(rt, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	r, err := Settings{Mode: Container, Image: "alpine", Runtime: rt, Gate: filepath.Join(dir, "gate")}.Prepare(execgate.Gate{Policy: filepath.Join(dir, "policy.json")}, dir, state, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	argv, err := r.Gate.Wrap([]string{gatePath, "run"})
	if err != nil {
		t.Fatal(err)
	}
	name := argv[slices.Index(argv, "--name")+1]
	audit := filepath.Join(state, name, "adanext-exec", "audit")
	if err := os.MkdirAll(audit, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(audit, auditDay), []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// As with files a remapped container user wrote: Ada can read them but not delete them.
	if err := os.Chmod(audit, 0500); err != nil {
		t.Fatal(err)
	}
	// Remove renames the folder before it deletes it.
	done := filepath.Join(state, "done-"+strings.TrimPrefix(name, "ada-"), "adanext-exec", "audit")
	t.Cleanup(func() { os.Chmod(audit, 0700); os.Chmod(done, 0700) })
	if err := r.Remove(); err == nil || !strings.Contains(err.Error(), "remove the gate's audit folder") {
		t.Fatalf("a call folder left behind was not reported: %v", err)
	}
}

func TestALeftoverCallIsRemovedAndMergedOnce(t *testing.T) {
	if runtime.GOOS == "windows" || os.Getuid() == 0 {
		t.Skip("needs a shell runtime and a folder the test's user cannot write to")
	}
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	stale := filepath.Join(state, "ada-stale", "adanext-exec", "audit")
	if err := os.MkdirAll(stale, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, auditDay), []byte(`{"call":"stale"}`+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	// As with files a remapped container user wrote: Ada can read them but not delete them.
	if err := os.Chmod(stale, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, name := range []string{"ada-stale", "done-stale"} {
			os.Chmod(filepath.Join(state, name, "adanext-exec", "audit"), 0700)
		}
	})
	rt := filepath.Join(dir, "docker")
	script := "#!/bin/sh\necho \"$@\" >> " + rt + ".calls\nexit 0\n"
	if err := os.WriteFile(rt, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	for round := range 2 {
		r, err := Settings{Mode: Container, Image: "alpine", Runtime: rt, Gate: filepath.Join(dir, "gate")}.Prepare(execgate.Gate{Policy: filepath.Join(dir, "policy.json")}, dir, state, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Remove(); err == nil || !strings.Contains(err.Error(), "remove the gate's audit folder") {
			t.Fatalf("round %d: a folder left behind was not reported: %v", round, err)
		}
		kept, err := os.ReadFile(filepath.Join(state, "adanext-exec", "audit", auditDay))
		if err != nil || string(kept) != `{"call":"stale"}`+"\n" {
			t.Fatalf("round %d: kept audit %q, %v", round, kept, err)
		}
	}
	// The container a stopped Ada left may still run: it is removed with the folder.
	if calls, err := os.ReadFile(rt + ".calls"); err != nil || !strings.Contains(string(calls), "rm --force ada-stale") {
		t.Fatalf("runtime calls %q, %v", calls, err)
	}
}

func TestOnlyGone(t *testing.T) {
	names := []string{"ada-a", "ada-b"}
	for out, want := range map[string]bool{
		"Error response from daemon: No such container: ada-b\n":        true,
		"ada-a\nError response from daemon: No such container: ada-b\n": true,
		"ada-a\nError: the daemon is busy\n":                            false,
		"":                                                              false,
		"ada-c\n":                                                       false,
	} {
		if got := onlyGone(out, names); got != want {
			t.Errorf("onlyGone(%q) = %v, want %v", out, got, want)
		}
	}
}
