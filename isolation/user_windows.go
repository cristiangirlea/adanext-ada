package isolation

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/cristiangirlea/adanext-ada/internal/childenv"
	"github.com/cristiangirlea/adanext-ada/internal/execgate"
)

const accountMode = true

// reach is the account as Windows sees it once logged on.
type reach interface {
	// mask is every right the account has on path; 0 when it has none.
	mask(path string) (uint32, error)
	user() (string, error)
	groups() ([]string, error)
	// privileges are the rights the account holds whatever a file's access list says.
	privileges() ([]string, error)
	// limited reports a logon Windows filtered, which hides what an elevation would give back.
	limited() (bool, error)
	Close()
}

// Replaced in tests, which have no second account, no password for one and no files it may not use.
var (
	keptPassword = readPassword
	logonAccount = func(account, password string) (reach, error) { return logon(account, password) }
	ownUser      = currentUser
	resolve      = finalPath
)

// File rights; a folder's adding of files and folders share their bits with a file's writing.
const (
	rightList        = 0x1
	rightAddFile     = 0x2
	rightAddFolder   = 0x4
	rightEnter       = 0x20
	rightDeleteChild = 0x40
	rightDelete      = 0x10000
	rightSetAccess   = 0x40000
	rightSetOwner    = 0x80000

	// changes is what alters a file or a folder's contents, or takes it away.
	changes = rightAddFile | rightAddFolder | rightDeleteChild | rightDelete | rightSetAccess | rightSetOwner
	// swaps is what lets a folder above put something else at a name below it.
	swaps = rightDeleteChild | rightSetAccess | rightSetOwner
)

// tooMuch are groups whose members reach past any file's access list.
var tooMuch = map[string]string{
	"S-1-5-32-544": "Administrators",
	"S-1-5-32-551": "Backup Operators",
}

// harmless are the privileges every standard account holds; any other reaches past access lists
// (backup, restore, take ownership, debug) or past the account itself.
var harmless = []string{"SeChangeNotifyPrivilege", "SeIncreaseWorkingSetPrivilege", "SeShutdownPrivilege", "SeUndockPrivilege", "SeTimeZonePrivilege"}

// realPath is where path leads once Windows has followed every link, junction and mounted folder
// on the way. The access checks read a redirection's own access list, not its target's, and
// whoever can change the redirection chooses the target: so the final path is what is checked,
// folder by folder, and what runs.
func realPath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	real, err := resolve(path)
	if err != nil {
		return "", err
	}
	for _, p := range parents(real) {
		// None is left on a final path; one that turns up was put there since.
		if fi, err := os.Lstat(p); err == nil && fi.Mode()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			return "", fmt.Errorf("%s is still a link, a junction or a mounted folder once Windows has followed the path; a volume mounted there needs a drive letter", p)
		}
	}
	return real, nil
}

// PrepareAccount returns the gate for one run as the low-privilege account: every gate call is
// started by the launcher as that account, with the policy named, so the gate judges the work and
// stops its tree as the user the work runs as. It logs the account on to ask Windows what it may
// do, and refuses unless the account can change none of the launcher, the gate and the policy, can
// read the work folder (and write it only with Write), and has no right on private nor on the
// user's profile.
func (s Settings) PrepareAccount(host execgate.Gate, private []string, without []string) (*Run, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if s.Mode != User {
		return nil, fmt.Errorf("isolation.mode %q has no account to prepare", s.Mode)
	}
	if host.Policy == "" {
		// Without --policy the gate reads a file in the account's own folder, which the work can write.
		return nil, fmt.Errorf("exec.policy is required with isolation.mode user")
	}
	launcher := s.Launcher
	var err error
	if launcher == "" {
		if launcher, err = os.Executable(); err != nil {
			return nil, fmt.Errorf("isolation.mode user: find Ada's own program: %w", err)
		}
	}
	gate, err := host.Binary()
	if err != nil {
		return nil, err
	}
	// What is checked is what runs: the three are named by their real paths.
	fixed := []string{launcher, gate, host.Policy}
	for i, path := range fixed {
		if fixed[i], err = realPath(path); err != nil {
			return nil, fmt.Errorf("isolation.mode user: %w", err)
		}
	}
	password, err := keptPassword(s.Account)
	if err != nil {
		return nil, fmt.Errorf("isolation.mode user: %w", err)
	}
	acct, err := logonAccount(s.Account, password)
	if err != nil {
		return nil, fmt.Errorf("isolation.mode user: %w", err)
	}
	defer acct.Close()
	if err := s.ordinary(acct); err != nil {
		return nil, err
	}
	for _, path := range fixed {
		if err := s.cannotChange(acct, path); err != nil {
			return nil, fmt.Errorf("isolation.mode user: the work could change what judges it: %w", err)
		}
	}
	// The gate runs as the account and reads the policy as it: said here, not as a bare failure later.
	for path, need := range map[string]uint32{fixed[1]: rightList | rightEnter, fixed[2]: rightList} {
		if m, err := acct.mask(path); err != nil {
			return nil, fmt.Errorf("isolation.mode user: %w", err)
		} else if m&need != need {
			return nil, fmt.Errorf("isolation.mode user: the account %s cannot read %s", s.Account, path)
		}
	}
	work, err := s.workFolder(acct)
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("isolation.mode user: find the profile to keep the account out of: %w", err)
	}
	for _, path := range append(slices.Clone(private), home) {
		// A data folder moved to another drive and linked back is judged where it really is.
		real, err := realPath(path)
		if err != nil {
			return nil, fmt.Errorf("isolation.mode user: %w", err)
		}
		if m, err := acct.mask(real); err != nil {
			return nil, fmt.Errorf("isolation.mode user: %w", err)
		} else if m != 0 {
			return nil, fmt.Errorf("isolation.mode user: the account %s can reach %s; take away its access first", s.Account, path)
		}
		// Ada goes on using the path as it is named: the account must not be able to lead it elsewhere.
		named, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("isolation.mode user: %w", err)
		}
		all := parents(named)
		for i, p := range all {
			bad := uint32(swaps)
			switch {
			case i == len(all)-1:
				// The name itself, which may be a junction: its own access list is what is read.
				bad = changes
			case i > 0:
				bad |= rightDelete
			}
			if m, err := acct.mask(p); err != nil {
				return nil, fmt.Errorf("isolation.mode user: %w", err)
			} else if m&bad != 0 {
				return nil, fmt.Errorf("isolation.mode user: the work could move what it must not reach: the account %s can change %s", s.Account, p)
			}
		}
	}
	// The launcher runs as the user and needs the system's variables; the work gets the account's own.
	env, err := childenv.Build(childenv.System, without)
	if err != nil {
		return nil, err
	}
	inner := execgate.Gate{Path: fixed[1], Policy: fixed[2], PlainEnv: true}
	inner.Wrap = func(gateArgs []string) ([]string, error) {
		return slices.Concat([]string{fixed[0], RunAsCommand, s.Account, "--"}, gateArgs), nil
	}
	// No Interrupt: the launcher holds the account's tree in a job that ends with the launcher.
	return &Run{Gate: inner, Env: env, Work: work}, nil
}

// ordinary refuses an account that is the user's own or sits in a group no access list holds back.
func (s Settings) ordinary(acct reach) error {
	sid, err := acct.user()
	if err != nil {
		return fmt.Errorf("isolation.mode user: %w", err)
	}
	own, err := ownUser()
	if err != nil {
		return fmt.Errorf("isolation.mode user: %w", err)
	}
	if sid == own {
		return fmt.Errorf("isolation.account %s must be an account of its own, not the one running Ada", s.Account)
	}
	groups, err := acct.groups()
	if err != nil {
		return fmt.Errorf("isolation.mode user: %w", err)
	}
	for _, g := range groups {
		if name, ok := tooMuch[g]; ok {
			return fmt.Errorf("isolation.account %s is in %s; it must be in no group that gives it more than its own files", s.Account, name)
		}
	}
	if filtered, err := acct.limited(); err != nil {
		return fmt.Errorf("isolation.mode user: %w", err)
	} else if filtered {
		return fmt.Errorf("isolation.account %s holds groups or privileges that Windows gives back when it elevates; it must be a standard account", s.Account)
	}
	held, err := acct.privileges()
	if err != nil {
		return fmt.Errorf("isolation.mode user: %w", err)
	}
	for _, p := range held {
		if !slices.Contains(harmless, p) {
			return fmt.Errorf("isolation.account %s holds %s, which a standard account does not; take it away, or the groups that give it", s.Account, p)
		}
	}
	return nil
}

// cannotChange refuses a file the account can alter or replace: the file, the folder it is in, or
// a folder above, where another could be put at the same name.
func (s Settings) cannotChange(acct reach, path string) error {
	all := parents(path)
	for i, p := range all {
		m, err := acct.mask(p)
		if err != nil {
			return err
		}
		bad := uint32(swaps)
		switch {
		case i == len(all)-1 || i == len(all)-2:
			// The file, and the folder it is in: nothing may be added beside it either.
			bad = changes
		case i > 0:
			// A folder above can also be renamed away; a drive cannot.
			bad |= rightDelete
		}
		if m&bad != 0 {
			return fmt.Errorf("the account %s can change %s", s.Account, p)
		}
	}
	return nil
}

// workFolder checks the work folder and returns its real path.
func (s Settings) workFolder(acct reach) (string, error) {
	work, err := realPath(s.Work)
	if err != nil {
		return "", fmt.Errorf("isolation.work: %w", err)
	}
	if fi, err := os.Stat(work); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("isolation.work %s is not a folder", work)
	}
	all := parents(work)
	for i, p := range all[:len(all)-1] {
		// Whoever can delete in a folder above, or rename one, can put another folder at the work
		// folder's name.
		bad := uint32(swaps)
		if i > 0 {
			bad |= rightDelete
		}
		if m, err := acct.mask(p); err != nil {
			return "", fmt.Errorf("isolation.work: %w", err)
		} else if m&bad != 0 {
			return "", fmt.Errorf("isolation.work %s: the account %s can change %s above it", work, s.Account, p)
		}
	}
	m, err := acct.mask(work)
	if err != nil {
		return "", fmt.Errorf("isolation.work: %w", err)
	}
	if m&(rightList|rightEnter) != rightList|rightEnter {
		return "", fmt.Errorf("isolation.work %s cannot be read by the account %s", work, s.Account)
	}
	if s.Write {
		if m&rightAddFile == 0 {
			return "", fmt.Errorf("isolation.work %s cannot be written by the account %s, and isolation.write is on", work, s.Account)
		}
		return work, nil
	}
	if m&changes != 0 {
		return "", fmt.Errorf("isolation.work %s can be written by the account %s, and isolation.write is off", work, s.Account)
	}
	// What an earlier run with isolation.write left, or a file open to everyone, is still writable.
	if err := writesNothingIn(acct, work); err != nil {
		return "", fmt.Errorf("isolation.write is off, and the account %s can still write in isolation.work: %w", s.Account, err)
	}
	return work, nil
}

// writesNothingIn refuses a work folder holding anything the account can change.
func writesNothingIn(acct reach, work string) error {
	seen := 0
	return filepath.WalkDir(work, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if seen++; seen > workLimit {
			return fmt.Errorf("more than %d entries to check", workLimit)
		}
		if path == work || d.Type()&(fs.ModeSymlink|fs.ModeIrregular) != 0 {
			// The folder itself is checked by the caller. A link gives the account nothing: what it
			// can write behind one it can write by the real path too.
			return nil
		}
		if m, err := acct.mask(path); err != nil {
			return err
		} else if m&changes != 0 {
			return fmt.Errorf("%s", path)
		}
		return nil
	})
}
