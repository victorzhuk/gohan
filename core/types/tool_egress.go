package types

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// RequiresEgress reports whether a tool reaches the network and therefore must
// carry an EgressPolicy. Build derives it from registration (WithExfil, an
// HTTP executor, a shipped HTTP tool); the flag cannot be read off ToolSpec
// alone, so Build passes it in.
func RequiresEgress(spec ToolSpec, network bool) bool {
	return network
}

// CheckEgress refuses a network tool without an EgressPolicy.
func CheckEgress(spec ToolSpec, network bool) error {
	if network && spec.Egress == nil {
		return fmt.Errorf("tool %s: %w", spec.Name, ErrEgressPolicyRequired)
	}
	return nil
}

// DeriveExfil derives Capabilities.Exfil from the egress policy: any Allow
// entry outside the private ranges makes the tool exfil-capable. Without a
// policy the author's declaration stands.
func DeriveExfil(spec ToolSpec) bool {
	if spec.Egress == nil {
		return spec.Capabilities.Exfil
	}
	for _, entry := range spec.Egress.Allow {
		if !privateEntry(entry, spec.Egress.PrivateRanges) {
			return true
		}
	}
	return false
}

// DeniedAddress reports whether ip falls in a range the connection policy
// denies: link-local always, and under DenyPrivate also the CGNAT range
// 100.64.0.0/10 plus private, loopback, unspecified and multicast space,
// the deprecated IPv4-compatible form ::a.b.c.d when the embedded IPv4
// address falls in one of those classes, and the deprecated site-local
// range fec0::/10. AllowPrivate clears every restriction except
// link-local. std/egress and the sandbox adapters apply it so every layer
// enforces the same ranges.
func DeniedAddress(ip net.IP, ranges PrivateRanges) bool {
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return true
	}
	if ranges == AllowPrivate {
		return false
	}
	if isIPv4Compatible(ip) {
		ip = ip[12:16]
	}
	if len(ip) == 16 && ip[0] == 0xfe && ip[1]&0xc0 == 0xc0 {
		return true
	}
	if b := ip.To4(); b != nil && b[0] == 100 && b[1] >= 64 && b[1] <= 127 {
		return true
	}
	return ip.IsPrivate() || ip.IsLoopback() || ip.IsUnspecified() || ip.IsMulticast()
}

// isIPv4Compatible reports whether ip is 16 bytes whose first 12 bytes are
// zero without being one of the two assigned such addresses, the
// unspecified :: and the loopback ::1, which keep their IPv6 classes.
func isIPv4Compatible(ip net.IP) bool {
	if len(ip) != 16 || ip.IsLoopback() || ip.IsUnspecified() {
		return false
	}
	for _, b := range ip[:12] {
		if b != 0 {
			return false
		}
	}
	return true
}

// privateEntry reports whether an Allow entry stays inside the private
// address space: a private IP literal, or a host glob the author opened up to
// by AllowPrivate (a glob cannot be pinned to public infrastructure).
func privateEntry(entry string, pr PrivateRanges) bool {
	host := entry
	if ap, err := netip.ParseAddrPort(entry); err == nil {
		host = ap.Addr().String()
	} else if h, _, err := splitHostPort(entry); err == nil {
		host = h
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return privateAddr(addr)
	}
	if strings.ContainsAny(host, "*?") {
		return pr == AllowPrivate
	}
	return false
}

func splitHostPort(entry string) (string, string, error) {
	if ap, err := netip.ParseAddrPort(entry); err == nil {
		return ap.Addr().String(), strconv.FormatUint(uint64(ap.Port()), 10), nil
	}
	host, port, ok := strings.Cut(entry, ":")
	if !ok || !validPort(port) {
		return "", "", errors.New("not host:port")
	}
	return host, port, nil
}

func validPort(port string) bool {
	if port == "" {
		return false
	}
	for _, r := range port {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func privateAddr(addr netip.Addr) bool {
	for _, prefix := range privatePrefixes(addr) {
		if prefix.Contains(addr.Unmap()) {
			return true
		}
	}
	return false
}

func privatePrefixes(addr netip.Addr) []netip.Prefix {
	if addr.Is4() || addr.Is4In6() {
		return []netip.Prefix{
			netip.MustParsePrefix("10.0.0.0/8"),
			netip.MustParsePrefix("172.16.0.0/12"),
			netip.MustParsePrefix("192.168.0.0/16"),
			netip.MustParsePrefix("127.0.0.0/8"),
			netip.MustParsePrefix("169.254.0.0/16"),
			netip.MustParsePrefix("100.64.0.0/10"),
		}
	}
	return []netip.Prefix{
		netip.MustParsePrefix("fc00::/7"),
		netip.MustParsePrefix("fe80::/10"),
		netip.MustParsePrefix("::1/128"),
	}
}
