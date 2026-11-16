package e2b

import "github.com/victorzhuk/gohan/core/types"

// networkForPolicy maps a sandbox policy onto the control-plane network
// fields. The zero policy is the documented deny-all. Any non-empty
// allowlist or AllowPrivate needs the provider's egress rule grammar,
// which the live-provider spike has not confirmed; no rule shape is
// invented here.
func networkForPolicy(p types.SandboxPolicy) (networkConfig, error) {
	if len(p.Egress.Allow) == 0 && p.Egress.PrivateRanges == types.DenyPrivate {
		return networkConfig{AllowInternetAccess: new(false)}, nil
	}
	return networkConfig{}, ErrEgressGrammarPending
}
