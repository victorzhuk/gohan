package e2b

import (
	"net/netip"

	"github.com/victorzhuk/gohan/core/types"
)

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
}

var linkLocalCIDRs = []string{"169.254.0.0/16", "fe80::/10"}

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
	linkLocalPrefixSet   = mustPrefixes(linkLocalCIDRs)
	denyPrivatePrefixSet = mustPrefixes(denyPrivateAndMulticastCIDRs)
)

// networkForPolicy maps a sandbox policy onto the control-plane network
// fields. Allowed entries take precedence over denied ones on the
// provider side, so an entry inside the ranges the policy layer refuses
// is stripped and those ranges travel as denyOut: link-local under
// AllowPrivate, private plus multicast under DenyPrivate. The provider
// omits an empty allowOut on the wire and then leaves egress open, so a
// stripped-to-empty allowlist sets allow_internet_access false while
// still sending denyOut. An empty allow denies all egress under every
// policy through the flag alone: without it the provider receives no
// deny signal at all.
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
// is compared against: the parsed prefix itself, plus the unmapped IPv4
// range an IPv6-family entry overlapping the mapped space covers, and a
// bare address as a single-host prefix of its unmapped family.
func entryPrefixes(entry string) []netip.Prefix {
	prefix, err := netip.ParsePrefix(entry)
	if err == nil {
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
	addr, err := netip.ParseAddr(entry)
	if err != nil {
		return nil
	}
	addr = addr.Unmap()
	return []netip.Prefix{netip.PrefixFrom(addr, addr.BitLen())}
}
