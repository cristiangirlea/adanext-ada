//go:build unix

package isolation

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/cristiangirlea/adanext-ada/internal/execgate"
)

func TestAccountPermissionBits(t *testing.T) {
	a := account{uid: 2000, gids: []uint32{2000, 3000}}
	for _, c := range []struct {
		name     string
		uid, gid uint32
		mode     os.FileMode
		want     uint32
		ok       bool
	}{
		{"its own file", 2000, 9, 0o700, 7, true},
		{"its own file it closed to itself", 2000, 2000, 0o077, 4, false},
		{"its group's", 1000, 3000, 0o750, 5, true},
		{"its group's, no write", 1000, 3000, 0o750, 2, false},
		{"its group shut out while others are let in", 1000, 3000, 0o705, 4, false},
		{"someone else's, open", 1000, 1000, 0o755, 5, true},
		{"someone else's, closed", 1000, 1000, 0o750, 1, false},
		{"someone else's, written by all", 1000, 1000, 0o777, 2, true},
	} {
		if got := a.allowed(c.uid, c.gid, c.mode, c.want); got != c.ok {
			t.Errorf("%s: allowed = %v, want %v", c.name, got, c.ok)
		}
	}
}

// fakeOwners answers for the paths it names and calls everything else root's, closed to writes.
func fakeOwners(t *testing.T, owners map[string][3]uint32) {
	t.Helper()
	old := statOwner
	statOwner = func(path string) (uint32, uint32, os.FileMode, error) {
		if o, ok := owners[path]; ok {
			return o[0], o[1], os.FileMode(o[2]), nil
		}
		return 0, 0, 0o755, nil
	}
	t.Cleanup(func() { statOwner = old })
}

func TestCanNeedsEveryFolderAbove(t *testing.T) {
	a := account{uid: 2000, gids: []uint32{2000}}
	fakeOwners(t, map[string][3]uint32{
		"/home/owner":           {1000, 1000, 0o700},
		"/home/owner/data":      {1000, 1000, 0o755},
		"/srv/work":             {1000, 2000, 0o750},
		"/srv/work/job.sh":      {1000, 2000, 0o640},
		"/srv/shared":           {1000, 2000, 0o770},
		"/srv/closed":           {1000, 1000, 0o711},
		"/srv/closed/open.conf": {1000, 1000, 0o644},
	})
	for path, wants := range map[string]map[uint32]bool{
		"/home/owner/data":      {1: false, 4: false},
		"/srv/work":             {5: true, 2: false},
		"/srv/work/job.sh":      {4: true, 2: false},
		"/srv/shared":           {5: true, 2: true},
		"/srv/closed":           {1: true, 4: false},
		"/srv/closed/open.conf": {4: true},
	} {
		for want, ok := range wants {
			if got, err := a.can(path, want); err != nil || got != ok {
				t.Errorf("can(%s, %d) = %v, %v, want %v", path, want, got, err, ok)
			}
		}
	}
	statOwner = func(string) (uint32, uint32, os.FileMode, error) { return 0, 0, 0, os.ErrNotExist }
	if got, err := a.can("/gone", 4); err == nil || got {
		t.Fatalf("a path that cannot be read = %v, %v, want an error", got, err)
	}
}

func TestRootOnlyPath(t *testing.T) {
	fakeOwners(t, map[string][3]uint32{
		"/opt/mine":                   {1000, 1000, 0o755},
		"/opt/loose":                  {0, 0, 0o775},
		"/etc/adanext-exec/open.json": {0, 0, 0o646},
	})
	if err := rootOnlyPath("/etc/adanext-exec/policy.json"); err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]string{
		"/opt/mine/adanext-exec":      "/opt/mine is not root's",
		"/opt/loose/adanext-exec":     "/opt/loose can be written by others",
		"/etc/adanext-exec/open.json": "open.json can be written by others",
	} {
		if err := rootOnlyPath(path); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", path, err, want)
		}
	}
}

// A file a test makes is the user's own, so the real check refuses it unless the tests run as root.
func TestRootOnlyPathRefusesTheUsersOwnFile(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("as root every file made here is root's")
	}
	path := filepath.Join(t.TempDir(), "policy.json")
	if err := os.WriteFile(path, []byte(`{"version":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := rootOnlyPath(path); err == nil {
		t.Fatal("a policy the user can rewrite was taken as root's")
	}
}

type accountFixture struct {
	s             Settings
	host          execgate.Gate
	gate, policy  string
	sudo          string
	work, private string
	owners        map[string][3]uint32
}

// prepareFixture is a computer where every check passes: a second account, a gate and a policy
// only root can change, a work folder the account reads, and data and a home it cannot reach.
func prepareFixture(t *testing.T) *accountFixture {
	t.Helper()
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &accountFixture{gate: filepath.Join(dir, "bin", "adanext-exec"), policy: filepath.Join(dir, "etc", "policy.json"),
		work: filepath.Join(dir, "jobs", "work"), private: filepath.Join(dir, "data")}
	home := filepath.Join(dir, "home")
	f.sudo = filepath.Join(dir, "sbin", "sudo")
	for _, d := range []string{filepath.Dir(f.gate), filepath.Dir(f.sudo), filepath.Dir(f.policy), f.work, f.private, home} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, exe := range []string{f.gate, f.sudo} {
		if err := os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(f.policy, []byte(`{"version":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(f.gate)+string(os.PathListSeparator)+filepath.Dir(f.sudo))
	t.Setenv("HOME", home)
	self := uint32(os.Getuid())
	f.owners = map[string][3]uint32{
		f.sudo:    {0, 0, uint32(os.ModeSetuid | 0o755)},
		f.work:    {self, 2000, 0o750},
		f.private: {self, self, 0o700},
		home:      {self, self, 0o700},
	}
	fakeOwners(t, f.owners)
	old := lookAccount
	lookAccount = func(name string, _ []string) (account, error) {
		if name != "ada-work" {
			return account{}, fmt.Errorf("isolation.account %s was not found", name)
		}
		return account{uid: 2000, gids: []uint32{2000}}, nil
	}
	oldHome := systemHome
	systemHome = func() string { return "" }
	t.Cleanup(func() { lookAccount, systemHome = old, oldHome })
	f.s = Settings{Mode: User, Account: "ada-work", Work: f.work}
	f.host = execgate.Gate{Path: f.gate, Policy: f.policy}
	return f
}

func TestPrepareAccountStartsTheGateAsTheAccount(t *testing.T) {
	f := prepareFixture(t)
	t.Setenv("XDG_STATE_HOME", "/home/owner/.local/state")
	t.Setenv("SECRET_TOKEN", "x")
	run, err := f.s.PrepareAccount(f.host, []string{f.private}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if run.Work != f.work || run.Interrupt == nil || run.Gate.Policy != f.policy || !run.Gate.PlainEnv {
		t.Fatalf("run %+v", run)
	}
	argv, err := run.Gate.Wrap([]string{run.Gate.Path, "run", "--policy", run.Gate.Policy, "--", "job.sh"})
	want := []string{f.sudo, "-n", "-H", "-u", "ada-work", "--", f.gate, "run", "--policy", f.policy, "--", "job.sh"}
	if err != nil || !slices.Equal(argv, want) {
		t.Fatalf("argv %q, %v, want %q", argv, err, want)
	}
	for _, kv := range run.Env {
		if name, _, _ := strings.Cut(kv, "="); name != "PATH" && name != "LANG" && name != "LC_ALL" {
			t.Fatalf("sudo is given %s", name)
		}
	}
	cmd, err := run.Gate.Command([]string{"job.sh"}, run.Env, execgate.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(cmd.Env, func(kv string) bool { return strings.HasPrefix(kv, "XDG_") }) {
		t.Fatalf("the gate is pointed at the user's own folders: %q", cmd.Env)
	}
	if err := run.Remove(); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareAccountRefusals(t *testing.T) {
	self := uint32(os.Getuid())
	for want, change := range map[string]func(f *accountFixture){
		"exec.policy is required":       func(f *accountFixture) { f.host.Policy = "" },
		"was not found":                 func(f *accountFixture) { f.s.Account = "nobody-here" },
		"not root's":                    func(f *accountFixture) { f.owners[filepath.Dir(f.gate)] = [3]uint32{self, self, 0o755} },
		"can be written by others":      func(f *accountFixture) { f.owners[f.policy] = [3]uint32{0, 0, 0o664} },
		"cannot be read by the account": func(f *accountFixture) { f.owners[f.work] = [3]uint32{self, self, 0o700} },
		"isolation.write is off":        func(f *accountFixture) { f.owners[f.work] = [3]uint32{self, 2000, 0o770} },
		"isolation.write is on":         func(f *accountFixture) { f.s.Write = true },
		"data; take away":               func(f *accountFixture) { f.owners[f.private] = [3]uint32{self, self, 0o755} },
		"home; take away":               func(f *accountFixture) { f.owners[os.Getenv("HOME")] = [3]uint32{self, 2000, 0o750} },
		"is not a folder":               func(f *accountFixture) { f.s.Work = f.policy },
		"sudo is required":              func(f *accountFixture) { os.Remove(f.sudo) },
		"sudo is not the system's":      func(f *accountFixture) { f.owners[filepath.Dir(f.sudo)] = [3]uint32{self, self, 0o755} },
		"it is not setuid":              func(f *accountFixture) { f.owners[f.sudo] = [3]uint32{0, 0, 0o755} },
		"is in root's group": func(f *accountFixture) {
			lookAccount = func(string, []string) (account, error) { return account{uid: 2000, gids: []uint32{2000, 0}}, nil }
		},
		"above it": func(f *accountFixture) { f.owners[filepath.Dir(f.work)] = [3]uint32{self, 2000, 0o770} },
		"can still write in": func(f *accountFixture) {
			os.WriteFile(filepath.Join(f.work, "left"), nil, 0o600)
			os.Chmod(filepath.Join(f.work, "left"), 0o666)
		},
		"the work could change what": func(f *accountFixture) {
			// A link in a folder only root writes, to a policy the user can rewrite.
			mine := filepath.Join(f.private, "policy.json")
			os.WriteFile(mine, []byte(`{"version":1}`), 0o644)
			f.host.Policy = filepath.Join(filepath.Dir(f.policy), "link.json")
			os.Symlink(mine, f.host.Policy)
			f.owners[mine] = [3]uint32{self, self, 0o644}
		},
		"home; take away its": func(f *accountFixture) {
			known := filepath.Join(filepath.Dir(f.private), "home")
			// The fixture's own Setenv puts HOME back when the case ends.
			os.Setenv("HOME", f.private)
			systemHome = func() string { return known }
			f.owners[known] = [3]uint32{self, self, 0o755}
		},
		"has no account to prepare": func(f *accountFixture) { f.s = Settings{Mode: Container, Image: "alpine", Gate: f.gate} },
		"must be an account of its own": func(f *accountFixture) {
			lookAccount = func(string, []string) (account, error) { return account{uid: self, gids: []uint32{self}}, nil }
		},
		"an account of its own, not root": func(f *accountFixture) {
			lookAccount = func(string, []string) (account, error) { return account{gids: []uint32{0}}, nil }
		},
	} {
		t.Run(want, func(t *testing.T) {
			f := prepareFixture(t)
			change(f)
			run, err := f.s.PrepareAccount(f.host, []string{f.private}, nil)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("run %v, err %v, want %q", run, err, want)
			}
		})
	}
	t.Run("write on, and the account can write", func(t *testing.T) {
		f := prepareFixture(t)
		f.s.Write = true
		f.owners[f.work] = [3]uint32{self, 2000, 0o770}
		if _, err := f.s.PrepareAccount(f.host, []string{f.private}, nil); err != nil {
			t.Fatal(err)
		}
	})
}

func TestIDAccountReadsTheSystemsAnswer(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "id"), []byte("#!/bin/sh\ncase \"$1\" in -u) echo 2000;; -G) echo 2000 3000;; esac\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	a, err := idAccount("ada-work", os.Environ())
	if err != nil || a.uid != 2000 || !slices.Equal(a.gids, []uint32{2000, 3000}) {
		t.Fatalf("%+v, %v", a, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "id"), []byte("#!/bin/sh\necho 'no such user' >&2; exit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := idAccount("ada-work", os.Environ()); err == nil || !strings.Contains(err.Error(), "was not found") {
		t.Fatal(err)
	}
}

// What is checked is what runs: a gate or a policy named through a link is run by its real path.
func TestPrepareAccountNamesRealPaths(t *testing.T) {
	f := prepareFixture(t)
	links := filepath.Join(filepath.Dir(f.private), "links")
	if err := os.Mkdir(links, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, target := range map[string]string{"adanext-exec": f.gate, "policy.json": f.policy} {
		if err := os.Symlink(target, filepath.Join(links, name)); err != nil {
			t.Fatal(err)
		}
	}
	// The links' folder is the user's; only where they lead counts.
	f.owners[links] = [3]uint32{uint32(os.Getuid()), 0, 0o755}
	f.host = execgate.Gate{Path: filepath.Join(links, "adanext-exec"), Policy: filepath.Join(links, "policy.json")}
	run, err := f.s.PrepareAccount(f.host, []string{f.private}, nil)
	if err != nil {
		t.Fatal(err)
	}
	argv, err := run.Gate.Wrap([]string{run.Gate.Path, "check"})
	if err != nil || run.Gate.Path != f.gate || run.Gate.Policy != f.policy || !slices.Contains(argv, f.gate) || slices.Contains(argv, f.host.Path) {
		t.Fatalf("gate %s, policy %s, argv %q, %v", run.Gate.Path, run.Gate.Policy, argv, err)
	}
}

func TestWritesNothingIn(t *testing.T) {
	work := t.TempDir()
	if err := os.MkdirAll(filepath.Join(work, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(work, "sub", "job.sh"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/", filepath.Join(work, "link")); err != nil {
		t.Fatal(err)
	}
	other := account{uid: uint32(os.Getuid()) + 1, gids: []uint32{4000000}}
	if err := other.writesNothingIn(work); err != nil {
		t.Fatal(err)
	}
	// Files the account itself made, as a job with isolation.write leaves them.
	mine := account{uid: uint32(os.Getuid()), gids: []uint32{4000000}}
	if err := mine.writesNothingIn(work); err == nil || !strings.HasSuffix(err.Error(), "sub") {
		t.Fatalf("the account's own files: %v", err)
	}
	if err := os.Chmod(filepath.Join(work, "sub"), 0o777); err != nil {
		t.Fatal(err)
	}
	if err := other.writesNothingIn(work); err == nil || !strings.HasSuffix(err.Error(), "sub") {
		t.Fatalf("a folder open to everyone: %v", err)
	}
}

func TestIDAccountRefusesAnAnswerItCannotRead(t *testing.T) {
	for want, script := range map[string]string{
		"id answered":    `case "$1" in -u) echo ada-work;; -G) echo 2000;; esac`,
		"id answered \"": `case "$1" in -u) echo 99999999999;; -G) echo 2000;; esac`,
		"named no group": `case "$1" in -u) echo 2000;; esac`,
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "id"), []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", dir)
		if a, err := idAccount("ada-work", os.Environ()); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %+v, %v", want, a, err)
		}
	}
}

func TestWritesNothingInRefusesAFolderTooLargeToCheck(t *testing.T) {
	work := t.TempDir()
	for _, name := range []string{"a", "b", "c"} {
		if err := os.WriteFile(filepath.Join(work, name), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	old := workLimit
	workLimit = 3
	t.Cleanup(func() { workLimit = old })
	other := account{uid: uint32(os.Getuid()) + 1, gids: []uint32{4000000}}
	if err := other.writesNothingIn(work); err == nil || !strings.Contains(err.Error(), "more than 3 entries") {
		t.Fatalf("a folder past the limit: %v", err)
	}
	workLimit = 4
	if err := other.writesNothingIn(work); err != nil {
		t.Fatal(err)
	}
}

// sudo is run by its real path, and it is where a link leads that must be the system's.
func TestPrepareAccountResolvesSudo(t *testing.T) {
	self := uint32(os.Getuid())
	f := prepareFixture(t)
	links := filepath.Join(filepath.Dir(f.private), "links")
	if err := os.Mkdir(links, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(f.sudo, filepath.Join(links, "sudo")); err != nil {
		t.Fatal(err)
	}
	f.owners[links] = [3]uint32{self, self, 0o755}
	t.Setenv("PATH", filepath.Dir(f.gate)+string(os.PathListSeparator)+links)
	run, err := f.s.PrepareAccount(f.host, []string{f.private}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if argv, err := run.Gate.Wrap([]string{run.Gate.Path, "check"}); err != nil || argv[0] != f.sudo {
		t.Fatalf("argv %q, %v, want the real sudo first", argv, err)
	}
	// A link in a folder only root writes, to a sudo of the user's own.
	mine := filepath.Join(links, "mine")
	if err := os.WriteFile(mine, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	system := filepath.Join(filepath.Dir(f.private), "system")
	if err := os.Mkdir(system, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(mine, filepath.Join(system, "sudo")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(f.gate)+string(os.PathListSeparator)+system)
	if _, err := f.s.PrepareAccount(f.host, []string{f.private}, nil); err == nil || !strings.Contains(err.Error(), "sudo is not the system's") {
		t.Fatalf("a link to the user's own sudo: %v", err)
	}
}

// A recorded home that is not the user's, as a service account's may be, is not theirs to close.
func TestPrepareAccountLeavesAHomeThatIsNotTheUsers(t *testing.T) {
	f := prepareFixture(t)
	systemHome = func() string { return "/" }
	if _, err := f.s.PrepareAccount(f.host, []string{f.private}, nil); err != nil {
		t.Fatal(err)
	}
}
