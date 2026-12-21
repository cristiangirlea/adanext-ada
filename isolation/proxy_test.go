package isolation

import (
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/internal/execgate"
	"github.com/cristiangirlea/adanext-ada/internal/execgate/gatetest"
)

// notes collects what a proxy refused, as it refuses it.
type notes struct {
	mu   sync.Mutex
	seen []string
}

func (n *notes) add(note string) {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.seen = append(n.seen, note)
}

func (n *notes) wait(t *testing.T, want string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		n.mu.Lock()
		got := strings.Join(n.seen, "\n")
		n.mu.Unlock()
		if strings.Contains(got, want) {
			return
		}
	}
	t.Fatalf("no refusal note naming %s", want)
}

func listenPort(t *testing.T, p *Proxy) int {
	t.Helper()
	host, port, err := net.SplitHostPort(p.Addr)
	n, perr := strconv.Atoi(port)
	if err != nil || host != "127.0.0.1" || perr != nil || n == 0 {
		t.Fatalf("proxy listens on %q, want a free port on 127.0.0.1", p.Addr)
	}
	return n
}

func TestStartProxyHoldsToTheHostsAndReportsRefusals(t *testing.T) {
	for _, kind := range []string{EgressAda, EgressGate} {
		t.Run(kind, func(t *testing.T) {
			// The gate's proxy writes into the user's own audit folder, which it finds as every command does.
			state := t.TempDir()
			t.Setenv("XDG_STATE_HOME", state)
			var seen notes
			p, err := StartProxy(kind, *gatetest.Install(t, gatetest.Allow), nil, []string{"chat.example"}, seen.add)
			if err != nil {
				t.Fatal(err)
			}
			port := listenPort(t, p)
			if got := ask(t, port, "outside.example:443"); !strings.Contains(got, " 403 ") {
				t.Fatalf("an unlisted host got %q", got)
			}
			seen.wait(t, `egress proxy refused "outside.example:443"`)
			if err := p.Stop(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-p.Ended():
			default:
				t.Fatal("Ended is open after Stop")
			}
			if c, err := net.DialTimeout("tcp", p.Addr, time.Second); err == nil {
				c.Close()
				t.Fatal("the proxy still listens after Stop")
			}
			if kind == EgressGate {
				days, _ := filepath.Glob(filepath.Join(state, "adanext-exec", "audit", "*.jsonl"))
				if len(days) != 1 {
					t.Fatalf("the gate's proxy wrote no audit in the user's state folder: %v", days)
				}
			}
		})
	}
}

func TestStartProxyThatEndsSaysSo(t *testing.T) {
	p, err := StartProxy(EgressAda, execgate.Gate{}, nil, []string{"chat.example"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	p.l.listener.Close()
	select {
	case <-p.Ended():
	case <-time.After(10 * time.Second):
		t.Fatal("Ended stayed open after the proxy ended")
	}
	if err := p.Stop(); err == nil {
		t.Fatal("Stop did not say the proxy had ended")
	}
}

func TestStartProxyRefuses(t *testing.T) {
	// A gate's proxy writes into the user's audit folder: the test's own, never the real one.
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	missing := execgate.Gate{Path: filepath.Join(t.TempDir(), "adanext-exec"+filepath.Ext(os.Args[0]))}
	for name, c := range map[string]struct {
		kind  string
		gate  string // the fake gate's egress mode, or "" for the gate given
		given execgate.Gate
		hosts []string
		want  string
	}{
		"no kind":             {"", "", execgate.Gate{}, []string{"chat.example"}, "egress must be"},
		"unknown kind":        {"direct", "", execgate.Gate{}, []string{"chat.example"}, "egress must be"},
		"no hosts":            {EgressAda, "", execgate.Gate{}, nil, "no hosts"},
		"too wide host":       {EgressAda, "", execgate.Gate{}, []string{"*.example"}, "*.example"},
		"gate not there":      {EgressGate, "", missing, []string{"chat.example"}, "exec.path"},
		"gate without egress": {EgressGate, gatetest.OldEgress, execgate.Gate{}, []string{"chat.example"}, `unknown command "egress"`},
		"gate elsewhere":      {EgressGate, gatetest.EgressElsewhere, execgate.Gate{}, []string{"chat.example"}, "192.0.2.1:3128"},
	} {
		t.Run(name, func(t *testing.T) {
			gate := c.given
			if c.gate != "" {
				g := gatetest.Install(t, gatetest.Allow)
				if err := os.WriteFile(filepath.Join(filepath.Dir(g.Path), "egress-mode"), []byte(c.gate), 0600); err != nil {
					t.Fatal(err)
				}
				gate = *g
			}
			p, err := StartProxy(c.kind, gate, nil, c.hosts, nil)
			if err == nil {
				p.Stop()
				t.Fatal("started")
			}
			if !strings.Contains(err.Error(), c.want) {
				t.Fatalf("StartProxy gave %v, want an error naming %q", err, c.want)
			}
			if c.gate == "" {
				return
			}
			for _, addr := range gatetest.EgressAddrs(t, &gate) {
				if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
					c.Close()
					t.Fatalf("the gate's proxy at %s outlived the refusal", addr)
				}
			}
		})
	}
}
