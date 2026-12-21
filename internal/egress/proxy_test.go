package egress

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// startProxy serves p on loopback. upstream is a loopback echo server standing in for the host's
// port 443: every dial goes there, and every name resolves to the addresses in names.
func startProxy(t *testing.T, hosts []string, names map[string][]string) (addr string, log *syncBuffer, dialled *[]string) {
	t.Helper()
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { upstream.Close() })
	go func() {
		for {
			c, err := upstream.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	log = &syncBuffer{}
	var mu sync.Mutex
	dialled = new([]string)
	p := &Proxy{Hosts: hosts, Log: log,
		Resolve: func(_ context.Context, host string) ([]netip.Addr, error) {
			var out []netip.Addr
			for _, a := range names[host] {
				out = append(out, netip.MustParseAddr(a))
			}
			if out == nil {
				return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
			}
			return out, nil
		},
		Dial: func(ctx context.Context, network, address string) (net.Conn, error) {
			mu.Lock()
			*dialled = append(*dialled, address)
			mu.Unlock()
			return (&net.Dialer{}).DialContext(ctx, network, upstream.Addr().String())
		},
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- p.Serve(ctx, l) }()
	t.Cleanup(func() {
		cancel()
		if err := <-served; err != nil {
			t.Errorf("Serve = %v", err)
		}
	})
	return l.Addr().String(), log, dialled
}

func connect(t *testing.T, proxy, request string) (*http.Response, net.Conn, *bufio.Reader) {
	t.Helper()
	c, err := net.Dial("tcp", proxy)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(c, request); err != nil {
		t.Fatal(err)
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("no answer to %q: %v", request, err)
	}
	return resp, c, br
}

func TestProxyTunnelsToAListedHost(t *testing.T) {
	addr, log, dialled := startProxy(t, []string{"api.example.com", "*.example.net"}, map[string][]string{
		"api.example.com":    {"10.0.0.1", "8.8.8.8"},
		"eu.example.net":     {"2001:4860:4860::8888"},
		"inside.example.com": {"10.0.0.1"},
	})
	// The client's handshake may follow its request at once: it must reach the host too.
	resp, c, br := connect(t, addr, "CONNECT api.example.com:443 HTTP/1.1\r\nHost: api.example.com:443\r\n\r\nhello")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	got := make([]byte, 5)
	if _, err := io.ReadFull(br, got); err != nil || string(got) != "hello" {
		t.Fatalf("echo %q, %v", got, err)
	}
	if _, err := io.WriteString(c, " again"); err != nil {
		t.Fatal(err)
	}
	got = make([]byte, 6)
	if _, err := io.ReadFull(br, got); err != nil || string(got) != " again" {
		t.Fatalf("echo %q, %v", got, err)
	}
	if resp, _, _ := connect(t, addr, "CONNECT eu.example.net:443 HTTP/1.1\r\nHost: eu.example.net:443\r\n\r\n"); resp.StatusCode != http.StatusOK {
		t.Fatalf("one label under *.example.net: status %d", resp.StatusCode)
	}
	// Only the public address is dialled, and by the address the name gave.
	want := []string{"8.8.8.8:443", "[2001:4860:4860::8888]:443"}
	if strings.Join(*dialled, " ") != strings.Join(want, " ") {
		t.Fatalf("dialled %q, want %q", *dialled, want)
	}
	if !strings.Contains(log.String(), `tunnel to "api.example.com:443"`) {
		t.Fatalf("log %q", log.String())
	}
}

func TestProxyRefuses(t *testing.T) {
	addr, log, dialled := startProxy(t, []string{"api.example.com", "*.example.net", "inside.example.com", "gone.example.com"}, map[string][]string{
		"api.example.com":    {"8.8.8.8"},
		"a.b.example.net":    {"8.8.8.8"},
		"inside.example.com": {"10.0.0.1", "127.0.0.1", "169.254.169.254", "::1", "fd00::1", "100.64.0.1", "::ffff:10.0.0.1", "64:ff9b::a00:1"},
	})
	for request, want := range map[string]int{
		"CONNECT other.example.com:443 HTTP/1.1\r\nHost: other.example.com:443\r\n\r\n":   http.StatusForbidden,
		"CONNECT a.b.example.net:443 HTTP/1.1\r\nHost: a.b.example.net:443\r\n\r\n":       http.StatusForbidden,
		"CONNECT api.example.com:22 HTTP/1.1\r\nHost: api.example.com:22\r\n\r\n":         http.StatusForbidden,
		"CONNECT 8.8.8.8:443 HTTP/1.1\r\nHost: 8.8.8.8:443\r\n\r\n":                       http.StatusForbidden,
		"CONNECT inside.example.com:443 HTTP/1.1\r\nHost: inside.example.com:443\r\n\r\n": http.StatusForbidden,
		"CONNECT gone.example.com:443 HTTP/1.1\r\nHost: gone.example.com:443\r\n\r\n":     http.StatusBadGateway,
		"GET http://api.example.com/ HTTP/1.1\r\nHost: api.example.com\r\n\r\n":           http.StatusMethodNotAllowed,
		"CONNECT api.example.com HTTP/1.1\r\nHost: api.example.com\r\n\r\n":               http.StatusBadRequest,
	} {
		if resp, _, _ := connect(t, addr, request); resp.StatusCode != want {
			t.Errorf("%q: status %d, want %d", request, resp.StatusCode, want)
		}
	}
	if len(*dialled) != 0 {
		t.Fatalf("dialled %q for refused requests", *dialled)
	}
	for _, line := range []string{`refused "other.example.com:443": the job does not list this host`, `refused "inside.example.com:443": the name resolves to no public address`} {
		if !strings.Contains(log.String(), line) {
			t.Errorf("log %q lacks %q", log.String(), line)
		}
	}
}

func TestProxyStopsReadingAnEndlessRequest(t *testing.T) {
	addr, _, _ := startProxy(t, []string{"api.example.com"}, nil)
	c, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	// The proxy closes the connection once the limit is read; the write then fails or the read ends.
	io.WriteString(c, "CONNECT api.example.com:443 HTTP/1.1\r\nX: "+strings.Repeat("a", 2*requestLimit))
	if _, err := io.ReadAll(c); err != nil && !strings.Contains(err.Error(), "reset") && !strings.Contains(err.Error(), "forcibly closed") {
		t.Fatalf("read after an endless request: %v", err)
	}
}

func TestIsPublic(t *testing.T) {
	for addr, want := range map[string]bool{
		"8.8.8.8": true, "2001:4860:4860::8888": true, "1.1.1.1": true,
		"10.1.2.3": false, "172.17.0.1": false, "192.168.1.1": false, "127.0.0.1": false, "0.0.0.0": false,
		"169.254.169.254": false, "100.64.0.1": false, "224.0.0.1": false, "255.255.255.255": false,
		"198.18.0.1": false, "192.0.2.1": false, "::1": false, "fe80::1": false, "fd00::1": false, "::": false,
		"::ffff:10.0.0.1": false, "::ffff:8.8.8.8": true, "64:ff9b::a00:1": false, "2002:a00:1::": false, "2001:db8::1": false,
		"192.88.99.1": false, "::8.8.8.8": false, "::ffff:0:808:808": false, "100::1": false, "fec0::1": false,
	} {
		if got := IsPublic(netip.MustParseAddr(addr)); got != want {
			t.Errorf("IsPublic(%s) = %t, want %t", addr, got, want)
		}
	}
}

func TestMain_(t *testing.T) {
	for _, args := range [][]string{nil, {"-host", "*.com"}, {"-host", "api.example.com", "extra"}, {"-listen", "127.0.0.1:0"}} {
		if err := Main(context.Background(), args, io.Discard, io.Discard); err == nil {
			t.Errorf("Main(%q) started", args)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	var out syncBuffer
	done := make(chan error, 1)
	go func() {
		done <- Main(ctx, []string{"-listen", "127.0.0.1:0", "-host", "api.example.com"}, &out, io.Discard)
	}()
	for deadline := time.Now().Add(10 * time.Second); !strings.HasPrefix(out.String(), ReadyLine); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no ready line: %q", out.String())
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// status sends request and returns the answer's status, or 0 when the proxy closes without one.
func status(t *testing.T, proxy, request string) int {
	t.Helper()
	c, err := net.Dial("tcp", proxy)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.WriteString(c, request); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(bufio.NewReader(c), nil)
	if err != nil {
		return 0
	}
	return resp.StatusCode
}

func TestProxyTargetForms(t *testing.T) {
	addr, _, dialled := startProxy(t, []string{"api.example.com"}, map[string][]string{
		"api.example.com":  {"8.8.8.8"},
		"API.Example.COM.": {"8.8.8.8"},
	})
	// Spellings of a listed host: the name is matched as DNS does, and userinfo names no other host.
	for _, request := range []string{
		"CONNECT API.Example.COM.:443 HTTP/1.1\r\nHost: API.Example.COM.:443\r\n\r\n",
		"CONNECT user@api.example.com:443 HTTP/1.1\r\nHost: api.example.com:443\r\n\r\n",
	} {
		if got := status(t, addr, request); got != http.StatusOK {
			t.Errorf("%q: status %d", request, got)
		}
	}
	*dialled = nil
	// Spellings that could lead elsewhere are refused, or not answered at all, and nothing is dialled.
	for _, request := range []string{
		"CONNECT [::1]:443 HTTP/1.1\r\nHost: [::1]:443\r\n\r\n",
		"CONNECT api.example.com:443:443 HTTP/1.1\r\nHost: api.example.com:443\r\n\r\n",
		"CONNECT api%2eexample.com:443 HTTP/1.1\r\nHost: api.example.com:443\r\n\r\n",
		"CONNECT other.example.com:443 HTTP/1.1\r\nHost: api.example.com:443\r\n\r\n",
		"CONNECT api.example.com.evil.example:443 HTTP/1.1\r\nHost: api.example.com:443\r\n\r\n",
		"CONNECT api.example.com:0443 HTTP/1.1\r\nHost: api.example.com:0443\r\n\r\n",
	} {
		if got := status(t, addr, request); got == http.StatusOK {
			t.Errorf("%q: let through", request)
		}
	}
	if len(*dialled) != 0 {
		t.Fatalf("dialled %q", *dialled)
	}
}

func TestProxyCutsALongTargetInItsLog(t *testing.T) {
	addr, log, _ := startProxy(t, []string{"api.example.com"}, nil)
	long := strings.Repeat("a", 2000) + ".example.com:443"
	if got := status(t, addr, "CONNECT "+long+" HTTP/1.1\r\nHost: "+long+"\r\n\r\n"); got != http.StatusForbidden {
		t.Fatalf("status %d", got)
	}
	line := strings.TrimSpace(log.String())
	if !strings.HasPrefix(line, `refused "aaa`) || !strings.Contains(line, `..."`) || len(line) > targetLimit+100 {
		t.Fatalf("log line of %d bytes: %.120q", len(line), line)
	}
}

func TestProxyEndsItsTunnelsWhenStopped(t *testing.T) {
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	go func() {
		// The host holds the connection open and says nothing.
		if c, err := upstream.Accept(); err == nil {
			defer c.Close()
			io.Copy(io.Discard, c)
		}
	}()
	p := &Proxy{Hosts: []string{"api.example.com"},
		Resolve: func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
		},
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, upstream.Addr().String())
		},
	}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- p.Serve(ctx, l) }()
	resp, c, br := connect(t, l.Addr().String(), "CONNECT api.example.com:443 HTTP/1.1\r\nHost: api.example.com:443\r\n\r\n")
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	cancel()
	select {
	case err := <-served:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve waits for a tunnel nobody closes")
	}
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := br.ReadByte(); err == nil {
		t.Fatal("the tunnel is still open")
	} else if ne, ok := err.(net.Error); ok && ne.Timeout() {
		t.Fatal("the tunnel is still open")
	}
}

// flakyListener fails its first Accept calls the way a listener out of file handles does.
type flakyListener struct {
	net.Listener
	mu     sync.Mutex
	fails  int
	failed chan struct{}
}

func (l *flakyListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	if l.fails > 0 {
		l.fails--
		l.mu.Unlock()
		if l.failed != nil {
			l.failed <- struct{}{}
		}
		return nil, &net.OpError{Op: "accept", Net: "tcp", Err: errors.New("too many open files")}
	}
	l.mu.Unlock()
	return l.Listener.Accept()
}

func TestProxyKeepsServingAfterAcceptFails(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	l := &flakyListener{Listener: inner, fails: 3}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- (&Proxy{Hosts: []string{"api.example.com"}}).Serve(ctx, l) }()
	if got := status(t, inner.Addr().String(), "GET / HTTP/1.1\r\nHost: api.example.com\r\n\r\n"); got != http.StatusMethodNotAllowed {
		t.Fatalf("status %d after failed accepts", got)
	}
	cancel()
	if err := <-served; err != nil {
		t.Fatal(err)
	}
}

func TestProxyStopsWhileItWaitsAfterAcceptFails(t *testing.T) {
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer inner.Close()
	l := &flakyListener{Listener: inner, fails: 1 << 30, failed: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	served := make(chan error, 1)
	go func() { served <- (&Proxy{Hosts: []string{"api.example.com"}}).Serve(ctx, l) }()
	// The pause doubles from 5 ms: after the eighth failure the proxy waits 640 ms.
	for range 8 {
		<-l.failed
	}
	go func() {
		for range l.failed {
		}
	}()
	time.Sleep(20 * time.Millisecond)
	start := time.Now()
	cancel()
	select {
	case err := <-served:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Serve did not return when stopped")
	}
	if d := time.Since(start); d > 300*time.Millisecond {
		t.Fatalf("Serve waited out its pause (%s) before stopping", d)
	}
}
