// Package isolation runs work started from outside the desktop (a chat channel or a schedule) away
// from the user's own files: in a container that sees only its own folder, or as a low-privilege
// account, with the adanext-exec gate inside either.
package isolation

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cristiangirlea/adanext-ada/internal/childenv"
	"github.com/cristiangirlea/adanext-ada/internal/execgate"
)

// Modes a user can choose.
const (
	None      = "none"
	Container = "container"
	User      = "user"
)

// RunAsCommand is the argument that makes Ada's own program the launcher on Windows: it starts a
// command as the low-privilege account.
const RunAsCommand = "run-as"

// Paths inside the container.
const (
	gatePath   = "/opt/adanext-exec/adanext-exec"
	policyPath = "/etc/adanext-exec/policy.json"
	statePath  = "/var/lib/ada-gate"
	workPath   = "/work"
)

// Settings is the isolation setting.
type Settings struct {
	// Mode is none (the default), container or user.
	Mode string `json:"mode"`
	// Account is the low-privilege account the work runs as in user mode.
	Account string `json:"account"`
	// Work is the script work folder in user mode: outside the user's home, readable by Account.
	Work string `json:"work"`
	// Runtime is the container CLI, docker or podman, by name or path; empty means docker.
	Runtime string `json:"runtime"`
	// Image is the image the work runs in; it needs only a shell and the script's own tools.
	Image string `json:"image"`
	// Gate is a Linux adanext-exec that Ada mounts into the container; on Linux it defaults to exec.path.
	Gate string `json:"gate"`
	// Write lets the work change its work folder; by default it can only read it.
	Write bool `json:"write"`
	// Egress is how isolated work reaches the hosts its job lists: empty refuses a job that lists
	// any, ada runs Ada's own allowlist proxy, and gate runs the gate's, which also audits each
	// connection. In container mode the proxy has a container of its own; in user mode it listens
	// on loopback, and firewall rules the user sets up keep the account from anything else.
	Egress string `json:"egress"`
	// Proxy is a static Linux ada the proxy's container runs; on Linux it defaults to Ada itself.
	Proxy string `json:"proxy"`
	// ProxyPort is the loopback port of a user-mode job's proxy; 0 means 3128.
	ProxyPort int `json:"proxy_port"`
	// Launcher is the program that starts the gate as Account on Windows; empty means Ada itself.
	Launcher string `json:"-"`
}

// Validate refuses a setting that cannot isolate anything, so a mistake never runs work unisolated.
func (s Settings) Validate() error {
	switch s.Mode {
	case "", None:
		return nil
	case Container:
	case User:
		if err := s.validEgress(); err != nil {
			return err
		}
		if s.Proxy != "" {
			return fmt.Errorf("isolation.proxy is the program of a container's proxy; in isolation.mode user Ada runs the proxy itself")
		}
		if s.ProxyPort < 0 || s.ProxyPort > 65535 {
			return fmt.Errorf("isolation.proxy_port must be a port number")
		}
		return s.validateUser()
	default:
		return fmt.Errorf("isolation.mode must be none, container or user")
	}
	if err := s.validEgress(); err != nil {
		return err
	}
	if s.ProxyPort != 0 {
		return fmt.Errorf("isolation.proxy_port is for isolation.mode user; a container's proxy has a network of its own")
	}
	if s.Egress == EgressGate && s.Proxy != "" {
		return fmt.Errorf("isolation.proxy is Ada's own proxy; with isolation.egress %s the gate (isolation.gate) is the proxy", EgressGate)
	}
	if err := s.egressRuntime(); err != nil {
		return err
	}
	if s.Proxy != "" && !filepath.IsAbs(s.Proxy) {
		return fmt.Errorf("isolation.proxy must be an absolute path")
	}
	if s.Image == "" {
		return fmt.Errorf("isolation.image is required with isolation.mode container")
	}
	if s.Gate != "" && !filepath.IsAbs(s.Gate) {
		return fmt.Errorf("isolation.gate must be an absolute path")
	}
	if s.Gate == "" && runtime.GOOS != "linux" {
		return fmt.Errorf("isolation.gate must name a Linux adanext-exec on %s", runtime.GOOS)
	}
	return nil
}

func (s Settings) validEgress() error {
	if s.Egress != "" && s.Egress != EgressAda && s.Egress != EgressGate {
		return fmt.Errorf("isolation.egress must be empty, %s or %s", EgressAda, EgressGate)
	}
	return nil
}

// accountName keeps an account from reading as an option or a path on a command line.
var accountName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_.-]{0,31}$`)

func (s Settings) validateUser() error {
	if !accountMode {
		return fmt.Errorf("isolation.mode user is not available on %s yet; use none or container", runtime.GOOS)
	}
	if !accountName.MatchString(s.Account) {
		return fmt.Errorf("isolation.account must name the low-privilege account for isolation.mode user")
	}
	if !filepath.IsAbs(s.Work) {
		return fmt.Errorf("isolation.work must be an absolute path with isolation.mode user")
	}
	return nil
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

// workLimit caps how much of a work folder is read before a job; a larger one is refused.
var workLimit = 20000

// On reports whether work from outside the desktop runs isolated.
func (s Settings) On() bool { return s.Mode == Container || s.Mode == User }

type localKey struct{}

// WithLocal marks work the user started at this computer, which isolation leaves alone.
func WithLocal(ctx context.Context) context.Context { return context.WithValue(ctx, localKey{}, true) }

// Local reports whether ctx was marked by WithLocal; anything else counts as started from outside.
func Local(ctx context.Context) bool { v, _ := ctx.Value(localKey{}).(bool); return v }

// Isolated reports whether work started under ctx must run isolated.
func (s Settings) Isolated(ctx context.Context) bool { return s.On() && !Local(ctx) }

// runtimeEnv are what docker and podman read besides the system variables.
var runtimeEnv = []string{
	"DOCKER_HOST", "DOCKER_CONTEXT", "DOCKER_CONFIG", "DOCKER_CERT_PATH", "DOCKER_TLS_VERIFY",
	"CONTAINER_HOST", "CONTAINERS_CONF", "XDG_RUNTIME_DIR", "XDG_CONFIG_HOME", "XDG_DATA_HOME",
}

// Run is the gate for one piece of work, each of whose calls starts a container of its own.
type Run struct {
	Gate execgate.Gate
	Env  []string
	// Work is the folder the work starts in, when the mode names its own.
	Work string
	// Interrupt, when set, asks the gate to stop its command's tree: killing what Ada started
	// would leave the tree running where it belongs to another account.
	Interrupt func(*os.Process) error
	// Notes are what the run has to add to the work's output, such as hosts the proxy refused.
	Notes   string
	runtime string
	state   string
	mu      sync.Mutex
	names   []string
	stale   []string
	done    []string
	// egress is this run's proxy and networks; staleEgress are those of runs Ada did not finish.
	egress      string
	staleEgress []string
	// loopback is a user-mode run's proxy.
	loopback *loopback
}

// start names a new container call and gives it an empty audit folder of its own, so the work
// never sees earlier audit lines.
func (r *Run) start() (string, string, error) {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", "", err
	}
	name := "ada-" + hex.EncodeToString(random[:])
	dir := filepath.Join(r.state, name)
	if err := os.Mkdir(dir, 0700); err != nil {
		return "", "", fmt.Errorf("prepare the gate's audit folder: %w", err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	r.names = append(r.names, name)
	return name, dir, nil
}

// Prepare returns the gate for one run: every gate call becomes a container run of the image with
// only work (read-only unless Write), the gate, its policy and a fresh audit folder under state
// mounted. host is the exec setting: its policy, or the user's default policy file, is mounted, and
// its binary is used where isolation.gate is empty. With no hosts the work has no network; with
// hosts its only way out is a proxy that lets it reach them and nothing else.
func (s Settings) Prepare(host execgate.Gate, work, state string, without, hosts []string) (*Run, error) {
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if s.Mode != Container {
		return nil, fmt.Errorf("isolation.mode %q has no container to prepare", s.Mode)
	}
	if err := s.checkHosts(hosts); err != nil {
		return nil, err
	}
	var proxy string
	if len(hosts) > 0 && s.Egress == EgressAda {
		var err error
		if proxy, err = s.proxyBinary(); err != nil {
			return nil, err
		}
	}
	rt, err := lookRuntime(s.Runtime)
	if err != nil {
		return nil, err
	}
	gate := s.Gate
	if gate == "" {
		if gate, err = host.Binary(); err != nil {
			return nil, err
		}
	}
	policy := host.Policy
	if policy != "" && !filepath.IsAbs(policy) {
		return nil, fmt.Errorf("exec.policy must be an absolute path")
	}
	if policy == "" {
		// Without --policy the gate reads the user's policy.json, which the container cannot see.
		if policy, err = defaultPolicy(); err != nil {
			return nil, err
		}
	}
	for _, path := range []string{work, gate, state, policy, proxy} {
		// A comma would end the path inside the runtime's --mount value.
		if strings.Contains(path, ",") {
			return nil, fmt.Errorf("isolation cannot mount %s: the path holds a comma", path)
		}
	}
	env, err := childenv.Build(append(append([]string{}, childenv.System...), runtimeEnv...), without)
	if err != nil {
		return nil, err
	}
	r := &Run{Env: env, runtime: rt, state: state}
	// Call folders an earlier run left when Ada stopped before cleaning up: merged and removed with
	// this run's own, so their lines are kept.
	if entries, err := os.ReadDir(state); err == nil {
		for _, e := range entries {
			switch {
			case !e.IsDir():
			case strings.HasPrefix(e.Name(), "ada-"):
				r.stale = append(r.stale, e.Name())
			case strings.HasPrefix(e.Name(), "done-"):
				// Already merged, only its deletion failed: deleted again, never copied twice.
				r.done = append(r.done, e.Name())
			}
			if id, ok := strings.CutPrefix(e.Name(), egressMarker); ok && e.Type().IsRegular() {
				r.staleEgress = append(r.staleEgress, id)
			}
		}
	}
	mount := func(host, inside string, write bool) []string {
		m := "type=bind,source=" + host + ",target=" + inside
		if !write {
			m += ",readonly"
		}
		return []string{"--mount", m}
	}
	// Never root inside: the gate refuses root, and so should the work. On a Linux host the files
	// it writes keep the user's owner; elsewhere it runs as nobody.
	user := "65534:65534"
	if uid := os.Getuid(); uid > 0 {
		user = strconv.Itoa(uid) + ":" + strconv.Itoa(os.Getgid())
	}
	network := []string{"--network", "none"}
	if len(hosts) > 0 {
		// Ada's proxy writes nothing and runs as nobody; the gate's writes its audit as the work does.
		spec, as := adaProxy(proxy), "65534:65534"
		if s.Egress == EgressGate {
			spec, as = gateProxy(gate), user
		}
		e, err := startEgress(rt, env, s.Image, spec, as, state, hosts)
		if err != nil {
			return nil, err
		}
		r.egress = e.id
		network = append([]string{"--network", e.inside()}, proxyEnv()...)
	}
	// --pull never: a mistyped image is refused, never fetched from a registry.
	args := []string{"--pull", "never", "--read-only", "--tmpfs", "/tmp",
		"--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--pids-limit", "256",
		"--workdir", workPath,
		"--env", "HOME=/tmp", "--env", "XDG_STATE_HOME=" + statePath, "--env", "XDG_CONFIG_HOME=/tmp/.config",
	}
	args = append(args, network...)
	args = append(args, mount(work, workPath, s.Write)...)
	args = append(args, mount(gate, gatePath, false)...)
	args = append(args, "--user", user)
	if podman(rt) {
		// Rootless podman shows the user's files as root's unless it keeps the user's ids.
		args = append(args, "--userns=keep-id")
	}
	inner := execgate.Gate{Path: gatePath}
	if policy != "" {
		args = append(args, mount(policy, policyPath, false)...)
		inner.Policy = policyPath
	}
	inner.Wrap = func(gateArgs []string) ([]string, error) {
		name, audit, err := r.start()
		if err != nil {
			return nil, err
		}
		// --interactive passes standard input, which the gate's check reads its request from.
		return slices.Concat([]string{rt, "run", "--rm", "--interactive", "--name", name}, args,
			mount(audit, statePath, true), []string{s.Image}, gateArgs), nil
	}
	r.Gate = inner
	return r, nil
}

// defaultPolicy is the policy file the gate would read on this computer without --policy, or ""
// when there is none and the gate uses its built-in rules.
func defaultPolicy() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("find the gate's default policy: %w", err)
	}
	path := filepath.Join(dir, "adanext-exec", "policy.json")
	if _, err := os.Lstat(path); errors.Is(err, fs.ErrNotExist) {
		return "", nil
	} else if err != nil {
		return "", fmt.Errorf("find the gate's default policy: %w", err)
	}
	return path, nil
}

// auditLimit caps what one container call may add to the kept audit.
const auditLimit = 1 << 20

// Remove stops and removes the run's containers that are still there, as after a timeout of
// Ada's own, where killing the runtime's CLI may leave its container running. It then appends each
// call's audit lines to the kept audit folder under state and deletes the call's own folder.
func (r *Run) Remove() error {
	if r.runtime == "" {
		// An account's run has no container, and its audit stays in the account's own folder.
		return r.removeLoopback()
	}
	r.mu.Lock()
	names := slices.Clone(r.names)
	r.mu.Unlock()
	// A folder's name is its container's: one a stopped Ada left may still be running.
	names = append(slices.Clone(r.stale), names...)
	var errs []error
	if len(names) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, r.runtime, append([]string{"rm", "--force"}, names...)...)
		cmd.Env = r.Env
		if out, err := cmd.CombinedOutput(); err != nil && !onlyGone(string(out), names) {
			// The folders stay: they are the only record of the names, so the next run tries again,
			// and a container still running may still be writing to its folder.
			errs = append(errs, fmt.Errorf("remove containers %s (tried again with the next job): %v: %s", strings.Join(names, " "), err, strings.TrimSpace(string(out))))
			names = nil
		}
	}
	for _, name := range names {
		if err := r.keepAudit(name); err != nil {
			errs = append(errs, err)
		}
	}
	for _, name := range r.done {
		if err := os.RemoveAll(filepath.Join(r.state, name)); err != nil {
			errs = append(errs, fmt.Errorf("remove the gate's audit folder %s: %w", name, err))
		}
	}
	// After the work's containers, which hold the job's network while they run.
	ids := slices.Clone(r.staleEgress)
	if r.egress != "" {
		r.Notes = refusals(r.runtime, r.Env, r.egress)
		ids = append(ids, r.egress)
	}
	for _, id := range ids {
		if err := removeEgress(r.runtime, r.Env, r.state, id); err != nil {
			errs = append(errs, fmt.Errorf("%w (tried again with the next job)", err))
			continue
		}
		// The gate's proxy is gone, so its audit folder is complete; a stale one was kept above.
		if err := r.keepAudit(egressRun{id: id}.proxy()); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// onlyGone reports whether every line rm printed names a container it removed or says one was
// already gone, as one with --rm is once it exits.
func onlyGone(out string, names []string) bool {
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if !slices.Contains(names, strings.TrimSpace(line)) && !strings.Contains(strings.ToLower(line), "no such container") {
			return false
		}
	}
	return true
}

// keepAudit copies one call's audit files into the kept folder, reading them through an os.Root so
// a link the work planted cannot point the copy anywhere else.
func (r *Run) keepAudit(name string) (err error) {
	// Renamed before the copy, so a folder that cannot be renamed or deleted is never merged twice.
	dir := filepath.Join(r.state, "done-"+strings.TrimPrefix(name, "ada-"))
	if err := os.Rename(filepath.Join(r.state, name), dir); errors.Is(err, fs.ErrNotExist) {
		return nil
	} else if err != nil {
		return fmt.Errorf("remove the gate's audit folder %s: %w", name, err)
	}
	defer func() {
		if rerr := os.RemoveAll(dir); rerr != nil {
			err = errors.Join(err, fmt.Errorf("remove the gate's audit folder %s: %w", name, rerr))
		}
	}()
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fmt.Errorf("read the gate's audit for %s: %w", name, err)
	}
	defer root.Close()
	entries, err := auditEntries(root)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	var errs []error
	if err != nil {
		errs = append(errs, fmt.Errorf("read the gate's audit for %s: %w", name, err))
	}
	defer func() { err = errors.Join(append(errs, err)...) }()
	kept := filepath.Join(r.state, "adanext-exec", "audit")
	if err := os.MkdirAll(kept, 0700); err != nil {
		return fmt.Errorf("keep the gate's audit: %w", err)
	}
	budget := int64(auditLimit)
	var cut bool
	for _, e := range entries {
		// Only the gate's own day files: anything else the work left there is not kept.
		if !e.Type().IsRegular() || !auditName.MatchString(e.Name()) {
			continue
		}
		if budget <= 0 {
			cut = true
			continue
		}
		// The script shares the gate's user in there, so a file may be any size: read only the budget.
		data, more, err := readAtMost(root, "adanext-exec/audit/"+e.Name(), budget)
		cut = cut || more
		if err != nil {
			// One file the work made unreadable does not stop the others being kept.
			errs = append(errs, fmt.Errorf("read the gate's audit for %s: %w", name, err))
			continue
		}
		if len(data) == 0 {
			continue
		}
		if data[len(data)-1] != '\n' {
			// A cut line is ended, so the next call's lines still start on their own.
			data = append(data, '\n')
		}
		budget -= int64(len(data))
		f, err := os.OpenFile(filepath.Join(kept, e.Name()), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			return fmt.Errorf("keep the gate's audit: %w", err)
		}
		_, err = f.Write(data)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return fmt.Errorf("keep the gate's audit: %w", err)
		}
	}
	if cut {
		// A job can fill the folder on purpose: what was dropped is said, never silent.
		return fmt.Errorf("the gate's audit of %s was cut at %d bytes; the rest was not kept", name, auditLimit)
	}
	return nil
}

// auditName is the gate's file for one day (UTC), the only kind the gate writes in its audit folder.
var auditName = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}\.jsonl$`)

// auditEntryLimit caps how much of a call's audit folder is listed, as the work can fill it.
const auditEntryLimit = 256

// auditEntries lists at most auditEntryLimit entries of a call's audit folder, and says when there
// were more.
func auditEntries(root *os.Root) ([]fs.DirEntry, error) {
	f, err := root.Open("adanext-exec/audit")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	entries, err := f.ReadDir(auditEntryLimit)
	if errors.Is(err, io.EOF) {
		err = nil
	}
	if err == nil && len(entries) == auditEntryLimit {
		if more, _ := f.ReadDir(1); len(more) > 0 {
			err = fmt.Errorf("more than %d entries; the rest were not kept", auditEntryLimit)
		}
	}
	// Day order, so the kept lines read as they were written.
	slices.SortFunc(entries, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	return entries, err
}

// readAtMost reads at most n bytes of a regular file under root, and says whether there was more.
func readAtMost(root *os.Root, name string, n int64) ([]byte, bool, error) {
	// Non-blocking, so a FIFO the work planted cannot hold the open; Stat then skips it.
	f, err := root.OpenFile(name, os.O_RDONLY|openNonblock, 0)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	if info, err := f.Stat(); err != nil {
		return nil, false, err
	} else if !info.Mode().IsRegular() {
		return nil, false, nil
	}
	// One byte past the budget says whether anything was left behind.
	data, err := io.ReadAll(io.LimitReader(f, n+1))
	if int64(len(data)) > n {
		return data[:n], true, err
	}
	return data, false, err
}

func lookRuntime(name string) (string, error) {
	if name == "" {
		name = "docker"
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("the container runtime was not found (isolation.runtime): %w", err)
	}
	return filepath.Abs(path)
}
