package e2b

import (
	"net"
	"net/netip"

	"github.com/victorzhuk/gohan/core/types"
)

// denyPrivateCIDRs lists the ranges types.DeniedAddress refuses under
// DenyPrivate. Link-local entries are also refused under AllowPrivate;
// the remaining entries are refused only under DenyPrivate.
var denyPrivateCIDRs = []string{
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"127.0.0.0/8",
	"169.254.0.0/16",
	"100.64.0.0/10",
	"fc00::/7",
	"fe80::/10",
	"::1/128",
	"0.0.0.0/8",
	"::/128",
	"fec0::/10",
	"::/96",
	"224.0.0.0/24",
	"ff02::/16",
}

// linkLocalCIDRs are refused under both DenyPrivate and AllowPrivate:
// link-local unicast and link-local multicast, plus their IPv4 forms.
var linkLocalCIDRs = []string{
	"169.254.0.0/16",
	"fe80::/10",
	"224.0.0.0/24",
	"ff02::/16",
}

// privateCIDRs are refused only under DenyPrivate and admitted under
// AllowPrivate, where they travel as allowOut.
var privateCIDRs = []string{
	"10.0.0.0/8",
	"172.16.0.0/12",
	"192.168.0.0/16",
	"127.0.0.0/8",
	"100.64.0.0/10",
	"fc00::/7",
	"::1/128",
}

// multicastCIDRs are refused only under DenyPrivate; AllowPrivate admits
// multicast addresses outside the link-local multicast ranges.
var multicastCIDRs = []string{"224.0.0.0/4", "ff00::/8"}

// DenyPrivate appends the multicast ranges because allow rules beat deny
// rules on the provider side and types.DeniedAddress refuses multicast there.
var denyPrivateAndMulticastCIDRs = append(append([]string(nil), denyPrivateCIDRs...), multicastCIDRs...)

func mustPrefixes(cidrs []string) []netip.Prefix {
	out := make([]netip.Prefix, len(cidrs))
	for i, s := range cidrs {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}

var (
	linkLocalUnicastIPv4 = netip.MustParsePrefix("169.254.0.0/16")
	unspecifiedIPv4Space = netip.MustParsePrefix("0.0.0.0/8")
	linkLocalPrefixSet   = mustPrefixes(linkLocalCIDRs)
	denyPrivatePrefixSet = effectiveDenyPrefixes(denyPrivateAndMulticastCIDRs)
)

// effectiveDenyPrefixes expands the deny list for comparison with allow
// entries. The deprecated IPv4-compatible form ::a.b.c.d is checked by
// types.DeniedAddress after mapping to a, b, c, d, so a blanket ::/96
// cannot be used directly: instead each IPv4 range the predicate refuses
// is added in its ::a.b.c.d form. The predicate admits link-local and
// unspecified IPv4 addresses in this form because it applies those checks
// before mapping, so those two IPv4 ranges are not expanded.
func effectiveDenyPrefixes(cidrs []string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs)*2)
	var compat []netip.Prefix
	for _, s := range cidrs {
		if s == "::/96" {
			continue
		}
		p := netip.MustParsePrefix(s)
		out = append(out, p)
		if !p.Addr().Is4() {
			continue
		}
		if p.Overlaps(linkLocalUnicastIPv4) || p.Overlaps(unspecifiedIPv4Space) {
			continue
		}
		compat = append(compat, compatPrefix(p))
	}
	return append(out, compat...)
}

func compatPrefix(p netip.Prefix) netip.Prefix {
	v4 := p.Addr().As4()
	var b [16]byte
	copy(b[12:], v4[:])
	return netip.PrefixFrom(netip.AddrFrom16(b), 96+p.Bits())
}

// networkForPolicy maps a sandbox policy onto the control-plane network
// fields. Allowed entries take precedence over denied ones on the
// provider side, so an entry inside the ranges the policy layer refuses
// is stripped and those ranges travel as denyOut: link-local under
// AllowPrivate, private plus multicast under DenyPrivate. Under
// AllowPrivate the non-link-local private ranges are also appended to
// allowOut. The provider omits an empty allowOut on the wire and then
// leaves egress open, so a stripped-to-empty allowlist sets
// allow_internet_access false while still sending denyOut. An empty allow
// denies all egress under every policy through the flag alone: without it
// the provider receives no deny signal at all.
func networkForPolicy(p types.SandboxPolicy) networkConfig {
	if len(p.Egress.Allow) == 0 {
		return networkConfig{AllowInternetAccess: new(false)}
	}
	n := networkConfig{AllowOut: append([]string(nil), p.Egress.Allow...)}
	if p.Egress.PrivateRanges == types.DenyPrivate {
		n.DenyOut = denyPrivateAndMulticastCIDRs
		n.AllowOut = filterAllowed(n.AllowOut, denyPrivatePrefixSet)
	} else {
		n.DenyOut = linkLocalCIDRs
		n.AllowOut = filterAllowed(n.AllowOut, linkLocalPrefixSet)
		n.AllowOut = append(n.AllowOut, privateCIDRs...)
	}
	if len(n.AllowOut) == 0 {
		n.AllowInternetAccess = new(false)
	}
	return n
}

func filterAllowed(entries []string, deny []netip.Prefix) []string {
	kept := entries[:0]
	for _, entry := range entries {
		if !overlaps(entry, deny) {
			kept = append(kept, entry)
		}
	}
	return kept
}

// mappedSpace is the IPv4-mapped IPv6 range netip keeps in the IPv6
// family: an allow entry inside it is judged by the IPv4 range it
// covers too.
var mappedSpace = netip.MustParsePrefix("::ffff:0:0/96")

// overlaps reports whether entry parses into the deny set. An IPv6
// prefix overlapping the mapped space also covers the IPv4 range below
// it, so both families are compared; a non-IP entry is a hostname and
// never overlaps.
func overlaps(entry string, set []netip.Prefix) bool {
	for _, prefix := range entryPrefixes(entry) {
		for _, pp := range set {
			if prefix.Overlaps(pp) {
				return true
			}
		}
	}
	return false
}

// entryPrefixes expands one allow entry into the prefixes the deny set
// is compared against. Prefixes are parsed with netip.ParsePrefix,
// addresses with netip.ParseAddr, and host:port literals with
// netip.ParseAddrPort or net.SplitHostPort. A bare address becomes a
// single-host prefix of its unmapped family; an IPv6-family prefix
// overlapping the mapped space also yields the IPv4 range below it.
func entryPrefixes(entry string) []netip.Prefix {
	if prefix, err := netip.ParsePrefix(entry); err == nil {
		return prefixRanges(prefix)
	}
	if addr, err := netip.ParseAddr(entry); err == nil {
		return addrRanges(addr)
	}
	if ap, err := netip.ParseAddrPort(entry); err == nil {
		return addrRanges(ap.Addr())
	}
	if host, _, err := net.SplitHostPort(entry); err == nil {
		if addr, err := netip.ParseAddr(host); err == nil {
			return addrRanges(addr)
		}
	}
	return nil
}

func prefixRanges(prefix netip.Prefix) []netip.Prefix {
	ranges := []netip.Prefix{prefix}
	if prefix.Addr().Is6() && prefix.Overlaps(mappedSpace) {
		addr := netip.IPv4Unspecified()
		if prefix.Bits() >= 96 {
			addr = prefix.Addr().Unmap()
		}
		ranges = append(ranges, netip.PrefixFrom(addr, max(prefix.Bits()-96, 0)))
	}
	return ranges
}

func addrRanges(addr netip.Addr) []netip.Prefix {
	addr = addr.Unmap()
	return []netip.Prefix{netip.PrefixFrom(addr, addr.BitLen())}
}
