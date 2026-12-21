package isolation

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"github.com/cristiangirlea/adanext-ada/internal/execgate"
)

// fakeReach is an account with the rights the test gives it on each path, and none anywhere else.
type fakeReach struct {
	sid   string
	in    []string
	holds []string
	// filtered is a logon Windows left groups or privileges out of.
	filtered bool
	rights   map[string]uint32
	closed   *bool
}

func (f fakeReach) mask(path string) (uint32, error) {
	if _, err := os.Lstat(path); err != nil {
		return 0, err
	}
	return f.rights[path], nil
}
func (f fakeReach) user() (string, error)         { return f.sid, nil }
func (f fakeReach) groups() ([]string, error)     { return f.in, nil }
func (f fakeReach) privileges() ([]string, error) { return f.holds, nil }
func (f fakeReach) limited() (bool, error)        { return f.filtered, nil }
func (f fakeReach) Close()                        { *f.closed = true }

const readFolder = rightList | rightEnter | 0x80 | 0x20000

type accountFixture struct {
	s                                          Settings
	host                                       execgate.Gate
	dir, launcher, gate, policy, work, private string
	home                                       string
	acct                                       fakeReach
	closed                                     bool
	password                                   string
	passwordErr, logonErr                      error
	loggedOn                                   []string
}

func prepareFixture(t *testing.T) *accountFixture {
	t.Helper()
	dir, err := finalPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := &accountFixture{dir: dir, launcher: filepath.Join(dir, "ada", "ada.exe"), gate: filepath.Join(dir, "gate", "bin", "adanext-exec.exe"),
		policy: filepath.Join(dir, "gate", "etc", "policy.json"), work: filepath.Join(dir, "jobs", "work"),
		private: filepath.Join(dir, "data"), home: filepath.Join(dir, "home"), password: "kept-for-the-test"}
	for _, d := range []string{filepath.Dir(f.launcher), filepath.Dir(f.gate), filepath.Dir(f.policy), f.work, f.private, f.home} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{f.launcher, f.gate, f.policy} {
		if err := os.WriteFile(file, []byte(`{"version":1}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("USERPROFILE", f.home)
	f.acct = fakeReach{sid: "S-1-5-21-1-2-3-2000", in: []string{"S-1-1-0", "S-1-5-32-545"}, holds: slices.Clone(harmless), closed: &f.closed,
		rights: map[string]uint32{
			f.gate: 0x1200A9, f.policy: 0x120089, filepath.Dir(f.gate): readFolder, filepath.Dir(f.policy): readFolder,
			f.work: readFolder,
			// As a drive's root is for every user: folders may be added, nothing taken away.
			dir: readFolder | rightAddFolder,
		}}
	oldPassword, oldLogon, oldOwn := keptPassword, logonAccount, ownUser
	keptPassword = func(account string) (string, error) {
		if account != "ada-work" {
			t.Errorf("read the password of %q", account)
		}
		return f.password, f.passwordErr
	}
	logonAccount = func(account, password string) (reach, error) {
		f.loggedOn = append(f.loggedOn, account+" "+password)
		if f.logonErr != nil {
			return nil, f.logonErr
		}
		return f.acct, nil
	}
	ownUser = func() (string, error) { return "S-1-5-21-1-2-3-1000", nil }
	t.Cleanup(func() { keptPassword, logonAccount, ownUser = oldPassword, oldLogon, oldOwn })
	f.s = Settings{Mode: User, Account: "ada-work", Work: f.work, Launcher: f.launcher}
	f.host = execgate.Gate{Path: f.gate, Policy: f.policy}
	return f
}

func TestPrepareAccountStartsTheGateThroughTheLauncher(t *testing.T) {
	f := prepareFixture(t)
	t.Setenv("SECRET_TOKEN", "x")
	run, err := f.s.PrepareAccount(f.host, []string{f.private}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if run.Work != f.work || run.Interrupt != nil || run.Gate.Path != f.gate || run.Gate.Policy != f.policy || !run.Gate.PlainEnv {
		t.Fatalf("run %+v", run)
	}
	if !f.closed || !slices.Equal(f.loggedOn, []string{"ada-work kept-for-the-test"}) {
		t.Fatalf("logged on %q, closed %v", f.loggedOn, f.closed)
	}
	argv, err := run.Gate.Wrap([]string{run.Gate.Path, "run", "--policy", run.Gate.Policy, "--", "job.cmd"})
	want := []string{f.launcher, "run-as", "ada-work", "--", f.gate, "run", "--policy", f.policy, "--", "job.cmd"}
	if err != nil || !slices.Equal(argv, want) {
		t.Fatalf("argv %q, %v, want %q", argv, err, want)
	}
	if strings.Contains(strings.Join(argv, " ")+strings.Join(run.Env, " "), f.password) {
		t.Fatal("the password is on the launcher's command line or in its environment")
	}
	if slices.ContainsFunc(run.Env, func(kv string) bool { return strings.HasPrefix(kv, "SECRET_TOKEN=") }) {
		t.Fatalf("the launcher is given the user's own variables: %q", run.Env)
	}
	if err := run.Remove(); err != nil {
		t.Fatal(err)
	}
	// Ada's own program is the launcher when none is named.
	f.s.Launcher = ""
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if self, err = finalPath(self); err != nil {
		t.Fatal(err)
	}
	if run, err = f.s.PrepareAccount(f.host, []string{f.private}, nil); err != nil {
		t.Fatal(err)
	}
	if argv, _ := run.Gate.Wrap([]string{"gate"}); argv[0] != self {
		t.Fatalf("the launcher is %q, want Ada's own program %q", argv[0], self)
	}
}

func TestPrepareAccountWithWriteOn(t *testing.T) {
	f := prepareFixture(t)
	f.s.Write = true
	f.acct.rights[f.work] = readFolder | rightAddFile | rightAddFolder | rightDeleteChild
	if err := os.WriteFile(filepath.Join(f.work, "left.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	f.acct.rights[filepath.Join(f.work, "left.txt")] = 0x1F01FF
	if _, err := f.s.PrepareAccount(f.host, []string{f.private}, nil); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareAccountRefusals(t *testing.T) {
	inWork := func(f *accountFixture) string {
		path := filepath.Join(f.work, "sub", "left.txt")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			panic(err)
		}
		if err := os.WriteFile(path, nil, 0o644); err != nil {
			panic(err)
		}
		return path
	}
	for name, c := range map[string]struct {
		change func(f *accountFixture)
		want   string
	}{
		"no policy named":                  {func(f *accountFixture) { f.host.Policy = "" }, "exec.policy is required"},
		"another mode":                     {func(f *accountFixture) { f.s = Settings{Mode: Container, Image: "alpine", Gate: f.gate} }, "no account to prepare"},
		"no password kept":                 {func(f *accountFixture) { f.passwordErr = errors.New("no password is kept for the account ada-work") }, "no password is kept"},
		"the logon is refused":             {func(f *accountFixture) { f.logonErr = errors.New("the password kept for it is wrong") }, "password kept for it is wrong"},
		"the user's own account":           {func(f *accountFixture) { f.acct.sid = "S-1-5-21-1-2-3-1000" }, "must be an account of its own"},
		"an administrator":                 {func(f *accountFixture) { f.acct.in = append(f.acct.in, "S-1-5-32-544") }, "is in Administrators"},
		"a backup operator":                {func(f *accountFixture) { f.acct.in = append(f.acct.in, "S-1-5-32-551") }, "is in Backup Operators"},
		"a privilege past access lists":    {func(f *accountFixture) { f.acct.holds = append(f.acct.holds, "SeRestorePrivilege") }, "holds SeRestorePrivilege"},
		"the gate cannot be run":           {func(f *accountFixture) { f.acct.rights[f.gate] = rightList }, "cannot read " + "THE-GATE"},
		"the policy cannot be read":        {func(f *accountFixture) { f.acct.rights[f.policy] = 0 }, "cannot read " + "THE-POLICY"},
		"a folder above work is renamable": {func(f *accountFixture) { f.acct.rights[filepath.Dir(f.work)] = readFolder | rightDelete }, "above it"},
		"Ada's data behind a junction":     {func(f *accountFixture) { f.acct.rights[f.private] = rightList; f.private = junction(f, f.private) }, "can reach"},
		"a logon Windows filtered":         {func(f *accountFixture) { f.acct.filtered = true }, "must be a standard account"},
		"the gate's real folder is open": {func(f *accountFixture) {
			f.acct.rights[filepath.Dir(f.gate)] |= rightAddFile
			f.host.Path = filepath.Join(junction(f, filepath.Dir(f.gate)), "adanext-exec.exe")
		}, "can change " + "PARENT-OF-GATE"},
		"the real work folder is open": {func(f *accountFixture) {
			f.acct.rights[f.work] |= rightAddFile
			f.s.Work = junction(f, f.work)
		}, "isolation.write is off"},
		"a missing gate":                   {func(f *accountFixture) { f.host.Path = filepath.Join(f.dir, "none.exe") }, "adanext-exec is required"},
		"a missing policy":                 {func(f *accountFixture) { f.host.Policy = filepath.Join(f.dir, "none.json") }, "isolation.mode user"},
		"a missing launcher":               {func(f *accountFixture) { f.s.Launcher = filepath.Join(f.dir, "none.exe") }, "isolation.mode user"},
		"the policy can be written":        {func(f *accountFixture) { f.acct.rights[f.policy] |= rightAddFile }, "could change what judges it"},
		"the policy can be deleted":        {func(f *accountFixture) { f.acct.rights[f.policy] |= rightDelete }, "could change what judges it"},
		"the policy's access can be set":   {func(f *accountFixture) { f.acct.rights[f.policy] |= rightSetAccess }, "could change what judges it"},
		"the gate can be taken over":       {func(f *accountFixture) { f.acct.rights[f.gate] |= rightSetOwner }, "could change what judges it"},
		"files can be added beside it":     {func(f *accountFixture) { f.acct.rights[filepath.Dir(f.gate)] |= rightAddFile }, "can change " + "PARENT-OF-GATE"},
		"its folder can be emptied":        {func(f *accountFixture) { f.acct.rights[filepath.Dir(f.policy)] |= rightDeleteChild }, "could change what judges it"},
		"a folder above can be renamed":    {func(f *accountFixture) { f.acct.rights[filepath.Join(f.dir, "gate")] = readFolder | rightDelete }, "could change what judges it"},
		"a folder above can be emptied":    {func(f *accountFixture) { f.acct.rights[f.dir] |= rightDeleteChild }, "could change what judges it"},
		"the launcher can be written":      {func(f *accountFixture) { f.acct.rights[f.launcher] = rightAddFile }, "could change what judges it"},
		"the launcher's folder is open":    {func(f *accountFixture) { f.acct.rights[filepath.Dir(f.launcher)] = readFolder | rightAddFile }, "could change what judges it"},
		"the work folder is missing":       {func(f *accountFixture) { f.s.Work = filepath.Join(f.dir, "none") }, "isolation.work"},
		"the work folder is a file":        {func(f *accountFixture) { f.s.Work = f.policy }, "is not a folder"},
		"the work folder cannot be read":   {func(f *accountFixture) { f.acct.rights[f.work] = 0 }, "cannot be read by the account ada-work"},
		"the work folder cannot be listed": {func(f *accountFixture) { f.acct.rights[f.work] = rightEnter }, "cannot be read by the account ada-work"},
		"written with write off":           {func(f *accountFixture) { f.acct.rights[f.work] |= rightAddFile }, "isolation.write is off"},
		"deletable with write off":         {func(f *accountFixture) { f.acct.rights[f.work] |= rightDelete }, "isolation.write is off"},
		"read-only with write on":          {func(f *accountFixture) { f.s.Write = true }, "isolation.write is on"},
		"above the work folder":            {func(f *accountFixture) { f.acct.rights[filepath.Dir(f.work)] = readFolder | rightDeleteChild }, "above it"},
		"a file in it can be written":      {func(f *accountFixture) { f.acct.rights[inWork(f)] = 0x120089 | rightAddFile }, "can still write in isolation.work"},
		"a folder in it can be written":    {func(f *accountFixture) { f.acct.rights[filepath.Dir(inWork(f))] = readFolder | rightAddFolder }, "can still write in isolation.work"},
		"Ada's data can be listed":         {func(f *accountFixture) { f.acct.rights[f.private] = rightList }, "can reach"},
		"Ada's data sits behind a junction the account can change": {func(f *accountFixture) {
			f.private = junction(f, f.private)
			f.acct.rights[f.private] = rightAddFile
		}, "could move what it must not reach"},
		"the folder above Ada's data can be emptied": {func(f *accountFixture) {
			f.private = filepath.Join(f.dir, "kept", "data")
			if err := os.MkdirAll(f.private, 0o755); err != nil {
				panic(err)
			}
			f.acct.rights[filepath.Dir(f.private)] = readFolder | rightDeleteChild
		}, "could move what it must not reach"},
		"Ada's data can be entered": {func(f *accountFixture) { f.acct.rights[f.private] = rightEnter }, "can reach"},
		"the profile can be read":   {func(f *accountFixture) { f.acct.rights[f.home] = readFolder }, "can reach"},
	} {
		t.Run(name, func(t *testing.T) {
			f := prepareFixture(t)
			c.change(f)
			want := strings.NewReplacer("PARENT-OF-GATE", filepath.Dir(f.gate), "THE-GATE", f.gate, "THE-POLICY", f.policy).Replace(c.want)
			run, err := f.s.PrepareAccount(f.host, []string{f.private}, nil)
			if err == nil || !strings.Contains(err.Error(), want) {
				t.Fatalf("PrepareAccount = %+v, %v, want %q", run, err, want)
			}
			if strings.Contains(err.Error(), f.password) {
				t.Fatalf("the refusal prints the password: %v", err)
			}
		})
	}
}

// junction makes one to target, which needs no privilege, and returns its path.
func junction(f *accountFixture, target string) string {
	path := filepath.Join(f.dir, "junction-"+filepath.Base(target))
	if out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", path, target).CombinedOutput(); err != nil {
		panic(fmt.Sprintf("mklink: %v: %s", err, out))
	}
	return path
}

// A folder moved to another drive and linked back is checked, and run, where it really is.
func TestPrepareAccountFollowsJunctions(t *testing.T) {
	f := prepareFixture(t)
	f.host.Path = filepath.Join(junction(f, filepath.Dir(f.gate)), "adanext-exec.exe")
	f.host.Policy = filepath.Join(junction(f, filepath.Dir(f.policy)), "policy.json")
	f.s.Work = junction(f, f.work)
	run, err := f.s.PrepareAccount(f.host, []string{junction(f, f.private)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if run.Gate.Path != f.gate || run.Gate.Policy != f.policy || run.Work != f.work {
		t.Fatalf("the run names %q, %q and %q, want the real %q, %q and %q", run.Gate.Path, run.Gate.Policy, run.Work, f.gate, f.policy, f.work)
	}
}

func TestFinalPath(t *testing.T) {
	dir, err := finalPath(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target, link := filepath.Join(dir, "target"), filepath.Join(dir, "moved")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "file.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("cmd.exe", "/c", "mklink", "/J", link, target).CombinedOutput(); err != nil {
		t.Fatalf("mklink: %v: %s", err, out)
	}
	for path, want := range map[string]string{
		link:                                   target,
		filepath.Join(link, "file.txt"):        filepath.Join(target, "file.txt"),
		strings.ToUpper(target):                target,
		filepath.Join(target, ".", "file.txt"): filepath.Join(target, "file.txt"),
	} {
		if got, err := finalPath(path); err != nil || got != want {
			t.Errorf("finalPath(%s) = %q, %v, want %q", path, got, err, want)
		}
	}
	if got, err := finalPath(filepath.Join(dir, "none")); err == nil {
		t.Errorf("a missing file leads to %q", got)
	}
	long := filepath.Join(dir, strings.Repeat("a", 120), strings.Repeat("b", 120), strings.Repeat("c", 120))
	if err := os.MkdirAll(long, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := finalPath(long); err != nil || got != long {
		t.Errorf("a path %d characters long leads to %q, %v", len(long), got, err)
	}
}

func TestTokenIsNotLimitedForAStandardLogon(t *testing.T) {
	if _, err := ownToken(t).limited(); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareAccountNamesRealPaths(t *testing.T) {
	f := prepareFixture(t)
	link := filepath.Join(f.dir, "link")
	if err := os.Symlink(filepath.Dir(f.gate), link); err != nil {
		t.Skip("this user may not make links:", err)
	}
	f.host.Path = filepath.Join(link, "adanext-exec.exe")
	// A link to the policy by a path that goes through a junction.
	f.host.Policy = filepath.Join(f.dir, "policy-link.json")
	if err := os.Symlink(filepath.Join(junction(f, filepath.Dir(f.policy)), "policy.json"), f.host.Policy); err != nil {
		t.Fatal(err)
	}
	run, err := f.s.PrepareAccount(f.host, []string{f.private}, nil)
	if err != nil || run.Gate.Path != f.gate || run.Gate.Policy != f.policy {
		t.Fatalf("the gate is %+v, %v, want the real paths %q and %q", run, err, f.gate, f.policy)
	}
}

func TestWritesNothingInRefusesAFolderTooLargeToCheck(t *testing.T) {
	f := prepareFixture(t)
	old := workLimit
	workLimit = 3
	t.Cleanup(func() { workLimit = old })
	for i := range 4 {
		if err := os.WriteFile(filepath.Join(f.work, fmt.Sprint(i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.s.PrepareAccount(f.host, []string{f.private}, nil); err == nil || !strings.Contains(err.Error(), "more than 3 entries") {
		t.Fatal(err)
	}
}

// ownToken stands this process's own user in for an account: the same calls, no second account.
func ownToken(t *testing.T) *token {
	t.Helper()
	process, err := syscall.GetCurrentProcess()
	if err != nil {
		t.Fatal(err)
	}
	const duplicate = 0x2
	var primary syscall.Token
	if err := syscall.OpenProcessToken(process, syscall.TOKEN_QUERY|duplicate, &primary); err != nil {
		t.Fatal(err)
	}
	tok := &token{primary: syscall.Handle(primary)}
	if r, _, err := procDuplicateToken.Call(uintptr(tok.primary), 1, uintptr(unsafe.Pointer(&tok.client))); r == 0 {
		t.Fatal(err)
	}
	t.Cleanup(tok.Close)
	return tok
}

func TestMaskReadsWhatWindowsGrants(t *testing.T) {
	tok := ownToken(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{dir, file} {
		if m, err := tok.mask(path); err != nil || m&(rightList|rightAddFile|rightDelete) != rightList|rightAddFile|rightDelete {
			t.Fatalf("mask(%s) = %#x, %v, want this user's own file to be readable, writable and deletable", path, m, err)
		}
	}
	if _, err := tok.mask(filepath.Join(dir, "none")); err == nil {
		t.Fatal("a missing file has a mask")
	}
	long := filepath.Join(dir, strings.Repeat("a", 120), strings.Repeat("b", 120), strings.Repeat("c", 120))
	if err := os.MkdirAll(long, 0o755); err != nil {
		t.Fatal(err)
	}
	if m, err := tok.mask(long); err != nil || m&rightList == 0 {
		t.Fatalf("mask of a path %d characters long = %#x, %v", len(long), m, err)
	}
	// An access list that lets everyone read and nothing else: the owner may still reset it, no more.
	out, err := exec.Command("icacls.exe", file, "/inheritance:r", "/grant:r", "*S-1-1-0:(R)").CombinedOutput()
	if err != nil {
		t.Skipf("icacls: %v: %s", err, out)
	}
	// Inherited access again, so the test's folder can be removed.
	t.Cleanup(func() { exec.Command("icacls.exe", file, "/reset").Run() })
	who, owner := reach(tok), true
	if groups, _ := tok.groups(); slices.Contains(groups, "S-1-5-32-544") {
		if filtered, _ := tok.limited(); !filtered {
			// A hosted runner's administrator is granted every right on the file whatever its list
			// says: there the test's standard account is asked instead.
			account := os.Getenv("ADA_TEST_ACCOUNT")
			if account == "" {
				t.Skip("this user is an administrator, and no standard account is set up to ask instead")
			}
			password, err := readPassword(account)
			if err != nil {
				t.Fatal(err)
			}
			acct, err := logon(account, password)
			if err != nil {
				t.Fatal(err)
			}
			defer acct.Close()
			who, owner = acct, false
		}
	}
	m, err := who.mask(file)
	if err != nil || m&rightList == 0 || m&(rightAddFile|rightAddFolder|rightDelete) != 0 {
		list, _ := exec.Command("icacls.exe", file).CombinedOutput()
		t.Fatalf("mask of a read-only file = %#x, %v; access list %s", m, err, list)
	}
	if owner != (m&rightSetAccess != 0) {
		t.Fatalf("mask %#x, want the right to set the access list for the owner and for no one else", m)
	}
}

func TestTokenNamesItsUserAndGroups(t *testing.T) {
	tok := ownToken(t)
	sid, err := tok.user()
	own, ownErr := currentUser()
	if err != nil || ownErr != nil || sid != own || !strings.HasPrefix(sid, "S-1-5-") {
		t.Fatalf("user = %q, %v; this user = %q, %v", sid, err, own, ownErr)
	}
	groups, err := tok.groups()
	if err != nil || !slices.Contains(groups, "S-1-1-0") {
		t.Fatalf("groups = %q, %v, want Everyone among them", groups, err)
	}
}

func TestTokenNamesItsPrivileges(t *testing.T) {
	held, err := ownToken(t).privileges()
	// Every token holds the right to pass through folders.
	if err != nil || !slices.Contains(held, "SeChangeNotifyPrivilege") {
		t.Fatalf("privileges = %q, %v", held, err)
	}
	for _, p := range held {
		if !strings.HasPrefix(p, "Se") || !strings.HasSuffix(p, "Privilege") {
			t.Fatalf("privileges = %q", held)
		}
	}
}

// A program started on the private desktop runs and ends as on any other; here as this user.
func TestPrivateDesktopRunsAProgram(t *testing.T) {
	own, err := currentUser()
	if err != nil {
		t.Fatal(err)
	}
	name, handles, err := privateDesktop(own, own)
	t.Cleanup(func() {
		for _, h := range handles {
			syscall.CloseHandle(syscall.Handle(h))
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	// The station outlives the test, for as long as this user stays logged on: leave it as it is
	// now, with this user let in.
	before, err := accessList(handles[0])
	if err != nil {
		t.Fatal(err)
	}
	station0 := handles[0]
	t.Cleanup(func() {
		if err := setAccessList(station0, before); err != nil {
			t.Errorf("put the station's access list back: %v", err)
		}
	})
	// A second job of the session finds the station there and must leave its access list alone.
	again, more, err := privateDesktop(own, own)
	handles = append(handles, more...)
	if err != nil || again != name {
		// The same process, so the same desktop name: opened, not made anew.
		t.Fatalf("a second desktop: %q, %v, want %q again", again, err, name)
	}
	// Another account's job is added to both lists, once; an account that exists nowhere will do.
	const other = "S-1-5-21-1-2-3-2000"
	for _, object := range handles[:2] {
		for range 2 {
			if err := letIn(object, other); err != nil {
				t.Fatalf("let a second account in: %v", err)
			}
		}
		list, err := accessList(object)
		if err != nil || entriesFor(list, other) != 1 || entriesFor(list, own) == 0 {
			t.Fatalf("access list %q, %v, want the user's entry kept and one for the second account", list, err)
		}
	}
	if _, more, err = privateDesktop(own, own); err != nil {
		t.Fatalf("the user's own entry did not survive adding another: %v", err)
	}
	handles = append(handles, more...)
	station, desktop, ok := strings.Cut(name, `\`)
	if !ok || station == "" || !strings.HasPrefix(desktop, "ada-") || strings.EqualFold(station, "WinSta0") {
		t.Fatalf("desktop %q, want one of its own outside the user's window station", name)
	}
	line, _ := syscall.UTF16PtrFromString(`cmd.exe /c exit 7`)
	desk, _ := syscall.UTF16PtrFromString(name)
	si := syscall.StartupInfo{Desktop: desk}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi syscall.ProcessInformation
	const noWindow = 0x08000000
	if err := syscall.CreateProcess(nil, line, nil, nil, false, noWindow, nil, nil, &si, &pi); err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(pi.Thread)
	defer syscall.CloseHandle(pi.Process)
	if e, err := syscall.WaitForSingleObject(pi.Process, 30000); err != nil || e != syscall.WAIT_OBJECT_0 {
		t.Fatalf("the program on the private desktop did not end: %v, %v", e, err)
	}
	var code uint32
	if err := syscall.GetExitCodeProcess(pi.Process, &code); err != nil || code != 7 {
		t.Fatalf("exit code %d, %v, want 7", code, err)
	}
}

func TestWithEntry(t *testing.T) {
	const sid = "S-1-5-21-1-2-3-2000"
	for list, want := range map[string]string{
		"D:(A;;GA;;;SY)":       "D:(A;;GA;;;SY)(A;;GA;;;" + sid + ")",
		"D:P(A;;0xf037f;;;SY)": "D:P(A;;0xf037f;;;SY)(A;;GA;;;" + sid + ")",
		"D:AI(A;ID;GA;;;SY)":   "D:AI(A;ID;GA;;;SY)(A;;GA;;;" + sid + ")",
		"D:":                   "D:(A;;GA;;;" + sid + ")",
		// Already there with its rights spelled out, as Windows stores them.
		"D:(A;;0xf037f;;;" + sid + ")(A;;GA;;;SY)":        "",
		"D:(A;;CCDCLCSWRPWPDTLOCRSDRCWDWO;;;" + sid + ")": "",
		// Named by the short name Windows writes for a well-known account.
		"D:(A;;0xf037f;;;BA)(A;;GA;;;SY)@S-1-5-32-544": "",
		"D:(A;;GA;;;BA)@S-1-5-18":                      "D:(A;;GA;;;BA)(A;;GA;;;S-1-5-18)",
		"D:PNO_ACCESS_CONTROL":                         "",
		// An entry that refuses the account is left to refuse it.
		"D:(D;;GA;;;" + sid + ")(A;;GA;;;SY)": "",
		// No list at all, open to everyone; and no access list in the text.
		"D:NO_ACCESS_CONTROL": "",
		"":                    "",
		"O:SYG:SY":            "",
	} {
		sid := sid
		if l, other, ok := strings.Cut(list, "@"); ok {
			list, sid = l, other
		}
		got, changed := withEntry(list, sid)
		if want == "" {
			want = list
		}
		if got != want || changed != (got != list) {
			t.Errorf("withEntry(%q) = %q, %v, want %q", list, got, changed, want)
		}
	}
}

func TestLongPath(t *testing.T) {
	long := `C:\` + strings.Repeat("a", 250)
	for in, want := range map[string]string{
		`C:\short`:                   `C:\short`,
		long:                         `\\?\` + long,
		`\\?\` + long:                `\\?\` + long,
		`\\server\share\` + long[3:]: `\\?\UNC\server\share\` + long[3:],
	} {
		if got := longPath(in); got != want {
			t.Errorf("longPath(%q) = %q, want %q", in, got, want)
		}
	}
}

// Neither touches the credential store: the arguments are refused first.
func TestPasswordAndLauncherRefuseBadArguments(t *testing.T) {
	for _, account := range []string{"", "-x", "a b", `..\x`} {
		if err := StorePassword(account, "secret"); err == nil {
			t.Errorf("kept a password for %q", account)
		}
	}
	if err := ForgetPassword(`..\x`); err == nil {
		t.Error("forgot the password of something that is no account name")
	}
	if err := StorePassword("ada-test-none", ""); err == nil {
		t.Error("kept an empty password")
	}
	long := []string{"ada-work", "--", "gate.exe", strings.Repeat("a", lineLimit)}
	if _, err := runAs(long); err == nil || !strings.Contains(err.Error(), "put the work in a script file") {
		t.Errorf("a command too long for the logon call: %v", err)
	}
	for _, args := range [][]string{nil, {"ada-work"}, {"ada-work", "--"}, {"ada-work", "gate.exe", "run"}, {"-x", "--", "gate.exe"}} {
		if _, err := runAs(args); err == nil || !strings.Contains(err.Error(), "usage") {
			t.Errorf("runAs(%q) = %v", args, err)
		}
	}
}
