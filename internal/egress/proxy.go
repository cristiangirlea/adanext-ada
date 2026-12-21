package egress

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// Port is the only port the proxy opens tunnels to: work reaches its hosts over TLS.
const Port = "443"

// ReadyLine starts the line the proxy prints once it listens.
const ReadyLine = "egress proxy ready on "

// Proxy opens tunnels (HTTP CONNECT) to port 443 of the listed hosts, and only to the public
// addresses their names resolve to, so a listed name cannot lead into the host's own networks.
type Proxy struct {
	Hosts []string
	// Log gets one line for each tunnel opened or refused.
	Log     io.Writer
	Resolve func(ctx context.Context, host string) ([]netip.Addr, error)
	Dial    func(ctx context.Context, network, address string) (net.Conn, error)
	// Public is replaced in tests, whose servers have only loopback addresses.
	Public func(netip.Addr) bool

	logMu sync.Mutex
}

// Limits for one client: what it may send before its request is read, and how long it has.
const (
	requestLimit = 16 << 10
	// targetLimit is how much of a refused target a log line repeats: a host name is at most 253.
	targetLimit = 260
	requestTime = 15 * time.Second
	dialTime    = 10 * time.Second
	clientLimit = 64
)

// blocked are address ranges that are global unicast by the book but lead somewhere private,
// embed another address, or are reserved.
var blocked = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("::ffff:0:0:0/96"),
	netip.MustParsePrefix("100::/64"),
	netip.MustParsePrefix("fec0::/10"),
}

// IsPublic reports whether a is an address on the internet rather than on a private network,
// the host itself or a reserved range.
func IsPublic(a netip.Addr) bool {
	a = a.Unmap()
	if !a.IsGlobalUnicast() || a.IsPrivate() {
		return false
	}
	for _, p := range blocked {
		if p.Contains(a) {
			return false
		}
	}
	return true
}

func (p *Proxy) logf(format string, args ...any) {
	if p.Log == nil {
		return
	}
	p.logMu.Lock()
	defer p.logMu.Unlock()
	fmt.Fprintf(p.Log, format+"\n", args...)
}

// Serve answers clients on l until ctx ends or l fails.
func (p *Proxy) Serve(ctx context.Context, l net.Listener) error {
	stop := context.AfterFunc(ctx, func() { l.Close() })
	defer stop()
	slots := make(chan struct{}, clientLimit)
	var wg sync.WaitGroup
	defer wg.Wait()
	var pause time.Duration
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, net.ErrClosed) {
				return err
			}
			// Out of file handles, say: the work keeps its way out once some are free again.
			pause = min(max(2*pause, 5*time.Millisecond), time.Second)
			select {
			case <-time.After(pause):
			case <-ctx.Done():
				return nil
			}
			continue
		}
		pause = 0
		select {
		case slots <- struct{}{}:
		default:
			// Too many at once: this one is turned away rather than queued.
			c.Close()
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			p.handle(ctx, c)
		}()
	}
}

func (p *Proxy) handle(ctx context.Context, c net.Conn) {
	defer c.Close()
	// A proxy told to stop ends its tunnels too, rather than wait for each side to close.
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()
	c.SetDeadline(time.Now().Add(requestTime))
	br := bufio.NewReader(&io.LimitedReader{R: c, N: requestLimit})
	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	target := req.Host
	refuse := func(code int, why string) {
		shown := target
		if len(shown) > targetLimit {
			shown = shown[:targetLimit] + "..."
		}
		p.logf("refused %q: %s", shown, why)
		fmt.Fprintf(c, "HTTP/1.1 %d %s\r\nContent-Length: 0\r\nConnection: close\r\n\r\n", code, http.StatusText(code))
	}
	if req.Method != http.MethodConnect {
		refuse(http.StatusMethodNotAllowed, "only tunnels (CONNECT) to port 443 are let through")
		return
	}
	host, port, err := net.SplitHostPort(target)
	switch {
	case err != nil:
		refuse(http.StatusBadRequest, "not a host and port")
		return
	case port != Port:
		refuse(http.StatusForbidden, "only port 443 is let through")
		return
	case !Allowed(p.Hosts, host):
		refuse(http.StatusForbidden, "the job does not list this host")
		return
	}
	resolve, dial, public := p.Resolve, p.Dial, p.Public
	if resolve == nil {
		resolve = func(ctx context.Context, host string) ([]netip.Addr, error) {
			return net.DefaultResolver.LookupNetIP(ctx, "ip", host)
		}
	}
	if dial == nil {
		dial = (&net.Dialer{}).DialContext
	}
	if public == nil {
		public = IsPublic
	}
	dialCtx, cancel := context.WithTimeout(ctx, dialTime)
	defer cancel()
	addrs, err := resolve(dialCtx, host)
	if err != nil {
		refuse(http.StatusBadGateway, "the name does not resolve")
		return
	}
	var up net.Conn
	var tried bool
	for _, a := range addrs {
		if !public(a) {
			continue
		}
		tried = true
		// The address checked is the address dialled: no second lookup can change it.
		if up, err = dial(dialCtx, "tcp", netip.AddrPortFrom(a.Unmap(), 443).String()); err == nil {
			break
		}
	}
	if !tried {
		refuse(http.StatusForbidden, "the name resolves to no public address")
		return
	}
	if up == nil {
		refuse(http.StatusBadGateway, "no address of it answers")
		return
	}
	defer up.Close()
	stopUp := context.AfterFunc(ctx, func() { up.Close() })
	defer stopUp()
	c.SetDeadline(time.Time{})
	if _, err := io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	p.logf("tunnel to %q", target)
	// What the client sent right after its request, such as the start of its TLS handshake.
	if n := br.Buffered(); n > 0 {
		early, _ := br.Peek(n)
		if _, err := up.Write(early); err != nil {
			return
		}
	}
	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		io.Copy(dst, src)
		if tc, ok := dst.(interface{ CloseWrite() error }); ok {
			tc.CloseWrite()
		} else {
			dst.Close()
		}
		done <- struct{}{}
	}
	go pipe(up, c)
	go pipe(c, up)
	// Each side may end its half first; the tunnel lasts until both have.
	<-done
	<-done
}

// Main runs the proxy as the command `ada egress-proxy -listen ADDR -host HOST...` until ctx ends.
func Main(ctx context.Context, args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("egress-proxy", flag.ContinueOnError)
	flags.SetOutput(stderr)
	listen := flags.String("listen", "127.0.0.1:3128", "address to listen on")
	var hosts []string
	flags.Func("host", "a host the work may reach (repeat)", func(h string) error {
		if err := Check(h); err != nil {
			return err
		}
		hosts = append(hosts, h)
		return nil
	})
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 || len(hosts) == 0 {
		return errors.New("usage: egress-proxy -listen ADDR -host HOST [-host HOST...]")
	}
	l, err := net.Listen("tcp", *listen)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintln(stdout, ReadyLine+l.Addr().String()+" for "+strings.Join(hosts, " ")); err != nil {
		l.Close()
		return err
	}
	return (&Proxy{Hosts: hosts, Log: stderr}).Serve(ctx, l)
}
