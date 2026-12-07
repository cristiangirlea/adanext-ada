//go:build unix

package isolation

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/cristiangirlea/adanext-ada/internal/childenv"
	"github.com/cristiangirlea/adanext-ada/internal/execgate"
)

const accountMode = true

// account is who the work runs as: its user id and every group it is in.
type account struct {
	uid  uint32
	gids []uint32
}

// Replaced in tests, which cannot make files root owns or a second account.
var (
	lookAccount = idAccount
	rootOnly    = rootOnlyPath
	statOwner   = fileOwner
	systemHome  = func() string {
		if u, err := user.Current(); err == nil {
			return u.HomeDir
		}
		return ""
	}
)

// accountEnv is all sudo is given: it resets the rest, and the gate must find the account's own
// folders, not the user's.
var accountEnv = []string{"PATH", "LANG", "LC_ALL"}

// PrepareAccount returns the gate for one run as the low-privilege account: every gate call is
// started through sudo as that account, with the policy named, so the gate judges the work and
// stops its tree as the user the work runs as. It refuses unless the gate and the policy can be
// changed by root alone, the account can read the work folder (and write it only with Write), and
// the account can reach none of private nor the user's home.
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
	sudo, err := exec.LookPath("sudo")
	if err != nil {
		return nil, fmt.Errorf("sudo is required for isolation.mode user and was not found: %w", err)
	}
	// A sudo of the user's own earlier in PATH would run the gate as the user and call it isolated.
	if sudo, err = filepath.EvalSymlinks(sudo); err != nil {
		return nil, fmt.Errorf("isolation.mode user: %w", err)
	}
	if sudo, err = filepath.Abs(sudo); err != nil {
		return nil, err
	}
	if err := rootOnly(sudo); err != nil {
		return nil, fmt.Errorf("isolation.mode user: sudo is not the system's: %w", err)
	}
	if _, _, mode, err := statOwner(sudo); err != nil {
		return nil, fmt.Errorf("isolation.mode user: %w", err)
	} else if mode&os.ModeSetuid == 0 {
		return nil, fmt.Errorf("isolation.mode user: %s cannot change user (it is not setuid)", sudo)
	}
	gate, err := host.Binary()
	if err != nil {
		return nil, err
	}
	// What is checked is what runs: the gate and the policy are named by their real paths.
	var real [2]string
	for i, path := range []string{gate, host.Policy} {
		if real[i], err = filepath.EvalSymlinks(path); err != nil {
			return nil, fmt.Errorf("isolation.mode user: %w", err)
		}
		if err := rootOnly(real[i]); err != nil {
			return nil, fmt.Errorf("isolation.mode user: the work could change what judges it: %w", err)
		}
	}
	env, err := childenv.Build(accountEnv, without)
	if err != nil {
		return nil, err
	}
	acct, err := lookAccount(s.Account, env)
	if err != nil {
		return nil, err
	}
	if acct.uid == 0 || int(acct.uid) == os.Getuid() {
		return nil, fmt.Errorf("isolation.account %s must be an account of its own, not root and not the one running Ada", s.Account)
	}
	if slices.Contains(acct.gids, 0) {
		return nil, fmt.Errorf("isolation.account %s is in root's group; it must be in no group that gives it more than its own files", s.Account)
	}
	work, err := filepath.EvalSymlinks(s.Work)
	if err != nil {
		return nil, fmt.Errorf("isolation.work: %w", err)
	}
	if fi, err := os.Stat(work); err != nil || !fi.IsDir() {
		return nil, fmt.Errorf("isolation.work %s is not a folder", work)
	}
	if ok, err := acct.can(work, 5); err != nil {
		return nil, fmt.Errorf("isolation.work: %w", err)
	} else if !ok {
		return nil, fmt.Errorf("isolation.work %s cannot be read by the account %s", work, s.Account)
	}
	writes, err := acct.can(work, 2)
	if err != nil {
		return nil, fmt.Errorf("isolation.work: %w", err)
	}
	if writes && !s.Write {
		return nil, fmt.Errorf("isolation.work %s can be written by the account %s, and isolation.write is off", work, s.Account)
	}
	if !writes && s.Write {
		return nil, fmt.Errorf("isolation.work %s cannot be written by the account %s, and isolation.write is on", work, s.Account)
	}
	above := parents(work)
	for _, p := range above[:len(above)-1] {
		// Whoever can write a folder above can put another folder at the work folder's name.
		if ok, err := acct.can(p, 2); err != nil {
			return nil, fmt.Errorf("isolation.work: %w", err)
		} else if ok {
			return nil, fmt.Errorf("isolation.work %s: the account %s can write %s above it", work, s.Account, p)
		}
	}
	if !s.Write {
		// What an earlier run with isolation.write left, or a file open to everyone, is still writable.
		if err := acct.writesNothingIn(work); err != nil {
			return nil, fmt.Errorf("isolation.write is off, and the account %s can still write in isolation.work: %w", s.Account, err)
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("isolation.mode user: find the home to keep the account out of: %w", err)
	}
	private = append(slices.Clone(private), home)
	// HOME may be set to another folder than the home the system knows.
	if known := systemHome(); known != "" && known != home {
		// Only a home that is the user's: a service account's may be a folder everyone reads.
		if uid, _, _, err := statOwner(known); err == nil && int(uid) == os.Getuid() {
			private = append(private, known)
		}
	}
	for _, path := range private {
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			return nil, fmt.Errorf("isolation.mode user: %w", err)
		}
		for _, want := range []uint32{1, 4} {
			if ok, err := acct.can(real, want); err != nil {
				return nil, fmt.Errorf("isolation.mode user: %w", err)
			} else if ok {
				return nil, fmt.Errorf("isolation.mode user: the account %s can reach %s; take away its access first", s.Account, path)
			}
		}
	}
	inner := execgate.Gate{Path: real[0], Policy: real[1], PlainEnv: true}
	inner.Wrap = func(gateArgs []string) ([]string, error) {
		// -n never asks for a password; -H gives the gate the account's home, where its audit goes.
		return slices.Concat([]string{sudo, "-n", "-H", "-u", s.Account, "--"}, gateArgs), nil
	}
	return &Run{Gate: inner, Env: env, Work: work, Interrupt: func(p *os.Process) error {
		// sudo passes the signal on, and the gate then stops its command's whole tree.
		return p.Signal(syscall.SIGTERM)
	}}, nil
}

// idAccount asks the system's id for the account's user id and groups, so directory services
// count as well as the local files.
func idAccount(name string, env []string) (account, error) {
	var a account
	for i, flag := range []string{"-u", "-G"} {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := exec.CommandContext(ctx, "id", flag, "--", name)
		cmd.Env = env
		out, err := cmd.Output()
		cancel()
		if err != nil {
			return a, fmt.Errorf("isolation.account %s was not found: %w", name, err)
		}
		for _, field := range strings.Fields(string(out)) {
			n, err := strconv.ParseUint(field, 10, 32)
			if err != nil {
				return a, fmt.Errorf("isolation.account %s: id answered %q", name, field)
			}
			if i == 0 {
				a.uid = uint32(n)
			} else {
				a.gids = append(a.gids, uint32(n))
			}
		}
	}
	if len(a.gids) == 0 {
		return a, fmt.Errorf("isolation.account %s: id named no group", name)
	}
	return a, nil
}

func fileOwner(path string) (uid, gid uint32, mode os.FileMode, err error) {
	fi, err := os.Stat(path)
	if err != nil {
		return 0, 0, 0, err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return 0, 0, 0, fmt.Errorf("%s: its owner cannot be read", path)
	}
	return st.Uid, st.Gid, fi.Mode(), nil
}

// parents lists path and every folder above it, from the root down.
func parents(path string) []string {
	var all []string
	for p := filepath.Clean(path); ; p = filepath.Dir(p) {
		all = append(all, p)
		if p == filepath.Dir(p) {
			break
		}
	}
	slices.Reverse(all)
	return all
}

// rootOnlyPath refuses a path that anyone but root can change: the file, or any folder above it,
// where a file of someone's own could be put at the same name.
func rootOnlyPath(path string) error {
	for _, p := range parents(path) {
		uid, _, mode, err := statOwner(p)
		if err != nil {
			return err
		}
		if uid != 0 {
			return fmt.Errorf("%s is not root's", p)
		}
		if mode.Perm()&0o022 != 0 {
			return fmt.Errorf("%s can be written by others (mode %v)", p, mode.Perm())
		}
	}
	return nil
}

// workLimit caps how much of a work folder is read before a job; a larger one is refused.
var workLimit = 20000

// writesNothingIn refuses a work folder holding anything the account owns or can write.
func (a account) writesNothingIn(work string) error {
	seen := 0
	return filepath.WalkDir(work, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if seen++; seen > workLimit {
			return fmt.Errorf("more than %d entries to check", workLimit)
		}
		if path == work || d.Type()&fs.ModeSymlink != 0 {
			// The folder itself is checked by the caller; a link has no permissions of its own.
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		st, ok := fi.Sys().(*syscall.Stat_t)
		if !ok {
			return fmt.Errorf("%s: its owner cannot be read", path)
		}
		if st.Uid == a.uid || a.allowed(st.Uid, st.Gid, fi.Mode(), 2) {
			return fmt.Errorf("%s", path)
		}
		return nil
	})
}

// allowed reads the permission bits that apply to the account: the owner's, else its groups',
// else everyone's. Access lists are not read.
func (a account) allowed(uid, gid uint32, mode os.FileMode, want uint32) bool {
	bits := uint32(mode.Perm())
	switch {
	case a.uid == uid:
		bits >>= 6
	case slices.Contains(a.gids, gid):
		bits >>= 3
	}
	return bits&want == want
}

// can reports whether the account has want (4 read, 2 write, 1 enter or run) on path, which needs
// entering every folder above it.
func (a account) can(path string, want uint32) (bool, error) {
	all := parents(path)
	for i, p := range all {
		uid, gid, mode, err := statOwner(p)
		if err != nil {
			return false, err
		}
		need := uint32(1)
		if i == len(all)-1 {
			need = want
		}
		if !a.allowed(uid, gid, mode, need) {
			return false, nil
		}
	}
	return true, nil
}
