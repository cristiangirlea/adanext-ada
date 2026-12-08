package isolation

import (
	"fmt"

	"github.com/cristiangirlea/adanext-ada/internal/egress"
	"github.com/cristiangirlea/adanext-ada/internal/execgate"
)

// Proxy is a proxy on a free loopback port that opens tunnels to port 443 of a program's hosts
// and nothing else. It holds the program only as far as the program uses it.
type Proxy struct {
	// Addr is where it listens, as host:port.
	Addr string
	l    *loopback
}

// StartProxy starts Ada's own proxy (EgressAda) or the gate's (EgressGate) for hosts. The gate's
// proxy runs as the user and writes its connection lines into the gate's own audit. refused gets
// a note for each connection the proxy refuses, as it refuses it.
func StartProxy(kind string, host execgate.Gate, without, hosts []string, refused func(note string)) (*Proxy, error) {
	if len(hosts) == 0 {
		return nil, fmt.Errorf("no hosts to hold the program to")
	}
	for _, h := range hosts {
		if err := egress.Check(h); err != nil {
			return nil, err
		}
	}
	const addr = "127.0.0.1:0"
	log := &tailLog{refused: refused}
	var l *loopback
	var err error
	const during = "while the program it served ran"
	switch kind {
	case EgressAda:
		l, err = adaLoopback(addr, hosts, log, during)
	case EgressGate:
		l, err = gateLocal(host, addr, "", without, hosts, log, during)
	default:
		return nil, fmt.Errorf("egress must be %s or %s", EgressAda, EgressGate)
	}
	if err != nil {
		return nil, err
	}
	return &Proxy{Addr: l.addr, l: l}, nil
}

// Ended closes when the proxy ends, whether asked to or not.
func (p *Proxy) Ended() <-chan struct{} {
	return p.l.ended
}

// Stop stops the proxy, closing its tunnels; an error says it had ended before.
func (p *Proxy) Stop() error {
	return p.l.stop()
}
