// Package clientip finds a request's real client address behind reverse
// proxies, without trusting headers a client could forge.
package clientip

import (
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// Resolver knows which peers are trusted proxies.
type Resolver struct {
	trusted []netip.Prefix
}

// New parses trusted proxies: IPs or CIDRs, entries may be comma-separated
// lists. None trusted means X-Forwarded-For is ignored.
func New(entries []string) (*Resolver, error) {
	r := &Resolver{}
	for _, entry := range entries {
		for _, s := range strings.Split(entry, ",") {
			s = strings.TrimSpace(s)
			if s == "" {
				continue
			}
			if !strings.Contains(s, "/") {
				addr, err := netip.ParseAddr(s)
				if err != nil {
					return nil, fmt.Errorf("trusted proxy %q: %w", s, err)
				}
				s = netip.PrefixFrom(addr, addr.BitLen()).String()
			}
			p, err := netip.ParsePrefix(s)
			if err != nil {
				return nil, fmt.Errorf("trusted proxy %q: %w", s, err)
			}
			r.trusted = append(r.trusted, p.Masked())
		}
	}
	return r, nil
}

// IP returns the client address of req. The direct peer is the client
// unless it is a trusted proxy; then X-Forwarded-For is read from the right
// (the hop nearest to us) and the first address that is not a trusted proxy
// is the client. Entries left of that are client-supplied and ignored.
func (r *Resolver) IP(req *http.Request) string {
	peer := remoteIP(req.RemoteAddr)
	if !r.isTrusted(peer) {
		return peer
	}
	hops := forwardedFor(req.Header.Values("X-Forwarded-For"))
	for i := len(hops) - 1; i >= 0; i-- {
		addr, err := netip.ParseAddr(hops[i])
		if err != nil {
			// A malformed hop: stop rather than trust what lies beyond it.
			return peer
		}
		ip := addr.Unmap().String()
		if !r.isTrusted(ip) {
			return ip
		}
	}
	// Every hop is a trusted proxy (or there is no header): the leftmost
	// one is as close to the client as we can tell.
	if len(hops) > 0 {
		if addr, err := netip.ParseAddr(hops[0]); err == nil {
			return addr.Unmap().String()
		}
	}
	return peer
}

// IsTrustedPeer reports whether remoteAddr belongs to one of the configured
// trusted proxies.
func (r *Resolver) IsTrustedPeer(remoteAddr string) bool {
	if r == nil {
		return false
	}
	return r.isTrusted(remoteIP(remoteAddr))
}

func (r *Resolver) isTrusted(ip string) bool {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, p := range r.trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func remoteIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		host = remoteAddr
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return addr.Unmap().String()
	}
	return host
}

// forwardedFor flattens every X-Forwarded-For header, in order.
func forwardedFor(values []string) []string {
	var hops []string
	for _, v := range values {
		for _, h := range strings.Split(v, ",") {
			if h = strings.TrimSpace(h); h != "" {
				hops = append(hops, h)
			}
		}
	}
	return hops
}

// RateLimitKey normalizes an IP address for rate-limit bucketing. IPv4
// addresses are keyed as-is; IPv6 addresses are bucketed to their /64 prefix
// so a client cannot rotate host bits within one allocation to bypass limits.
func RateLimitKey(ip string) string {
	ip = strings.TrimSpace(ip)
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	addr = addr.Unmap()
	if addr.Is6() {
		return netip.PrefixFrom(addr, 64).Masked().String()
	}
	return addr.String()
}
