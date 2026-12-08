package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/cristiangirlea/adanext-ada/internal/execgate"
	"github.com/cristiangirlea/adanext-ada/internal/execgate/gatetest"
)

// throughProxy is what the fake plugin finds at the proxy Ada gave it: the answer to a tunnel to
// a host its manifest does not list.
func throughProxy(proxy string) string {
	if proxy == "" {
		return "none"
	}
	addr, ok := strings.CutPrefix(proxy, "http://")
	if !ok {
		return "malformed " + proxy
	}
	// First a tunnel to its own secret, which the status Ada shows must not repeat.
	if s, err := net.DialTimeout("tcp", addr, 5*time.Second); err == nil {
		s.SetDeadline(time.Now().Add(10 * time.Second))
		secret := os.Getenv("ADA_FAKE_SERVICE")
		fmt.Fprintf(s, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", secret, secret)
		bufio.NewReader(s).ReadString('\n')
		s.Close()
	}
	c, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		return "unreachable"
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	fmt.Fprint(c, "CONNECT outside.example:443 HTTP/1.1\r\nHost: outside.example:443\r\n\r\n")
	status, err := bufio.NewReader(c).ReadString('\n')
	if err != nil {
		return "no answer"
	}
	return strings.TrimSpace(status)
}

// setting changes one top-level setting in the fixture's settings file.
func (f *fixture) setting(key string, value any) {
	f.t.Helper()
	data, err := os.ReadFile(f.config)
	if err != nil {
		f.t.Fatal(err)
	}
	var settings map[string]any
	if err := json.Unmarshal(data, &settings); err != nil {
		f.t.Fatal(err)
	}
	settings[key] = value
	if data, err = json.Marshal(settings); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(f.config, data, 0600); err != nil {
		f.t.Fatal(err)
	}
}

// proxyPlugin installs the fake plugin that reports what it finds at its proxy.
func (f *fixture) proxyPlugin() string {
	f.t.Helper()
	path := filepath.Join(f.dir, "ada-fake-channel-proxy"+filepath.Ext(os.Args[0]))
	if err := os.Link(filepath.Join(f.dir, "ada-fake-channel"+filepath.Ext(os.Args[0])), path); err != nil {
		f.t.Fatal(err)
	}
	return path
}

// gate installs the fake gate as Ada's exec gate, its egress proxy behaving as mode says.
func (f *fixture) gate(mode string) *execgate.Gate {
	f.t.Helper()
	g := gatetest.Install(f.t, gatetest.Allow)
	if mode != gatetest.Allow {
		if err := os.WriteFile(filepath.Join(filepath.Dir(g.Path), "egress-mode"), []byte(mode), 0600); err != nil {
			f.t.Fatal(err)
		}
	}
	f.setting("exec", map[string]string{"path": g.Path, "policy": g.Policy})
	return g
}

// pluginRun is one run of the fake plugin that reports what it finds at its proxy.
type pluginRun struct {
	proxy string // the proxy Ada gave it, or "none"
	addr  string // where that proxy listens
	conn  net.Conn
	lines *bufio.Scanner
}

// proxyRun accepts the fake plugin's connection and reads which proxy it was given.
func (f *fixture) proxyRun() *pluginRun {
	f.t.Helper()
	f.listener.(*net.TCPListener).SetDeadline(time.Now().Add(startWait))
	c, err := f.listener.Accept()
	if err != nil {
		f.t.Fatal(err)
	}
	f.t.Cleanup(func() { c.Close() })
	r := &pluginRun{conn: c, lines: bufio.NewScanner(c)}
	proxy, ok := strings.CutPrefix(r.line(f.t), "proxy ")
	if !ok {
		f.t.Fatalf("the fake plugin did not say its proxy: %q", proxy)
	}
	r.proxy, r.addr = proxy, strings.TrimPrefix(proxy, "http://")
	return r
}

// line is the plugin's next line.
func (r *pluginRun) line(t *testing.T) string {
	t.Helper()
	r.conn.SetReadDeadline(time.Now().Add(eventWait))
	if !r.lines.Scan() {
		t.Fatalf("the fake plugin said no more: %v", r.lines.Err())
	}
	return r.lines.Text()
}

// listening says whether something accepts connections at addr.
func listening(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, time.Second)
	if err == nil {
		c.Close()
	}
	return err == nil
}

// waitAll waits for a line holding each of parts, in any order.
func (lines logLines) waitAll(t *testing.T, parts ...string) {
	t.Helper()
	timeout := time.After(eventWait)
	for len(parts) > 0 {
		select {
		case line := <-lines:
			parts = slices.DeleteFunc(parts, func(part string) bool { return strings.Contains(line, part) })
		case <-timeout:
			t.Fatalf("no log line holding %q", parts)
		}
	}
}

func TestChannelEgressHoldsThePluginToItsHosts(t *testing.T) {
	for _, egress := range []string{"ada", "gate"} {
		t.Run(egress, func(t *testing.T) {
			f := newFixture(t)
			f.manifest()
			if egress == "gate" {
				f.gate(gatetest.Allow)
			}
			f.configure(map[string]any{"name": "echo", "path": f.proxyPlugin(), "egress": egress})
			lines := make(logLines, 256)
			f.startServer(func(ctx context.Context) error {
				return run(ctx, []string{"serve", "-config", f.config}, nil, io.Discard, lines)
			})
			r := f.proxyRun()
			if host, _, err := net.SplitHostPort(r.addr); err != nil || host != "127.0.0.1" {
				t.Fatalf("the plugin was given %q, want a proxy on loopback", r.proxy)
			}
			if found := r.line(t); !strings.HasPrefix(found, "found HTTP/1.1 403") {
				t.Fatalf("the plugin found %q at its proxy, want a refused tunnel", found)
			}
			lines.waitAll(t, `echo egress proxy refused "outside.example:443"`, `echo egress proxy refused "[redacted]"`)
			// The run's proxy ends with the plugin; the next run gets one of its own.
			if f.pid, _ = strconv.Atoi(r.line(t)); f.pid == 0 {
				t.Fatal("missing fake plugin PID")
			}
			f.kill()
			lines.wait(t, "restarting in")
			if listening(r.addr) {
				t.Fatal("the proxy of a run that ended still listens")
			}
			next := f.proxyRun()
			if next.addr == "" || next.addr == "none" {
				t.Fatalf("the restarted plugin was given %q", next.proxy)
			}
			f.stop()
			<-f.done
			if listening(next.addr) {
				t.Fatal("the plugin's proxy outlived serve")
			}
		})
	}
}

func TestChannelWithoutEgressGetsNoProxy(t *testing.T) {
	f := newFixture(t)
	f.manifest()
	f.configure(map[string]any{"name": "echo", "path": f.proxyPlugin()})
	f.start()
	if r := f.proxyRun(); r.proxy != "none" {
		t.Fatalf("the plugin was given %q, want no proxy", r.proxy)
	}
}

func TestChannelWhoseProxyEndsIsRestarted(t *testing.T) {
	f := newFixture(t)
	f.manifest()
	// The gate's proxy ends on its first refusal: the plugin's tunnel to its own secret.
	f.gate(gatetest.EgressEndsOnRefusal)
	f.configure(map[string]any{"name": "echo", "path": f.proxyPlugin(), "egress": "gate"})
	lines := make(logLines, 256)
	f.startServer(func(ctx context.Context) error {
		return run(ctx, []string{"serve", "-config", f.config}, nil, io.Discard, lines)
	})
	first := f.proxyRun()
	// The plugin is killed for it, well before the handshake would time out.
	first.conn.SetReadDeadline(time.Now().Add(10 * time.Second))
	for first.lines.Scan() {
	}
	if err := first.lines.Err(); err != nil {
		if e, ok := err.(net.Error); ok && e.Timeout() {
			t.Fatal("the plugin outlived its proxy")
		}
	}
	secret := f.listener.Addr().String()
	ended := false
	for timeout := time.After(eventWait); ; {
		var line string
		select {
		case line = <-lines:
		case <-timeout:
			t.Fatal("no restart after the proxy ended")
		}
		if strings.Contains(line, secret) {
			t.Fatalf("a status line repeats the plugin's secret: %q", line)
		}
		ended = ended || strings.Contains(line, "the gate's egress proxy ended") && strings.Contains(line, "[redacted]")
		if strings.Contains(line, "restarting in") {
			break
		}
	}
	if !ended {
		t.Fatal("no status said the proxy ended and what it refused")
	}
	if listening(first.addr) {
		t.Fatal("the proxy that ended still listens")
	}
	if next := f.proxyRun(); next.addr == "none" || next.addr == first.addr {
		t.Fatalf("the restarted plugin was given %q after %q", next.proxy, first.proxy)
	}
}

func TestChannelEgressFailsClosed(t *testing.T) {
	const hosts = `{"name":"echo","secret_env":"ADA_FAKE_SERVICE","hosts":["chat.example"]}`
	missing := "missing" + filepath.Ext(os.Args[0])
	for name, c := range map[string]struct {
		manifest string
		gate     string // "" for none set, "missing" for one that is not there, else its egress mode
		channel  map[string]any
		want     string
	}{
		"unknown egress":      {hosts, "", map[string]any{"egress": "direct"}, "egress must be"},
		"gate not there":      {hosts, "missing", map[string]any{"egress": "gate"}, "exec.path"},
		"gate without egress": {hosts, gatetest.OldEgress, map[string]any{"egress": "gate"}, `unknown command "egress"`},
		"gate elsewhere":      {hosts, gatetest.EgressElsewhere, map[string]any{"egress": "gate"}, "192.0.2.1:3128"},
		"plugin not there":    {hosts, gatetest.Allow, map[string]any{"egress": "gate", "path": missing}, "start channel plugin"},
		"no hosts": {`{"name":"echo","secret_env":"ADA_FAKE_SERVICE"}`, "",
			map[string]any{"egress": "ada"}, "lists none"},
		"proxy as the secret": {`{"name":"echo","secret_env":"ADA_CHANNEL_PROXY","hosts":["chat.example"]}`, "",
			map[string]any{}, "ADA_CHANNEL_PROXY"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			if err := os.WriteFile(filepath.Join(f.dir, "channel.json"), []byte(c.manifest), 0600); err != nil {
				t.Fatal(err)
			}
			var gate *execgate.Gate
			switch c.gate {
			case "":
			case "missing":
				f.setting("exec", map[string]string{"path": filepath.Join(t.TempDir(), missing)})
			default:
				gate = f.gate(c.gate)
			}
			c.channel["name"] = "echo"
			if path, ok := c.channel["path"].(string); ok {
				c.channel["path"] = filepath.Join(f.dir, path)
			}
			f.configure(c.channel)
			// A plugin that started anyway would keep serve running: the deadline ends it.
			ctx, cancel := context.WithTimeout(t.Context(), startWait)
			defer cancel()
			err := run(ctx, []string{"serve", "-config", f.config}, strings.NewReader(""), io.Discard, io.Discard)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("serve gave %v, want an error naming %q", err, c.want)
			}
			if gate == nil {
				return
			}
			for _, addr := range gatetest.EgressAddrs(t, gate) {
				if listening(addr) {
					t.Fatalf("the gate's proxy at %s outlived the failed start", addr)
				}
			}
		})
	}
}

func TestChannelsListsEgress(t *testing.T) {
	f := newFixture(t)
	f.manifest()
	f.configure(map[string]any{"name": "echo", "egress": "ada"})
	if got, err := f.cli("channels"); err != nil || !strings.Contains(got, `egress="ada"`) {
		t.Fatalf("channels gave %q, %v", got, err)
	}
}
