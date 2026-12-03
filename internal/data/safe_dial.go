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
	// Non-public IPv4 special-purpose ranges (IANA IPv4 Special-Purpose Address Registry).
	blockedIPv4Prefixes = []netip.Prefix{
		netip.MustParsePrefix("0.0.0.0/8"),       // "This network" (RFC 1122)
		netip.MustParsePrefix("10.0.0.0/8"),      // Private-Use (RFC 1918)
		netip.MustParsePrefix("100.64.0.0/10"),   // Shared Address Space / CGNAT (RFC 6598)
		netip.MustParsePrefix("127.0.0.0/8"),     // Loopback (RFC 1122)
		netip.MustParsePrefix("169.254.0.0/16"),  // Link-Local / Cloud Metadata (RFC 3927)
		netip.MustParsePrefix("172.16.0.0/12"),   // Private-Use (RFC 1918)
		netip.MustParsePrefix("192.0.0.0/24"),    // IETF Protocol Assignments (RFC 6890)
		netip.MustParsePrefix("192.0.2.0/24"),    // Documentation TEST-NET-1 (RFC 5737)
		netip.MustParsePrefix("192.88.99.0/24"),  // 6to4 Relay Anycast (RFC 7526)
		netip.MustParsePrefix("192.168.0.0/16"),  // Private-Use (RFC 1918)
		netip.MustParsePrefix("198.18.0.0/15"),   // Benchmarking (RFC 2544)
		netip.MustParsePrefix("198.51.100.0/24"), // Documentation TEST-NET-2 (RFC 5737)
		netip.MustParsePrefix("203.0.113.0/24"),  // Documentation TEST-NET-3 (RFC 5737)
		netip.MustParsePrefix("224.0.0.0/4"),     // Multicast (RFC 5771)
		netip.MustParsePrefix("240.0.0.0/4"),     // Reserved / Future Use + Broadcast 255.255.255.255 (RFC 1112)
	}

	// Only global unicast IPv6 (2000::/3) is potentially public; everything
	// outside it (::/128, ::1, NAT64 64:ff9b::/96 & 64:ff9b:1::/48, 100::/64
	// discard, fc00::/7 ULA, fe80::/10 link-local, ff00::/8 multicast, etc.)
	// is rejected by default.
	ipv6GlobalUnicastPrefix = netip.MustParsePrefix("2000::/3")

	// Special-purpose / tunneling sub-ranges inside 2000::/3 that must never
	// be dialled (including 6to4 and Teredo which embed IPv4 addresses).
	blockedIPv6GlobalSubPrefixes = []netip.Prefix{
		netip.MustParsePrefix("2001::/32"),     // Teredo (RFC 4380)
		netip.MustParsePrefix("2001:2::/48"),   // Benchmarking (RFC 5180)
		netip.MustParsePrefix("2001:10::/28"),  // ORCHID (RFC 4843)
		netip.MustParsePrefix("2001:20::/28"),  // ORCHIDv2 (RFC 7343)
		netip.MustParsePrefix("2001:db8::/32"), // Documentation (RFC 3849)
		netip.MustParsePrefix("2002::/16"),     // 6to4 (RFC 3056)
		netip.MustParsePrefix("3fff::/20"),     // Documentation (RFC 9637)
	}
)

// errBlockedAddress is returned (wrapped) when a target is not public.
var errBlockedAddress = errors.New("target address is not public")

// safePublicDialContext resolves host and refuses any non-public IP address
// (anything outside globally routable unicast space: loopback, RFC 1918/ULA
// private, link-local including cloud metadata 169.254.169.254, CGNAT, NAT64,
// 6to4, Teredo, reserved/documentation/multicast/unspecified) before connecting
// to the validated IP directly (preventing DNS rebinding). Every connection of
// a transport using it is checked, redirects included; such a transport must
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

// isBlockedSSRFIP enforces an allowlist of globally routable unicast IPv4 and
// IPv6 addresses, unmapping IPv4-mapped IPv6 first.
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
	if addr.Is4() {
		for _, p := range blockedIPv4Prefixes {
			if p.Contains(addr) {
				return true
			}
		}
		return false
	}
	if !ipv6GlobalUnicastPrefix.Contains(addr) {
		return true
	}
	for _, p := range blockedIPv6GlobalSubPrefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}
