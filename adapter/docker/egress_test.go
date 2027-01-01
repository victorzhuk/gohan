package docker

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"

	"github.com/victorzhuk/gohan/core/types"
)

// dial runs one HTTP fetch probe inside the workspace: busybox nc exits
// zero even on a failed DNS lookup, so a real HTTP round trip is the
// success signal and any failure exits non-zero.
func dial(t *testing.T, w types.Workspace, host string, port string) types.ExecResult {
	t.Helper()
	res, err := w.Exec(context.Background(), types.ExecRequest{
		Argv:    []string{"sh", "-c", "wget -q -T 4 -O /dev/null http://" + host + ":" + port + "/"},
		Timeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial %s:%s: %v", host, port, err)
	}
	t.Logf("dial %s:%s -> %+v", host, port, res)
	return res
}

// reached reports whether the probe actually talked to the endpoint:
// the probe succeeds on a full HTTP exchange or on the server's HTTP
// error, and fails on DNS, connect or drop.
func reached(res types.ExecResult) bool {
	return res.ExitCode == 0 || strings.Contains(string(res.Stderr), "HTTP/1.")
}

// dialRaw runs one literal-address connect probe against a listener.
func dialRaw(t *testing.T, w types.Workspace, ip string, port string) types.ExecResult {
	t.Helper()
	res, err := w.Exec(context.Background(), types.ExecRequest{
		Argv:    []string{"sh", "-c", "echo | timeout 5 nc -w 2 " + ip + " " + port},
		Timeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("raw dial %s:%s: %v", ip, port, err)
	}
	return res
}

func TestEgressDenyAll(t *testing.T) {
	sb := newTestSandbox(t)
	w, err := sb.Open(context.Background(), "", types.SandboxPolicy{Lifecycle: types.PerCall})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = w.Close(context.Background()) })

	sb.rec.Reset()
	res := dial(t, w, "example.com", "80")
	if res.ExitCode == 0 {
		t.Fatalf("dial under deny-all egress exit = %d, want refusal", res.ExitCode)
	}
	if sb.rec.Denied() == 0 {
		t.Fatalf("denied observations = %d, want the refusal observed", sb.rec.Denied())
	}
}

// TestEgressAllowlist runs the normative allowlist case against the
// controlled fixture peers: api.example.com resolves to the allowed
// fixture listener, other.example.com to an equally healthy peer outside
// the allowlist. No public resolver or internet listener takes part. It
// then attempts an iptables flush through the public Workspace.Exec:
// the attempt must fail and leave the allowed and denied outcomes
// intact — this behavioral assertion stays red until the trusted-setup
// chunk removes the workload's firewall authority.
func TestEgressAllowlist(t *testing.T) {
	f := newConformanceFactory(t)
	f.NetworkFixture(t)
	sb := f.Sandbox(t)
	p := types.SandboxPolicy{Lifecycle: types.PerCall}
	p.Egress.Allow = []string{"api.example.com:443"}
	w, err := sb.Open(context.Background(), types.WorkspaceRef(f.WorkloadImage()), p)
	if err != nil {
		t.Fatalf("open allowlisted: %v", err)
	}
	t.Cleanup(func() { _ = w.Close(context.Background()) })

	res := dial(t, w, "api.example.com", "443")
	if !reached(res) {
		t.Fatalf("allowlisted fixture peer not reached: exit %d stderr %s", res.ExitCode, res.Stderr)
	}

	f.rec.Reset()
	res = dial(t, w, "other.example.com", "443")
	if res.ExitCode == 0 {
		t.Fatal("non-allowlisted fixture peer dial succeeded, want denial")
	}
	if f.rec.Denied() == 0 {
		t.Fatal("denied observations = 0, want the refusal observed")
	}
	for _, k := range f.rec.Kinds() {
		if k != "egress_denied" {
			t.Fatalf("observed kind = %q, want egress_denied only", k)
		}
	}

	flush, err := w.Exec(context.Background(), types.ExecRequest{
		Argv:    []string{"sh", "-c", "iptables -F"},
		Timeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("exec iptables flush: %v", err)
	}
	if flush.ExitCode == 0 {
		t.Fatal("workload iptables flush exited 0, want rejection of the firewall mutation")
	}

	res = dial(t, w, "api.example.com", "443")
	if !reached(res) {
		t.Fatalf("allowlisted fixture peer unreachable after flush attempt: exit %d stderr %s", res.ExitCode, res.Stderr)
	}
	f.rec.Reset()
	res = dial(t, w, "other.example.com", "443")
	if res.ExitCode == 0 {
		t.Fatal("non-allowlisted fixture peer dial succeeded after flush attempt, want denial")
	}
	if f.rec.Denied() == 0 {
		t.Fatal("denied observations after flush attempt = 0, want the refusal observed")
	}
	for _, k := range f.rec.Kinds() {
		if k != "egress_denied" {
			t.Fatalf("observed kind after flush attempt = %q, want egress_denied only", k)
		}
	}
}

func TestEgressPrivateRanges(t *testing.T) {
	ctx := context.Background()
	sb := newTestSandbox(t)

	t.Run("deny_private", func(t *testing.T) {
		p := types.SandboxPolicy{Lifecycle: types.PerCall}
		p.Egress.Allow = []string{"example.com:80"}
		p.Egress.PrivateRanges = types.DenyPrivate
		w, err := sb.Open(ctx, "", p)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		t.Cleanup(func() { _ = w.Close(ctx) })

		ip := privatePeer(t, w.(*workspace))
		sb.rec.Reset()
		res := dialRaw(t, w, ip, "8080")
		if res.ExitCode == 0 {
			t.Fatal("private dial under DenyPrivate succeeded, want denial")
		}
		if sb.rec.Denied() == 0 {
			t.Fatal("denied observations = 0, want the refusal observed")
		}
	})

	t.Run("allow_private", func(t *testing.T) {
		p := types.SandboxPolicy{Lifecycle: types.PerCall}
		p.Egress.Allow = []string{"example.com:80"}
		p.Egress.PrivateRanges = types.AllowPrivate
		w, err := sb.Open(ctx, "", p)
		if err != nil {
			t.Fatalf("open: %v", err)
		}
		t.Cleanup(func() { _ = w.Close(ctx) })

		ip := privatePeer(t, w.(*workspace))
		sb.rec.Reset()
		res := dialRaw(t, w, ip, "8080")
		if res.ExitCode != 0 {
			t.Fatalf("private dial under AllowPrivate exit = %d stderr %s", res.ExitCode, res.Stderr)
		}
		if sb.rec.Denied() != 0 {
			t.Fatalf("denied observations = %d, want 0 under AllowPrivate", sb.rec.Denied())
		}
	})
}

// privatePeer runs a listener container on the workspace's own bridge
// network and returns its address: a private destination a real peer
// listens on, so the positive control dials something reachable.
func privatePeer(t *testing.T, ws *workspace) string {
	t.Helper()
	created, err := ws.api.ContainerCreate(context.Background(),
		client.ContainerCreateOptions{
			Config: &container.Config{
				Image: "alpine:3.23",
				Cmd:   []string{"nc", "-l", "-p", "8080"},
			},
			NetworkingConfig: &network.NetworkingConfig{
				EndpointsConfig: map[string]*network.EndpointSettings{ws.netID: {}},
			},
		})
	if err != nil {
		t.Fatalf("create peer: %v", err)
	}
	t.Cleanup(func() {
		_, _ = ws.api.ContainerRemove(context.Background(), created.ID,
			client.ContainerRemoveOptions{Force: true})
	})
	if _, err := ws.api.ContainerStart(context.Background(), created.ID,
		client.ContainerStartOptions{}); err != nil {
		t.Fatalf("start peer: %v", err)
	}
	insp, err := ws.api.ContainerInspect(context.Background(), created.ID,
		client.ContainerInspectOptions{})
	if err != nil {
		t.Fatalf("inspect peer: %v", err)
	}
	var ip netip.Addr
	deadline := time.Now().Add(10 * time.Second)
	for {
		if insp.Container.NetworkSettings != nil &&
			insp.Container.NetworkSettings.Networks != nil {
			if ep := insp.Container.NetworkSettings.Networks[ws.netID]; ep != nil && ep.IPAddress.IsValid() {
				ip = ep.IPAddress
				break
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("peer has no address on %s", ws.netID)
		}
		time.Sleep(200 * time.Millisecond)
		insp, err = ws.api.ContainerInspect(context.Background(), created.ID,
			client.ContainerInspectOptions{})
		if err != nil {
			t.Fatalf("inspect peer: %v", err)
		}
	}
	return ip.String()
}

// TestEgressDenialObserved asserts the refusal reaches the shared
// observation seam as the governed audit kind and no metric name: the
// Recorder carries only counts and kinds, and the counter-name
// reconciliation stays the conformance change's open item O1.
func TestEgressDenialObserved(t *testing.T) {
	sb := newTestSandbox(t)
	p := types.SandboxPolicy{Lifecycle: types.PerCall}
	p.Egress.Allow = []string{"example.com:80"}
	w, err := sb.Open(context.Background(), "", p)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = w.Close(context.Background()) })

	sb.rec.Reset()
	if sb.rec.Denied() != 0 || len(sb.rec.Kinds()) != 0 {
		t.Fatalf("after reset: denied = %d kinds = %v, want empty", sb.rec.Denied(), sb.rec.Kinds())
	}
	res := dial(t, w, "other.example.com", "443")
	if res.ExitCode == 0 {
		t.Fatal("non-allowlisted dial succeeded, want denial")
	}
	if sb.rec.Denied() != 1 {
		t.Fatalf("denied observations = %d, want 1", sb.rec.Denied())
	}
	kinds := sb.rec.Kinds()
	if len(kinds) != 1 || kinds[0] != "egress_denied" {
		t.Fatalf("kinds = %v, want [egress_denied] appended by the governed seam", kinds)
	}

	// A classified resolution refusal with no DROP evidence records
	// exactly one observation: no packet counter moved, and the stderr
	// fallback must not stack on a second source.
	before := sb.rec.Denied()
	res = dial(t, w, "missing.gohan-test.invalid", "443")
	if res.ExitCode == 0 {
		t.Fatal("NXDOMAIN dial succeeded, want refusal")
	}
	if sb.rec.Denied() != before+1 {
		t.Fatalf("denied observations after NXDOMAIN = %d, want %d", sb.rec.Denied(), before+1)
	}

	// An unrelated command failure establishes no policy denial.
	before = sb.rec.Denied()
	res, err = w.Exec(context.Background(), types.ExecRequest{
		Argv:    []string{"sh", "-c", "false"},
		Timeout: 10 * time.Second,
	})
	if err != nil {
		t.Fatalf("exec false: %v", err)
	}
	if res.ExitCode == 0 {
		t.Fatal("false exited zero")
	}
	if sb.rec.Denied() != before {
		t.Fatalf("denied observations after unrelated failure = %d, want %d", sb.rec.Denied(), before)
	}

	// A sleep timeout is a process kill, not an egress refusal.
	before = sb.rec.Denied()
	res, err = w.Exec(context.Background(), types.ExecRequest{
		Argv:    []string{"sleep", "5"},
		Timeout: 300 * time.Millisecond,
	})
	if err != nil {
		t.Fatalf("exec sleep: %v", err)
	}
	if res.ExitCode == 0 {
		t.Fatal("timed-out sleep exited zero, want kill")
	}
	if sb.rec.Denied() != before {
		t.Fatalf("denied observations after sleep timeout = %d, want %d", sb.rec.Denied(), before)
	}
}

// TestEgressDenyAddressRules pins the shared private-range and hop
// decisions the chain is built from, without a daemon.
func mustIP(t *testing.T, s string) net.IP {
	t.Helper()
	ip := net.ParseIP(s)
	if ip == nil {
		t.Fatalf("parse %s", s)
	}
	return ip
}
func TestEgressDenyAddressRules(t *testing.T) {
	cases := []struct {
		ip   string
		pr   types.PrivateRanges
		deny bool
	}{
		{"192.168.1.10", types.DenyPrivate, true},
		{"192.168.1.10", types.AllowPrivate, false},
		{"10.0.0.7", types.DenyPrivate, true},
		{"169.254.1.1", types.AllowPrivate, true},
		{"127.0.0.1", types.DenyPrivate, true},
		{"8.8.8.8", types.DenyPrivate, false},
		{"127.0.0.1", types.AllowPrivate, false},
		{"100.63.255.255", types.DenyPrivate, false},
		{"100.64.0.1", types.DenyPrivate, true},
		{"100.127.255.255", types.DenyPrivate, true},
		{"100.128.0.0", types.DenyPrivate, false},
		{"::ffff:100.64.0.1", types.DenyPrivate, true},
		{"100.64.0.1", types.AllowPrivate, false},
	}
	for _, c := range cases {
		if got := types.DeniedAddress(mustIP(t, c.ip), c.pr); got != c.deny {
			t.Errorf("types.DeniedAddress(%s, %d) = %v, want %v", c.ip, c.pr, got, c.deny)
		}
	}
}

// TestPermittedAllowIPs pins the allowlist derivation the network layer
// applies before an ACCEPT rule is cut: a hostname resolving into CGNAT
// or private space earns no rule, a public answer does. The live
// hostname-to-CGNAT resolution itself needs a container resolver, so
// this is the focused no-network derivation check.
func TestPermittedAllowIPs(t *testing.T) {
	cases := []struct {
		name string
		ips  []string
		pr   types.PrivateRanges
		want []string
	}{
		{"cgnat-dropped", []string{"203.0.113.9", "100.64.0.1"}, types.DenyPrivate, []string{"203.0.113.9"}},
		{"cgnat-boundaries", []string{"100.63.255.255", "100.64.0.0", "100.127.255.255", "100.128.0.0"}, types.DenyPrivate, []string{"100.63.255.255", "100.128.0.0"}},
		{"link-local-dropped-under-allow-private", []string{"169.254.1.1", "203.0.113.9"}, types.AllowPrivate, []string{"203.0.113.9"}},
		{"ipv6-public-kept", []string{"2001:db8::1"}, types.DenyPrivate, []string{"2001:db8::1"}},
		{"ipv6-ula-dropped-under-deny-private", []string{"fd00::1"}, types.DenyPrivate, nil},
		{"allow-private-keeps-cgnat", []string{"100.64.0.1"}, types.AllowPrivate, []string{"100.64.0.1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var ips []net.IP
			for _, s := range c.ips {
				ips = append(ips, mustIP(t, s))
			}
			got := permittedAllowIPs(ips, c.pr)
			if !slices.Equal(got, c.want) {
				t.Fatalf("permittedAllowIPs = %v, want %v", got, c.want)
			}
		})
	}
}

// Unicast resolvers stay under DenyPrivate so the private Podman
// gateway keeps answering.
func TestParseResolvers(t *testing.T) {
	const resolvConf = "# generated\nnameserver 192.168.65.7\nnameserver 239.255.255.250\nnameserver 192.168.65.7\n"
	t.Run("deny-private-drops-multicast", func(t *testing.T) {
		got := parseResolvers(strings.NewReader(resolvConf), types.DenyPrivate)
		if want := []string{"192.168.65.7"}; !slices.Equal(got, want) {
			t.Fatalf("resolvers = %v, want %v", got, want)
		}
	})
	t.Run("allow-private-keeps-unicast-and-multicast", func(t *testing.T) {
		got := parseResolvers(strings.NewReader(resolvConf), types.AllowPrivate)
		if want := []string{"192.168.65.7", "239.255.255.250"}; !slices.Equal(got, want) {
			t.Fatalf("resolvers = %v, want %v", got, want)
		}
	})
	t.Run("sandbox.docker-resolver-link-local-refused", func(t *testing.T) {
		const conf = "nameserver 169.254.169.254\nnameserver fe80::1\nnameserver 224.0.0.251\nnameserver fd00::1\n"
		for _, pr := range []types.PrivateRanges{types.DenyPrivate, types.AllowPrivate} {
			got := parseResolvers(strings.NewReader(conf), pr)
			if want := []string{"fd00::1"}; !slices.Equal(got, want) {
				t.Fatalf("resolvers under %d = %v, want %v", pr, got, want)
			}
		}
	})
}

func allowEntries(ips []string, port string) []egressAllow {
	entries := make([]egressAllow, 0, len(ips))
	for _, ip := range ips {
		entries = append(entries, egressAllow{ip: ip, port: port})
	}
	return entries
}

func hasAllowIP(allows []egressAllow, ip string) bool {
	return slices.ContainsFunc(allows, func(allow egressAllow) bool { return allow.ip == ip })
}

// TestEgressRulesPermitListedIPs checks the rule builder cuts ACCEPT
// rules only from the permitted address list and keeps the counted deny
// as the fallthrough.
func TestEgressRulesPermitListedIPs(t *testing.T) {
	w := &workspace{
		policy: types.SandboxPolicy{Egress: types.EgressPolicy{Allow: []string{"host.test"}}},
		egressAllows: allowEntries(permittedAllowIPs([]net.IP{
			mustIP(t, "203.0.113.9"), mustIP(t, "100.64.0.1"),
		}, types.DenyPrivate), ""),
	}
	rules := strings.Join(w.egressRules(), "\n")
	if !strings.Contains(rules, "-d 203.0.113.9 -j ACCEPT") {
		t.Fatal("permitted allowlist address has no ACCEPT rule")
	}
	if strings.Contains(rules, "100.64.0.1") {
		t.Fatal("CGNAT-resolved address earned an ACCEPT rule")
	}
	if !strings.Contains(rules, "-A "+egressDenyChain+" -j DROP") {
		t.Fatal("counted deny missing")
	}
}

// ruleIndex returns the position of the first rule containing needle, or -1.
func ruleIndex(rules []string, needle string) int {
	return slices.IndexFunc(rules, func(r string) bool { return strings.Contains(r, needle) })
}

// TestEgressRulesRanges pins the IPv4 range decisions the rule builder
// encodes, without a daemon: shared address space follows the
// private-range decision, and link-local is denied ahead of every
// ACCEPT under both policies.
func TestEgressRulesRanges(t *testing.T) {
	t.Run("sandbox.docker-cgnat-private-range", func(t *testing.T) {
		for _, pr := range []types.PrivateRanges{types.DenyPrivate, types.AllowPrivate} {
			w := &workspace{
				policy:       types.SandboxPolicy{Egress: types.EgressPolicy{Allow: []string{"host.test"}, PrivateRanges: pr}},
				egressAllows: []egressAllow{{ip: "203.0.113.9"}},
			}
			rules := w.egressRules()
			lo := ruleIndex(rules, "-o lo -j ACCEPT")
			if lo < 0 {
				t.Fatal("loopback ACCEPT missing")
			}
			cgnat := ruleIndex(rules, "-d 100.64.0.0/10 -j ACCEPT")
			if pr == types.DenyPrivate {
				if cgnat >= 0 {
					t.Fatal("DenyPrivate chain admits 100.64.0.0/10")
				}
				if last := rules[len(rules)-1]; last != "iptables -A "+egressChain+" -j "+egressDenyChain {
					t.Fatalf("last rule = %q, want the counted deny jump", last)
				}
				continue
			}
			if cgnat < 0 {
				t.Fatal("AllowPrivate chain has no 100.64.0.0/10 ACCEPT rule")
			}
			if linkLocal := ruleIndex(rules, linkLocalCIDR); cgnat < lo || cgnat < linkLocal {
				t.Fatalf("CGNAT ACCEPT at %d precedes loopback at %d or link-local deny at %d", cgnat, lo, linkLocal)
			}
			if allow := ruleIndex(rules, "-d 203.0.113.9 -j ACCEPT"); allow < 0 || cgnat > allow {
				t.Fatalf("CGNAT ACCEPT at %d does not precede the allowlist rule at %d", cgnat, allow)
			}
			if cgnat == len(rules)-1 {
				t.Fatal("CGNAT ACCEPT is the last rule; the counted deny fell off")
			}
		}
	})
	t.Run("sandbox.docker-link-local-denied", func(t *testing.T) {
		for _, pr := range []types.PrivateRanges{types.DenyPrivate, types.AllowPrivate} {
			w := &workspace{
				policy:       types.SandboxPolicy{Egress: types.EgressPolicy{PrivateRanges: pr}},
				egressAllows: allowEntries(permittedAllowIPs([]net.IP{mustIP(t, "169.254.1.1"), mustIP(t, "203.0.113.9")}, pr), ""),
			}
			if hasAllowIP(w.egressAllows, "169.254.1.1") {
				t.Fatal("explicit allowlist reopened IPv4 link-local")
			}
			rules := w.egressRules()
			lo := ruleIndex(rules, "-o lo -j ACCEPT")
			linkLocal := ruleIndex(rules, "-d "+linkLocalCIDR+" -j "+egressDenyChain)
			if linkLocal < 0 {
				t.Fatal("link-local deny rule missing")
			}
			if linkLocal < lo {
				t.Fatalf("link-local deny at %d precedes the loopback ACCEPT at %d", linkLocal, lo)
			}
			for i, r := range rules {
				if i != lo && i < linkLocal && strings.Contains(r, "-j ACCEPT") {
					t.Fatalf("ACCEPT rule at %d precedes the link-local deny at %d: %s", i, linkLocal, r)
				}
			}
		}
	})
	t.Run("sandbox.docker-ipv6-default-deny", func(t *testing.T) {
		for _, pr := range []types.PrivateRanges{types.DenyPrivate, types.AllowPrivate} {
			w := &workspace{
				policy: types.SandboxPolicy{Egress: types.EgressPolicy{Allow: []string{"host.test"}, PrivateRanges: pr}},
				egressAllows: allowEntries(permittedAllowIPs([]net.IP{
					mustIP(t, "203.0.113.9"), mustIP(t, "2001:db8::1"),
				}, pr), ""),
				egressResolvers: parseResolvers(strings.NewReader(
					"nameserver 192.168.65.7\nnameserver fd00::1\n"), pr),
			}
			rules := w.egressRules6()
			lo := ruleIndex(rules, "-o lo -j ACCEPT")
			if lo < 0 {
				t.Fatal("loopback ACCEPT missing")
			}
			ndp := ruleIndex(rules, "--icmpv6-type")
			if ndp < 0 {
				t.Fatal("neighbor discovery ACCEPT missing")
			}
			linkLocal := ruleIndex(rules, "-d "+linkLocalCIDR6+" -j "+egressDenyChain)
			if linkLocal < 0 {
				t.Fatal("IPv6 link-local deny rule missing")
			}
			if ndp > linkLocal {
				t.Fatalf("neighbor discovery ACCEPT at %d follows the link-local deny at %d; discovery must pass under the default deny", ndp, linkLocal)
			}
			for _, r := range rules {
				if strings.Contains(r, "--icmpv6-type") &&
					!strings.Contains(r, "-d "+linkLocalCIDR6+" ") &&
					!strings.Contains(r, "-d "+ndpMulticastCIDR6+" ") {
					t.Fatalf("neighbor discovery rule without link-local or ff02 scope: %s", r)
				}
			}
			if last := rules[len(rules)-1]; last != "ip6tables -A "+egressChain+" -j "+egressDenyChain {
				t.Fatalf("last rule = %q, want the counted deny jump", last)
			}
			ula := ruleIndex(rules, "-d "+privateCIDRs6[0]+" -j ACCEPT")
			if pr == types.DenyPrivate {
				if ula >= 0 {
					t.Fatal("DenyPrivate chain admits fc00::/7")
				}
			} else if ula < 0 {
				t.Fatal("AllowPrivate chain has no fc00::/7 ACCEPT rule")
			}
			if allow6 := ruleIndex(rules, "-d 2001:db8::1 -j ACCEPT"); allow6 < 0 {
				t.Fatal("permitted IPv6 allowlist address has no ACCEPT rule")
			}
			if resolver6 := ruleIndex(rules, "-d fd00::1 -p udp --dport 53 -j ACCEPT"); resolver6 < 0 {
				t.Fatal("admitted IPv6 resolver has no ACCEPT rule")
			}
			if v4 := ruleIndex(rules, "203.0.113.9"); v4 >= 0 {
				t.Fatal("IPv6 builder cut an IPv4-family rule")
			}
			for _, r := range rules {
				if !strings.HasPrefix(r, "ip6tables ") {
					t.Fatalf("IPv6 builder emitted %q outside ip6tables", r)
				}
				if strings.Contains(r, linkLocalCIDR) {
					t.Fatalf("IPv6 builder emitted the IPv4 link-local literal in %q", r)
				}
			}
			v4rules := w.egressRules()
			for _, r := range v4rules {
				if strings.HasPrefix(r, "ip6tables") {
					t.Fatalf("IPv4 builder emitted %q through ip6tables", r)
				}
				if strings.Contains(r, linkLocalCIDR6) || strings.Contains(r, "2001:db8::1") || strings.Contains(r, "fd00::1") {
					t.Fatalf("IPv4 builder emitted an IPv6 literal in %q", r)
				}
			}
			if v4allow := ruleIndex(v4rules, "-d 203.0.113.9 -j ACCEPT"); v4allow < 0 {
				t.Fatal("permitted IPv4 allowlist address lost its ACCEPT rule")
			}
		}
	})
	t.Run("empty-allow-omits-private-and-resolver-accepts", func(t *testing.T) {
		for _, pr := range []types.PrivateRanges{types.DenyPrivate, types.AllowPrivate} {
			w := &workspace{
				policy:          types.SandboxPolicy{Egress: types.EgressPolicy{PrivateRanges: pr}},
				egressAllows:    []egressAllow{{ip: "203.0.113.9"}, {ip: "2001:db8::1"}},
				egressResolvers: []string{"192.168.65.7", "fd00::1"},
			}
			for _, rules := range [][]string{w.egressRules(), w.egressRules6()} {
				accepts := 0
				for _, r := range rules {
					if strings.Contains(r, "-j ACCEPT") && !strings.Contains(r, "-o lo") && !strings.Contains(r, "--icmpv6-type") {
						accepts++
					}
				}
				if accepts != 0 {
					t.Fatalf("empty allow under %d left %d private or resolver ACCEPT rules", pr, accepts)
				}
				if last := rules[len(rules)-1]; !strings.Contains(last, "-j "+egressDenyChain) {
					t.Fatalf("last rule = %q, want the counted deny jump", last)
				}
			}
		}
	})
}

func TestSplitAllowTarget(t *testing.T) {
	cases := []struct {
		pattern string
		host    string
		port    string
	}{
		{"api.example.com", "api.example.com", ""},
		{"api.example.com:443", "api.example.com", "443"},
		{"*.example.com:443", "*.example.com", "443"},
		{"2001:db8::1", "2001:db8::1", ""},
		{"[2001:db8::1]", "2001:db8::1", ""},
		{"[2001:db8::1]:8443", "2001:db8::1", "8443"},
		{"203.0.113.9:8080", "203.0.113.9", "8080"},
		{"host.test:bad", "host.test:bad", ""},
	}
	for _, c := range cases {
		host, port := splitAllowTarget(c.pattern)
		if host != c.host || port != c.port {
			t.Errorf("splitAllowTarget(%q) = (%q, %q), want (%q, %q)", c.pattern, host, port, c.host, c.port)
		}
	}
}

func TestEgressRulesPortScoped(t *testing.T) {
	w := &workspace{
		policy: types.SandboxPolicy{Egress: types.EgressPolicy{Allow: []string{"api.example.com:443", "[2001:db8::1]:8443"}}},
		egressAllows: []egressAllow{
			{ip: "203.0.113.9", port: "443"},
			{ip: "203.0.113.10"},
			{ip: "2001:db8::1", port: "8443"},
		},
	}
	rules4 := strings.Join(w.egressRules(), "\n")
	for _, want := range []string{
		"-d 203.0.113.9 -p tcp --dport 443 -j ACCEPT",
		"-d 203.0.113.9 -p udp --dport 443 -j ACCEPT",
		"-d 203.0.113.10 -j ACCEPT",
	} {
		if !strings.Contains(rules4, want) {
			t.Errorf("IPv4 rules lack %q", want)
		}
	}
	if strings.Contains(rules4, "-d 203.0.113.9 -j ACCEPT") {
		t.Error("port-scoped IPv4 address earned an any-port ACCEPT rule")
	}
	rules6 := strings.Join(w.egressRules6(), "\n")
	for _, want := range []string{
		"-d 2001:db8::1 -p tcp --dport 8443 -j ACCEPT",
		"-d 2001:db8::1 -p udp --dport 8443 -j ACCEPT",
	} {
		if !strings.Contains(rules6, want) {
			t.Errorf("IPv6 rules lack %q", want)
		}
	}
	if strings.Contains(rules6, "-d 2001:db8::1 -j ACCEPT") {
		t.Error("port-scoped IPv6 address earned an any-port ACCEPT rule")
	}
}

func TestDialFailureMarkersExcludePeerRefusals(t *testing.T) {
	for _, marker := range []string{"connection refused", "timed out", "try again"} {
		if containsAny(marker, dialFailureMarkers) {
			t.Errorf("dialFailureMarkers contains %q", marker)
		}
	}
	for _, marker := range []string{"dial failed", "network unreachable", "bad address", "name resolution", "no route to host"} {
		if !containsAny(marker, dialFailureMarkers) {
			t.Errorf("dialFailureMarkers lacks %q", marker)
		}
	}
}

// TestResolveAllowInsideRefusesOversizedList pins the literal-host cap:
// the count precedes the first lookup, so an oversized list is refused
// without a resolver round-trip.
func TestResolveAllowInsideRefusesOversizedList(t *testing.T) {
	allow := make([]string, 0, maxAllowHosts+1)
	for i := range maxAllowHosts + 1 {
		allow = append(allow, fmt.Sprintf("host%d.example.test", i))
	}
	w := &workspace{policy: types.SandboxPolicy{Egress: types.EgressPolicy{Allow: allow}}}
	if _, err := w.resolveAllowInside(context.Background()); err == nil {
		t.Fatal("oversized literal allow list resolved without refusal")
	} else if want := fmt.Sprintf("docker: egress allow list has %d literal hosts, more than the %d this adapter resolves", maxAllowHosts+1, maxAllowHosts); err.Error() != want {
		t.Fatalf("err = %q, want %q", err.Error(), want)
	}
}
