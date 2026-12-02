package data

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
)

// Outbound requests to addresses a client or an operator names (an OIDC
// issuer, an audio import link) dial through safePublicDialContext, so that
// none of them reaches the gateway's own network.

var (
	cgnatPrefix     = netip.MustParsePrefix("100.64.0.0/10")
	benchmarkPrefix = netip.MustParsePrefix("198.18.0.0/15")
)

// errBlockedAddress is returned (wrapped) when a target is not public.
var errBlockedAddress = errors.New("target address is not public")

// safePublicDialContext resolves host and refuses any non-public IP address
// (loopback, RFC 1918/ULA private, link-local including cloud metadata
// 169.254.169.254, CGNAT, multicast, unspecified) before connecting to the
// validated IP directly (preventing DNS rebinding). Every connection of a
// transport using it is checked, redirects included; such a transport must
// not use a proxy, or only the proxy's address would be checked.
func safePublicDialContext(dialer *net.Dialer) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid dial address: %w", err)
		}
		if ip, err := netip.ParseAddr(host); err == nil {
			if isBlockedSSRFIP(ip) {
				return nil, fmt.Errorf("%w: blocked target IP %s", errBlockedAddress, ip.Unmap())
			}
			return dialer.DialContext(ctx, network, net.JoinHostPort(ip.Unmap().String(), port))
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		if len(ips) == 0 {
			return nil, fmt.Errorf("host %q resolved to no addresses", host)
		}
		var allowed []netip.Addr
		for _, ipAddr := range ips {
			addr, ok := netip.AddrFromSlice(ipAddr.IP)
			if !ok {
				continue
			}
			addr = addr.Unmap()
			if isBlockedSSRFIP(addr) {
				return nil, fmt.Errorf("%w: host %q resolved to blocked IP %s", errBlockedAddress, host, addr)
			}
			allowed = append(allowed, addr)
		}
		if len(allowed) == 0 {
			return nil, fmt.Errorf("host %q resolved to no usable addresses", host)
		}
		var lastErr error
		for _, ip := range allowed {
			conn, err := dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, lastErr
	}
}

func isBlockedSSRFIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() ||
		addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsInterfaceLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() {
		return true
	}
	if cgnatPrefix.Contains(addr) || benchmarkPrefix.Contains(addr) {
		return true
	}
	return false
}
