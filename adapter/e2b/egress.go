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
// fields. The zero policy is the documented deny-all. Allowed entries take
// precedence over denied ones on the provider side, so an entry inside the
// ranges the policy layer refuses is stripped and those ranges travel as
// denyOut: link-local under AllowPrivate, private plus multicast under
// DenyPrivate. The provider omits an empty allowOut on the wire and then
// leaves egress open, so a stripped-to-empty allowlist sets
// allow_internet_access false while still sending denyOut; only the
// zero-allow path sends no network block.
func networkForPolicy(p types.SandboxPolicy) networkConfig {
	if len(p.Egress.Allow) == 0 {
		if p.Egress.PrivateRanges == types.DenyPrivate {
			return networkConfig{AllowInternetAccess: new(false)}
		}
		return networkConfig{}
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

// overlaps reports whether entry parses into the deny set. netip keeps
// ::ffff:a.b.c.d/N prefixes in the IPv6 family, so mapped prefixes are
// compared through their unmapped IPv4 range; a non-IP entry is a hostname
// and never overlaps.
func overlaps(entry string, set []netip.Prefix) bool {
	if prefix, err := netip.ParsePrefix(entry); err == nil {
		if a := prefix.Addr(); a.Is4In6() && prefix.Bits() >= 96 {
			prefix = netip.PrefixFrom(a.Unmap(), prefix.Bits()-96)
		}
		for _, pp := range set {
			if prefix.Overlaps(pp) {
				return true
			}
		}
		return false
	}
	addr, err := netip.ParseAddr(entry)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	for _, pp := range set {
		if pp.Contains(addr) {
			return true
		}
	}
	return false
}
