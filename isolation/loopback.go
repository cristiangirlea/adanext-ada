package isolation

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/cristiangirlea/adanext-ada/internal/childenv"
	"github.com/cristiangirlea/adanext-ada/internal/egress"
	"github.com/cristiangirlea/adanext-ada/internal/execgate"
)

// defaultProxyPort is the loopback port of a user-mode job's proxy, which the account's firewall
// rules let it reach and nothing else.
const defaultProxyPort = 3128

// port is the loopback port of a user-mode job's proxy.
func (s Settings) port() int {
	if s.ProxyPort == 0 {
		return defaultProxyPort
	}
	return s.ProxyPort
}

// loopbackPrefix names the audit folder of a user-mode job's gate proxy in the gate's state.
const loopbackPrefix = "ada-loopback-"

// loopback is a user-mode job's proxy, on this computer's loopback, run by Ada as the user.
type loopback struct {
	stop func() error
	log  *tailLog
	// audit is the gate proxy's audit folder in state, kept when it has stopped.
	audit string
	// listener is Ada's own proxy's, closed by tests to end it early.
	listener net.Listener
	// ended closes once the proxy has ended and stop would see it.
	ended chan struct{}
	// addr is where the proxy listens.
	addr string
}

// tailLog keeps the last of what a proxy logged: a job can make it log as much as it likes.
type tailLog struct {
	mu    sync.Mutex
	lines []string
	// refused, when set, gets each refusal as the proxy logs it.
	refused func(note string)
}

func (t *tailLog) add(line string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.refused != nil {
		if note := refusalNotes(line); note != "" {
			t.refused(note)
		}
	}
	t.lines = append(t.lines, line)
	if len(t.lines) > 400 {
		t.lines = append(t.lines[:0], t.lines[200:]...)
	}
}

func (t *tailLog) Write(p []byte) (int, error) {
	for line := range strings.Lines(string(p)) {
		t.add(line)
	}
	return len(p), nil
}

func (t *tailLog) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return strings.Join(t.lines, "")
}

// HoldTo starts the proxy that holds a user-mode job to hosts: on loopback at isolation.proxy_port,
// Ada's own (egress ada) or the gate's, which writes its audit lines into a folder in state that
// Remove keeps as a container call's (egress gate). The account reaches it, and nothing else,
// only through firewall rules the user set up, which Ada cannot check. Remove stops it and adds
// what it refused to Notes.
func (r *Run) HoldTo(s Settings, host execgate.Gate, state string, without, hosts []string) error {
	if len(hosts) == 0 {
		return nil
	}
	if err := s.Validate(); err != nil {
		return err
	}
	if s.Mode != User {
		return fmt.Errorf("isolation.mode %q holds a job to its hosts in its own network", s.Mode)
	}
	for _, h := range hosts {
		if err := egress.Check(h); err != nil {
			return err
		}
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(s.port()))
	var l *loopback
	var err error
	switch s.Egress {
	case EgressAda:
		l, err = adaLoopback(addr, hosts, &tailLog{}, duringJob)
	case EgressGate:
		r.state = state
		// Folders an Ada that stopped during a job left: kept with this job's.
		if entries, err := os.ReadDir(state); err == nil {
			for _, e := range entries {
				if e.IsDir() && strings.HasPrefix(e.Name(), loopbackPrefix) {
					r.stale = append(r.stale, e.Name())
				}
			}
		}
		l, err = gateLoopback(host, addr, state, without, hosts, &tailLog{})
	default:
		return fmt.Errorf("the job lists hosts, and isolation.egress is not set: nothing would hold it to them")
	}
	if err != nil {
		return err
	}
	r.loopback = l
	if runtime.GOOS != "windows" {
		// sudo passes these on only where its rules keep them; the account's own environment holds
		// them on Windows.
		url := "http://" + addr
		for _, name := range proxyNames {
			r.Env = append(r.Env, name+"="+url)
		}
	}
	return nil
}

// proxyNames are the variables that point a program at a proxy.
var proxyNames = []string{"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "ALL_PROXY", "all_proxy"}

// portTaken is what a refusal adds when the proxy's port is not free.
const portTaken = "another program holds isolation.proxy_port, perhaps the gate's proxy of an Ada that stopped during a job"

// duringJob is when a user-mode job's proxy ended, for the error that says so.
const duringJob = "during the job"

// adaLoopback runs Ada's own proxy in this process, logging into log; during says when it ended,
// should it end before it is stopped.
func adaLoopback(addr string, hosts []string, log *tailLog, during string) (*loopback, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("start the egress proxy on %s: %w%s", addr, err, taken(addr))
	}
	ctx, cancel := context.WithCancel(context.Background())
	ended := make(chan struct{})
	var served error
	go func() {
		served = (&egress.Proxy{Hosts: hosts, Log: log}).Serve(ctx, ln)
		close(ended)
	}()
	return &loopback{log: log, listener: ln, ended: ended, addr: ln.Addr().String(), stop: func() error {
		select {
		case <-ended:
			cancel()
			return fmt.Errorf("the egress proxy ended %s: %v", during, served)
		default:
		}
		cancel()
		<-ended
		return nil
	}}, nil
}

// gateReady is how long the gate's proxy has to say it listens.
var gateReady = 10 * time.Second

// gateStop is how long the gate's proxy has to close its tunnels once asked to stop.
var gateStop = 5 * time.Second

// taken is what a refusal adds when a fixed port is not free; a free port picked for the proxy
// cannot be another program's.
func taken(addr string) string {
	if strings.HasSuffix(addr, ":0") {
		return ""
	}
	return "; " + portTaken
}

// gateLoopback runs the gate's proxy as the user, in a process tree that ends with Ada, writing
// its audit into a folder of its own in state.
func gateLoopback(host execgate.Gate, addr, state string, without, hosts []string, log *tailLog) (*loopback, error) {
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return nil, err
	}
	name := loopbackPrefix + hex.EncodeToString(random[:])
	if err := os.Mkdir(filepath.Join(state, name), 0700); err != nil {
		return nil, fmt.Errorf("prepare the egress proxy's audit folder: %w", err)
	}
	l, err := gateLocal(host, addr, filepath.Join(state, name, "adanext-exec", "audit"), without, hosts, log, duringJob)
	if err != nil {
		// Once the proxy is gone, what it wrote is kept now rather than by some later job.
		return nil, errors.Join(err, (&Run{state: state}).keepAudit(name))
	}
	l.audit = name
	return l, nil
}

// gateLocal runs the gate's proxy as the user, in a process tree that ends with Ada, logging into
// log. It writes its audit into audit, or into the gate's own when audit is empty; during says
// when it ended, should it end before it is stopped.
func gateLocal(host execgate.Gate, addr, audit string, without, hosts []string, log *tailLog, during string) (*loopback, error) {
	gate, err := host.Binary()
	if err != nil {
		return nil, err
	}
	env, err := childenv.Build(childenv.System, without)
	if err != nil {
		return nil, err
	}
	args := []string{"egress", "--listen", addr}
	if audit != "" {
		args = append(args, "--audit-dir", audit)
	}
	for _, h := range hosts {
		args = append(args, "--host", h)
	}
	cmd := exec.Command(gate, args...)
	// With them the gate finds the user's own audit folder, as for every command.
	cmd.Env = host.Env(env)
	cmd.Stderr = log
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	kill, release, err := startTree(cmd)
	if err != nil {
		return nil, fmt.Errorf("start the gate's egress proxy: %w", err)
	}
	exited := make(chan error, 1)
	ended := make(chan struct{})
	// ready gets what follows the line that says the proxy listens, or false when it ended first.
	type readiness struct {
		found bool
		rest  string
	}
	ready := make(chan readiness, 1)
	go func() {
		lines := bufio.NewScanner(out)
		found := false
		for lines.Scan() {
			if rest, ok := strings.CutPrefix(lines.Text(), egress.ReadyLine); ok && !found {
				found = true
				ready <- readiness{true, rest}
			}
		}
		io.Copy(io.Discard, out)
		if !found {
			ready <- readiness{}
		}
		err := cmd.Wait()
		release()
		exited <- err
		close(ended)
	}()
	stop := func() error {
		select {
		case err := <-exited:
			return fmt.Errorf("the gate's egress proxy ended %s (%v): %s", during, err, strings.TrimSpace(log.String()))
		default:
		}
		// Asked first, so it closes its tunnels and writes their lines; Windows has no such request.
		if runtime.GOOS == "windows" || cmd.Process.Signal(syscall.SIGTERM) != nil {
			kill()
		}
		select {
		case err := <-exited:
			return stopped(err)
		case <-time.After(gateStop):
			kill()
			<-exited
			return fmt.Errorf("the gate's egress proxy did not stop within %v and was killed; its last tunnels may lack their closed lines", gateStop)
		}
	}
	select {
	case r := <-ready:
		if r.found {
			// What a program is told to use as its proxy is on this computer, whatever the gate says.
			listening, _, _ := strings.Cut(r.rest, " ")
			if host, port, err := net.SplitHostPort(listening); err != nil || host != "127.0.0.1" || port == "0" || (!strings.HasSuffix(addr, ":0") && listening != addr) {
				return nil, errors.Join(fmt.Errorf("the gate's egress proxy says it listens on %q, not on %s", listening, addr), stop())
			}
			return &loopback{log: log, stop: stop, ended: ended, addr: listening}, nil
		}
		err := <-exited
		text := strings.TrimSpace(log.String())
		if strings.Contains(text, "address already in use") || strings.Contains(text, "Only one usage") {
			text += taken(addr)
		}
		return nil, fmt.Errorf("the gate's egress proxy ended at once (%v): %s", err, text)
	case <-time.After(gateReady):
		err := stop()
		return nil, errors.Join(fmt.Errorf("the gate's egress proxy did not start within %v: %s", gateReady, strings.TrimSpace(log.String())), err)
	}
}

// stopped is nil for a proxy that ended because it was asked to.
func stopped(err error) error {
	var exit *exec.ExitError
	if err == nil || errors.As(err, &exit) && (!exit.Exited() || runtime.GOOS == "windows") {
		return nil
	}
	return fmt.Errorf("the gate's egress proxy: %w", err)
}

// removeLoopback stops a user-mode job's proxy, notes what it refused, and keeps the gate proxy's
// audit, with what earlier runs Ada did not finish left.
func (r *Run) removeLoopback() error {
	var errs []error
	names := r.stale
	if r.loopback != nil {
		if err := r.loopback.stop(); err != nil {
			errs = append(errs, err)
		}
		r.Notes = refusalNotes(r.loopback.log.String())
		if r.loopback.audit != "" {
			names = append(names, r.loopback.audit)
		}
		r.loopback = nil
	}
	for _, name := range names {
		if err := r.keepAudit(name); err != nil {
			errs = append(errs, err)
		}
	}
	r.stale = nil
	return errors.Join(errs...)
}
