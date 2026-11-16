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

var privatePrefixSet = func() []netip.Prefix {
	out := make([]netip.Prefix, len(denyPrivateCIDRs))
	for i, s := range denyPrivateCIDRs {
		out[i] = netip.MustParsePrefix(s)
	}
	return out
}()

// networkForPolicy maps a sandbox policy onto the control-plane network
// fields. The zero policy is the documented deny-all. Allowed entries take
// precedence over denied ones on the provider side, so under DenyPrivate a
// literal private entry in the allowlist would re-open a destination the
// policy must deny; such entries are stripped and the private CIDR set is
// sent as denyOut.
func networkForPolicy(p types.SandboxPolicy) networkConfig {
	if len(p.Egress.Allow) == 0 {
		if p.Egress.PrivateRanges == types.DenyPrivate {
			return networkConfig{AllowInternetAccess: new(false)}
		}
		return networkConfig{}
	}
	n := networkConfig{AllowOut: append([]string(nil), p.Egress.Allow...)}
	if p.Egress.PrivateRanges != types.DenyPrivate {
		return n
	}
	n.DenyOut = append([]string(nil), denyPrivateCIDRs...)
	kept := n.AllowOut[:0]
	for _, entry := range n.AllowOut {
		if !privateEntry(entry) {
			kept = append(kept, entry)
		}
	}
	n.AllowOut = kept
	return n
}

func privateEntry(entry string) bool {
	if prefix, err := netip.ParsePrefix(entry); err == nil {
		for _, pp := range privatePrefixSet {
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
	for _, pp := range privatePrefixSet {
		if pp.Contains(addr) {
			return true
		}
	}
	return false
}
