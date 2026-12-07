// Package egress decides which hosts isolated work may reach and serves the proxy that holds it
// to them: an exact name, or *.domain for exactly one label before the domain.
package egress

import (
	"fmt"
	"net/netip"
	"regexp"
	"strings"
)

var label = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?$`)

// Check refuses a listed host that is not a name, or *. followed by a domain of at least two labels.
func Check(host string) error {
	name, wild := strings.CutPrefix(host, "*.")
	if name == "" || len(name) > 253 {
		return fmt.Errorf("host %q is not a host name", host)
	}
	if _, err := netip.ParseAddr(name); err == nil {
		return fmt.Errorf("host %q is an address; list host names", host)
	}
	labels := strings.Split(name, ".")
	for _, l := range labels {
		if !label.MatchString(l) {
			return fmt.Errorf("host %q is not a host name", host)
		}
	}
	// *.com would let in every name under a top-level domain.
	if wild && len(labels) < 2 {
		return fmt.Errorf("host %q needs a domain of at least two labels after *.", host)
	}
	return nil
}

// Allowed reports whether host matches an entry of list; list is assumed checked.
func Allowed(list []string, host string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" || Check(host) != nil || strings.HasPrefix(host, "*.") {
		return false
	}
	for _, entry := range list {
		entry = strings.ToLower(entry)
		domain, wild := strings.CutPrefix(entry, "*.")
		if !wild {
			if host == entry {
				return true
			}
			continue
		}
		first, rest, ok := strings.Cut(host, ".")
		if ok && rest == domain && label.MatchString(first) {
			return true
		}
	}
	return false
}
