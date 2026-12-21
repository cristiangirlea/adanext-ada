package isolation

import (
	"context"
	"crypto/rand"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cristiangirlea/adanext-ada/internal/egress"
)

// Egress ways a user can choose for container work that lists hosts.
const (
	// EgressAda runs Ada's own proxy in a container of its own, the work's only way out.
	EgressAda = "ada"
	// EgressGate runs the gate's proxy (adanext-exec egress) there instead, which also writes an
	// audit line for each connection.
	EgressGate = "gate"
)

// egressProxy is what the proxy's container runs: a Linux program mounted at inside, its
// arguments before the hosts, the flag each host follows, and whether it writes the gate's audit.
type egressProxy struct {
	program, inside string
	args            []string
	hostFlag        string
	audit           bool
}

// adaProxy is Ada's own proxy, the static Linux ada at program.
func adaProxy(program string) egressProxy {
	return egressProxy{program: program, inside: proxyInside, hostFlag: "-host",
		args: []string{EgressProxyCommand, "-listen", ":" + proxyPort}}
}

// gateProxy is the gate's proxy, the Linux adanext-exec at program, auditing into the state folder
// mounted at statePath.
func gateProxy(program string) egressProxy {
	return egressProxy{program: program, inside: gatePath, hostFlag: "--host", audit: true,
		args: []string{"egress", "--listen", ":" + proxyPort, "--audit-dir", statePath + "/adanext-exec/audit"}}
}

// EgressProxyCommand is the argument that makes Ada's own program the allowlist proxy.
const EgressProxyCommand = "egress-proxy"

const (
	proxyAlias   = "ada-proxy"
	proxyPort    = "3128"
	proxyInside  = "/opt/ada/ada"
	egressMarker = "egress-"
)

// proxyReady is how long the proxy's container has to say it listens.
var proxyReady = 30 * time.Second

// egressRun is one job's way out: an internal network the work's containers join, with no route
// anywhere, and the proxy's container, on that network and on one of its own that leads out.
type egressRun struct {
	id string
}

func (e egressRun) inside() string  { return "ada-in-" + e.id }
func (e egressRun) outside() string { return "ada-out-" + e.id }
func (e egressRun) proxy() string   { return "ada-proxy-" + e.id }

// checkHosts refuses hosts no setting would hold the work to.
func (s Settings) checkHosts(hosts []string) error {
	if len(hosts) == 0 {
		return nil
	}
	for _, h := range hosts {
		if err := egress.Check(h); err != nil {
			return err
		}
	}
	if s.Egress == "" {
		return fmt.Errorf("the job lists hosts, and isolation.egress is not set: nothing would hold it to them")
	}
	return s.egressRuntime()
}

// egressRuntime refuses podman for egress: its internal network either keeps an address on this
// computer or hides its bridge where Ada cannot check it.
func (s Settings) egressRuntime() error {
	if s.Egress != "" && podman(s.Runtime) {
		return fmt.Errorf("isolation.egress %s needs Docker Engine %d or later; under podman Ada cannot keep the work from this computer's services", s.Egress, minEngine)
	}
	return nil
}

// minEngine is the first Docker Engine that gives an internal network's bridge no address here.
const minEngine = 28

// engineVersion refuses a Docker Engine that may leave the job's network a way to this computer.
// It asks the daemon itself, which may run on another machine than Ada.
func engineVersion(rt string, env []string) error {
	out, err := runtimeCall(rt, env, "version", "--format", "{{.Server.Version}}")
	if err != nil {
		return fmt.Errorf("read the Docker Engine version: %w", err)
	}
	v := strings.TrimSpace(out)
	major, _, _ := strings.Cut(v, ".")
	n, err := strconv.Atoi(major)
	if err != nil {
		return fmt.Errorf("read the Docker Engine version: %q is not a version", v)
	}
	if n < minEngine {
		return fmt.Errorf("isolation.egress needs Docker Engine %d or later, which gives the job's network no address on the host; this one is %s", minEngine, v)
	}
	return nil
}

// proxyBinary is the static Linux ada the proxy's container runs.
func (s Settings) proxyBinary() (string, error) {
	path := s.Proxy
	if path == "" {
		if runtime.GOOS != "linux" {
			return "", fmt.Errorf("isolation.proxy must name a Linux ada built with CGO_ENABLED=0 on %s", runtime.GOOS)
		}
		var err error
		if path, err = os.Executable(); err != nil {
			return "", fmt.Errorf("find Ada's own program for the proxy: %w", err)
		}
	}
	f, err := elf.Open(path)
	if err != nil {
		return "", fmt.Errorf("isolation.proxy %s is not a Linux program: %w", path, err)
	}
	defer f.Close()
	// The image may hold no C library, or another one: only a program that needs none runs there.
	for _, p := range f.Progs {
		if p.Type == elf.PT_INTERP {
			return "", fmt.Errorf("isolation.proxy %s needs the system's C library; build ada with CGO_ENABLED=0 for it", path)
		}
	}
	return path, nil
}

// startEgress makes the job's networks and starts its proxy as user, which lets the work reach
// hosts and nothing else. A marker in state names them until they are removed, so a run Ada did
// not finish is cleaned up by the next. The gate's proxy writes its audit into a folder in state
// named as its container, kept like a gate call's.
func startEgress(rt string, env []string, image string, proxy egressProxy, user, state string, hosts []string) (*egressRun, error) {
	if err := engineVersion(rt, env); err != nil {
		return nil, err
	}
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	e := &egressRun{id: hex.EncodeToString(random[:])}
	if err := os.WriteFile(filepath.Join(state, egressMarker+e.id), nil, 0600); err != nil {
		return nil, fmt.Errorf("record the job's networks: %w", err)
	}
	fail := func(err error) (*egressRun, error) {
		rerr := removeEgress(rt, env, state, e.id)
		if rerr == nil && proxy.audit {
			// The proxy is gone, so what it wrote is kept now rather than by some later job.
			rerr = (&Run{state: state}).keepAudit(e.proxy())
		}
		return nil, errors.Join(err, rerr)
	}
	// An internal network's bridge keeps an address on this computer, which leads to every
	// service listening here; isolated gives it none.
	if _, err := runtimeCall(rt, env, "network", "create", "--internal", "--opt", "com.docker.network.bridge.gateway_mode_ipv4=isolated", e.inside()); err != nil {
		return fail(fmt.Errorf("make the job's network: %w", err))
	}
	if err := apartFromHost(rt, env, e.inside()); err != nil {
		return fail(err)
	}
	if _, err := runtimeCall(rt, env, "network", "create", e.outside()); err != nil {
		return fail(fmt.Errorf("make the proxy's network: %w", err))
	}
	args := []string{"run", "--detach", "--name", e.proxy(), "--pull", "never", "--network", e.outside(),
		"--read-only", "--cap-drop", "ALL", "--security-opt", "no-new-privileges", "--pids-limit", "64",
		"--user", user, "--mount", "type=bind,source=" + proxy.program + ",target=" + proxy.inside + ",readonly"}
	if proxy.audit {
		audit := filepath.Join(state, e.proxy())
		if err := os.Mkdir(audit, 0700); err != nil {
			return fail(fmt.Errorf("prepare the egress proxy's audit folder: %w", err))
		}
		args = append(args, "--mount", "type=bind,source="+audit+",target="+statePath)
	}
	args = append(append(args, "--entrypoint", proxy.inside, image), proxy.args...)
	for _, h := range hosts {
		args = append(args, proxy.hostFlag, h)
	}
	if _, err := runtimeCall(rt, env, args...); err != nil {
		return fail(fmt.Errorf("start the egress proxy: %w", err))
	}
	if _, err := runtimeCall(rt, env, "network", "connect", "--alias", proxyAlias, e.inside(), e.proxy()); err != nil {
		return fail(fmt.Errorf("connect the egress proxy to the job's network: %w", err))
	}
	for deadline := time.Now().Add(proxyReady); ; time.Sleep(100 * time.Millisecond) {
		logs, err := runtimeCall(rt, env, "logs", "--tail", logLines, e.proxy())
		if err == nil && strings.Contains(logs, egress.ReadyLine) {
			return e, nil
		}
		// A proxy that cannot run here (another architecture, a file nobody may run) ends at once.
		status, serr := runtimeCall(rt, env, "inspect", "--format", "{{.State.Status}}", e.proxy())
		if s := strings.TrimSpace(status); serr == nil && (s == "exited" || s == "dead") {
			err = fmt.Errorf("its container %s", s)
			// It may have said why between the two reads: an older gate names the unknown command.
			if last, lerr := runtimeCall(rt, env, "logs", "--tail", logLines, e.proxy()); lerr == nil {
				logs = last
			}
		}
		if err != nil || time.Now().After(deadline) {
			return fail(fmt.Errorf("the egress proxy did not start: %v: %s", err, strings.TrimSpace(logs)))
		}
	}
}

// podman reports whether the runtime is podman, by its program's name.
func podman(rt string) bool {
	return strings.HasPrefix(strings.ToLower(filepath.Base(rt)), "podman")
}

// apartFromHost refuses a network on which this computer has an address: the work could reach
// whatever listens here. A runtime that ignored the isolated option, or has none, is caught here.
func apartFromHost(rt string, env []string, network string) error {
	out, err := runtimeCall(rt, env, "network", "inspect", network)
	if err != nil {
		return fmt.Errorf("read the job's network: %w", err)
	}
	subnets, err := networkSubnets(out)
	if err != nil {
		return fmt.Errorf("read the job's network: %w", err)
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return fmt.Errorf("list this computer's addresses: %w", err)
	}
	for _, a := range addrs {
		ipnet, ok := a.(*net.IPNet)
		if !ok {
			continue
		}
		ip, ok := netip.AddrFromSlice(ipnet.IP)
		if !ok {
			continue
		}
		for _, s := range subnets {
			if s.Contains(ip.Unmap()) {
				return fmt.Errorf("the job's network %s holds this computer's address %s, so the work could reach its services; the runtime gave the network's bridge an address (Docker Engine 28 or later gives it none)", s, ip.Unmap())
			}
		}
	}
	return nil
}

// networkSubnets reads the subnets from a runtime's network inspect output: docker's IPAM
// config, or podman's subnets.
func networkSubnets(out string) ([]netip.Prefix, error) {
	var networks []struct {
		IPAM struct {
			Config []struct{ Subnet string }
		}
		Subnets []struct {
			Subnet string `json:"subnet"`
		} `json:"subnets"`
	}
	if err := json.Unmarshal([]byte(out), &networks); err != nil {
		return nil, err
	}
	var subnets []netip.Prefix
	for _, n := range networks {
		texts := make([]string, 0, len(n.IPAM.Config)+len(n.Subnets))
		for _, c := range n.IPAM.Config {
			texts = append(texts, c.Subnet)
		}
		for _, c := range n.Subnets {
			texts = append(texts, c.Subnet)
		}
		for _, t := range texts {
			p, err := netip.ParsePrefix(t)
			if err != nil {
				return nil, fmt.Errorf("subnet %q: %w", t, err)
			}
			subnets = append(subnets, p.Masked())
		}
	}
	if len(subnets) == 0 {
		return nil, errors.New("it shows no subnet, so Ada cannot tell whether it leads to this computer")
	}
	return subnets, nil
}

// proxyEnv points the work's programs at the proxy; one that ignores it reaches nothing.
func proxyEnv() []string {
	url := "http://" + proxyAlias + ":" + proxyPort
	var args []string
	for _, name := range []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"} {
		args = append(args, "--env", name+"="+url)
	}
	return append(args, "--env", "NO_PROXY=", "--env", "no_proxy=")
}

// logLines is how much of the proxy's log Ada reads: a job can make it as long as it likes.
const logLines = "200"

// noteLimit is the most of one refusal line a job's output gets.
const noteLimit = 512

// refusals are the proxy's lines about what it turned away, for the job's output: the last of
// them, each cut short.
func refusals(rt string, env []string, id string) string {
	logs, err := runtimeCall(rt, env, "logs", "--tail", logLines, egressRun{id: id}.proxy())
	if err != nil {
		return ""
	}
	return refusalNotes(logs)
}

// refusalNotes are the refusal lines of a proxy's log, as refusals gives them.
func refusalNotes(logs string) string {
	var lines []string
	for line := range strings.Lines(logs) {
		if !strings.HasPrefix(line, "refused ") {
			continue
		}
		line = strings.TrimSpace(line)
		if len(line) > noteLimit {
			line = strings.ToValidUTF8(line[:noteLimit], "") + "..."
		}
		lines = append(lines, "egress proxy "+line)
	}
	lines = lines[max(0, len(lines)-20):]
	return strings.Join(lines, "\n")
}

// removeEgress removes a job's proxy and networks, and its marker once they are gone.
func removeEgress(rt string, env []string, state, id string) error {
	e := egressRun{id: id}
	var errs []error
	if out, err := runtimeCall(rt, env, "rm", "--force", e.proxy()); err != nil && !gone(out) {
		errs = append(errs, fmt.Errorf("remove the egress proxy %s: %w", e.proxy(), err))
	}
	for _, n := range []string{e.inside(), e.outside()} {
		if out, err := runtimeCall(rt, env, "network", "rm", n); err != nil && !gone(out) {
			errs = append(errs, fmt.Errorf("remove the network %s: %w", n, err))
		}
	}
	if len(errs) == 0 {
		if err := os.Remove(filepath.Join(state, egressMarker+id)); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// gone reports a runtime's answer that the thing to remove was not there.
func gone(out string) bool {
	out = strings.ToLower(out)
	return strings.Contains(out, "no such") || strings.Contains(out, "not found")
}

// runtimeCall runs the container CLI and returns what it printed; its error carries the output.
func runtimeCall(rt string, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, rt, args...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("%s %s: %v: %s", filepath.Base(rt), strings.Join(slices.Clone(args[:min(len(args), 3)]), " "), err, strings.TrimSpace(string(out)))
	}
	return string(out), nil
}
