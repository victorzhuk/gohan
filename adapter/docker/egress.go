package docker

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/network"
	"github.com/moby/moby/client"
	"github.com/victorzhuk/gohan/core/types"
)

// egressChain is the per-workspace iptables chain a container's OUTPUT
// path jumps to; egressDenyChain carries the DROP rule whose counter is
// the observable refusal count. The deny chain is separate because the
// counting extensions LOG and limit are unavailable in the container's
// network namespace.
const egressChain = "GOHAN_EGRESS"

const egressDenyChain = "GOHAN_EGRESS_DENY"

// capNetAdmin is the only capability the anchor keeps from the dropped
// ALL set: iptables needs it to install the egress chain inside the
// anchor's network namespace, which the workload shares.
const capNetAdmin = "NET_ADMIN"

// egressAllow is one permitted destination address; an empty port admits
// every port on that address.
type egressAllow struct {
	ip   string
	port string
}

// setupEgress creates the labelled private bridge network of one
// workload group and returns its name and ID for the anchor and
// workload to attach to. An empty Allow denies all egress including
// DNS through NetworkMode "none" without any network; that deny-all
// gate lives in the caller.
func (s *Sandbox) setupEgress(ctx context.Context, owner string) (string, string, error) {
	name := fmt.Sprintf("%s-%d", snapshotPrefix, time.Now().UnixNano())
	created, err := s.c.api.NetworkCreate(ctx, name, client.NetworkCreateOptions{
		Driver: "bridge",
		Labels: map[string]string{
			LabelSandbox: "true",
			labelRole:    roleNetwork,
			labelOwner:   owner,
		},
	})
	if err != nil {
		return name, "", fmt.Errorf("docker: create egress network: %w", err)
	}
	return name, created.ID, nil
}

// attachEgress points the container at the per-workspace network and,
// when a fixture network is supplied, also at that network so the
// provider-controlled names resolve to the fixture listeners. It returns
// the endpoint config the create call needs beside HostConfig.
func attachEgress(host *container.HostConfig, netName string, fxNetIDs []string) *network.NetworkingConfig {
	host.NetworkMode = container.NetworkMode(netName)
	endpoints := map[string]*network.EndpointSettings{netName: {}}
	for _, id := range fxNetIDs {
		endpoints[id] = &network.EndpointSettings{}
	}
	return &network.NetworkingConfig{EndpointsConfig: endpoints}
}

// liveFixtureNetworks keeps the fixture networks the daemon still
// holds. A fixture torn down between provisioning and Open must not fail
// the anchor start: the private network carries the policy, and an
// absent fixture network resolves no name anyway. Only a daemon
// not-found answer drops an entry; any other inspect failure keeps it,
// so the start reports the real fault.
func (s *Sandbox) liveFixtureNetworks(ctx context.Context) []string {
	live := make([]string, 0, len(s.fxNetIDs))
	for _, id := range s.fxNetIDs {
		if _, err := s.c.api.NetworkInspect(ctx, id, client.NetworkInspectOptions{}); err != nil && isNotFound(err) {
			continue
		}
		live = append(live, id)
	}
	return live
}

// installEgressChain builds the default-deny egress chains in the
// anchor's network namespace, which the workload shares (D4). Docker's
// embedded DNS on 127.0.0.11 rides loopback and stays reachable; each
// allowlisted host is resolved once and permitted by address; under
// AllowPrivate the private ranges pass, under DenyPrivate they fall to
// the default deny, matching std/egress. Each address family installs
// through one administration operation under `set -e`, bounded by a
// fresh adminTimeout, independently of the workload policy. The chains
// require iptables and ip6tables already present in the base image;
// setup installs no packages.
func (w *workspace) installEgressChain(ctx context.Context) error {
	out, err := w.adminExec(ctx, "sh", "-c", "command -v iptables && command -v ip6tables")
	if err != nil {
		// An administration transport failure fails the setup closed
		// too: an unprobed anchor proves nothing about enforcement.
		return fmt.Errorf("docker: probe firewall binaries: %w", err)
	}
	if out.ExitCode != 0 {
		return fmt.Errorf("docker: base image %s lacks iptables or ip6tables", w.baseImage)
	}
	allows, err := w.resolveAllowInside(ctx)
	if err != nil {
		return err
	}
	w.egressAllows = allows
	w.egressResolvers = w.workloadResolvers(ctx)
	for _, rules := range [][]string{w.egressRules(), w.egressRules6()} {
		if _, err := w.adminRun(ctx, "sh", "-c", "set -e\n"+strings.Join(rules, "\n")); err != nil {
			return fmt.Errorf("docker: install egress rules: %w", err)
		}
	}
	return nil
}

// egressRules returns the iptables commands building the IPv4 chain for
// this workspace's policy. The order is the match order: loopback, the
// IPv4 link-local denial, the private-range decision, the allowlist,
// the resolvers, then the counted deny. An empty allow omits the
// private-range and resolver accepts under either policy, so only
// loopback passes ahead of the counted deny.
func (w *workspace) egressRules() []string {
	cmds := []string{
		"iptables -N " + egressChain + " 2>/dev/null || true",
		"iptables -F " + egressChain,
		"iptables -C OUTPUT -j " + egressChain + " 2>/dev/null || iptables -I OUTPUT 1 -j " + egressChain,
		"iptables -A " + egressChain + " -o lo -j ACCEPT",
		"iptables -N " + egressDenyChain + " 2>/dev/null || true",
		"iptables -F " + egressDenyChain,
		"iptables -A " + egressDenyChain + " -j DROP",
	}
	// The counted deny chain exists before any rule jumps to it; IPv4
	// link-local is the cloud metadata range and no policy reopens it.
	cmds = append(cmds, fmt.Sprintf("iptables -A %s -d %s -j %s", egressChain, linkLocalCIDR, egressDenyChain))
	if len(w.policy.Egress.Allow) > 0 {
		if w.policy.Egress.PrivateRanges == types.AllowPrivate {
			for _, cidr := range privateCIDRs {
				cmds = append(cmds, fmt.Sprintf("iptables -A %s -d %s -j ACCEPT", egressChain, cidr))
			}
		}
		for _, allow := range familyAllows(w.egressAllows, false) {
			cmds = append(cmds, allowRules("iptables", egressChain, allow)...)
		}
		for _, ip := range familyIPs(w.egressResolvers, false) {
			cmds = append(cmds, fmt.Sprintf("iptables -A %s -d %s -p udp --dport 53 -j ACCEPT", egressChain, ip))
			cmds = append(cmds, fmt.Sprintf("iptables -A %s -d %s -p tcp --dport 53 -j ACCEPT", egressChain, ip))
		}
	}
	cmds = append(cmds, fmt.Sprintf("iptables -A %s -j %s", egressChain, egressDenyChain))
	return cmds
}

// allowRules cuts one destination's ACCEPT rules: a bare address admits
// every port, a port-scoped address admits only that TCP and UDP port.
func allowRules(tool, chain string, allow egressAllow) []string {
	if allow.port == "" {
		return []string{fmt.Sprintf("%s -A %s -d %s -j ACCEPT", tool, chain, allow.ip)}
	}
	var rules []string
	for _, proto := range []string{"tcp", "udp"} {
		rules = append(rules, fmt.Sprintf("%s -A %s -d %s -p %s --dport %s -j ACCEPT", tool, chain, allow.ip, proto, allow.port))
	}
	return rules
}

// ndpTypes are the ICMPv6 neighbor-discovery types the IPv6 chain must
// pass ahead of the default deny: without router and neighbor
// solicitation and advertisement the bridge gateway's neighbor entry
// goes stale and every IPv6 destination fails under the deny.
var ndpTypes = []int{133, 135, 136}

// linkLocalCIDR6 is the IPv6 link-local range, denied ahead of every
// ACCEPT like its IPv4 counterpart. ndpMulticastCIDR6 is the all-nodes
// link-local multicast scope NDP solicitations use.
const (
	linkLocalCIDR6    = "fe80::/10"
	ndpMulticastCIDR6 = "ff02::/16"
)

// privateCIDRs6 are the IPv6 unique-local ranges AllowPrivate admits;
// no policy reopens IPv6 link-local, denied separately.
var privateCIDRs6 = []string{"fc00::/7"}

// egressRules6 returns the ip6tables commands building the IPv6 chain
// with the same default-deny shape as egressRules: loopback and
// neighbor discovery pass, IPv6 link-local is denied ahead of every
// ACCEPT, the private-range decision follows the policy, the allowlist
// and resolvers follow, and the counted deny falls through last. Under
// DenyPrivate the unique-local and multicast ranges reach the counted
// deny without explicit rules, mirroring IPv4 where multicast has no
// explicit rule. An empty allow omits the private-range and
// resolver accepts under either policy.
func (w *workspace) egressRules6() []string {
	cmds := []string{
		"ip6tables -N " + egressChain + " 2>/dev/null || true",
		"ip6tables -F " + egressChain,
		"ip6tables -C OUTPUT -j " + egressChain + " 2>/dev/null || ip6tables -I OUTPUT 1 -j " + egressChain,
		"ip6tables -A " + egressChain + " -o lo -j ACCEPT",
	}
	for _, t := range ndpTypes {
		for _, scope := range []string{linkLocalCIDR6, ndpMulticastCIDR6} {
			cmds = append(cmds, fmt.Sprintf("ip6tables -A %s -d %s -p icmpv6 --icmpv6-type %d -j ACCEPT", egressChain, scope, t))
		}
	}
	cmds = append(cmds,
		"ip6tables -N "+egressDenyChain+" 2>/dev/null || true",
		"ip6tables -F "+egressDenyChain,
		"ip6tables -A "+egressDenyChain+" -j DROP",
		fmt.Sprintf("ip6tables -A %s -d %s -j %s", egressChain, linkLocalCIDR6, egressDenyChain),
	)
	if len(w.policy.Egress.Allow) > 0 {
		if w.policy.Egress.PrivateRanges == types.AllowPrivate {
			for _, cidr := range privateCIDRs6 {
				cmds = append(cmds, fmt.Sprintf("ip6tables -A %s -d %s -j ACCEPT", egressChain, cidr))
			}
		}
		for _, allow := range familyAllows(w.egressAllows, true) {
			cmds = append(cmds, allowRules("ip6tables", egressChain, allow)...)
		}
		for _, ip := range familyIPs(w.egressResolvers, true) {
			cmds = append(cmds, fmt.Sprintf("ip6tables -A %s -d %s -p udp --dport 53 -j ACCEPT", egressChain, ip))
			cmds = append(cmds, fmt.Sprintf("ip6tables -A %s -d %s -p tcp --dport 53 -j ACCEPT", egressChain, ip))
		}
	}
	cmds = append(cmds, fmt.Sprintf("ip6tables -A %s -j %s", egressChain, egressDenyChain))
	return cmds
}

// familyAllows keeps the entries of one address family: v6 selects the
// IPv6 addresses, everything else the IPv4 ones, so each builder cuts
// rules only its binary accepts.
func familyAllows(allows []egressAllow, v6 bool) []egressAllow {
	var out []egressAllow
	for _, allow := range allows {
		parsed := net.ParseIP(allow.ip)
		if parsed == nil || (parsed.To4() != nil) == v6 {
			continue
		}
		out = append(out, allow)
	}
	return out
}

// familyIPs keeps resolver addresses of one family, as familyAllows
// does for the allowlist.
func familyIPs(ips []string, v6 bool) []string {
	var out []string
	for _, ip := range ips {
		parsed := net.ParseIP(ip)
		if parsed == nil || (parsed.To4() != nil) == v6 {
			continue
		}
		out = append(out, ip)
	}
	return out
}

// linkLocalCIDR is the IPv4 link-local range, denied ahead of every ACCEPT.
const linkLocalCIDR = "169.254.0.0/16"

// privateCIDRs are the private ranges AllowPrivate admits, matching
// std/egress's RFC 1918 and shared-address rules; link-local is denied
// separately because no policy admits it.
var privateCIDRs = []string{
	"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10",
}

// splitAllowTarget splits an allow entry into its host or address and
// its optional port, accepting bracketed IPv6 with a port, bare IPv6,
// host:port and plain names. A malformed port stays in the host so the
// entry resolves to nothing rather than widening to every port.
func splitAllowTarget(pattern string) (host, port string) {
	if addrPort, err := netip.ParseAddrPort(pattern); err == nil {
		return addrPort.Addr().String(), strconv.Itoa(int(addrPort.Port()))
	}
	if h, p, err := net.SplitHostPort(pattern); err == nil {
		if n, perr := strconv.Atoi(p); perr == nil && n > 0 && n <= 65535 {
			return strings.Trim(h, "[]"), strconv.Itoa(n)
		}
		return pattern, ""
	}
	if addr, err := netip.ParseAddr(pattern); err == nil {
		return addr.String(), ""
	}
	if strings.HasPrefix(pattern, "[") && strings.HasSuffix(pattern, "]") {
		if addr, err := netip.ParseAddr(pattern[1 : len(pattern)-1]); err == nil {
			return addr.String(), ""
		}
	}
	return pattern, ""
}

// maxAllowHosts caps the literal allow entries one workspace resolves:
// 16 entries times the five-second lookup bound are at most 80 seconds
// of resolution at Open, and a dev allow list fits.
const maxAllowHosts = 16

// resolveAllowInside resolves the literal allow entries with the
// container's own resolver, so the chain permits the addresses the
// container itself dials. Wildcard entries resolve to nothing and so
// permit nothing at the network layer; the deny stays default. Resolved
// addresses the shared types.DeniedAddress refuses are dropped under
// DenyPrivate, matching std/egress. The literal count precedes the
// first lookup, so an oversized list is refused before any resolver
// round-trip.
func (w *workspace) resolveAllowInside(ctx context.Context) ([]egressAllow, error) {
	literals := 0
	for _, pattern := range w.policy.Egress.Allow {
		host, _ := splitAllowTarget(pattern)
		if !strings.ContainsAny(host, "*?[") {
			literals++
		}
	}
	if literals > maxAllowHosts {
		return nil, fmt.Errorf("docker: egress allow list has %d literal hosts, more than the %d this adapter resolves", literals, maxAllowHosts)
	}
	var allows []egressAllow
	seen := map[egressAllow]bool{}
	add := func(ip net.IP, port string) {
		if types.DeniedAddress(ip, w.policy.Egress.PrivateRanges) {
			return
		}
		entry := egressAllow{ip: ip.String(), port: port}
		if seen[entry] {
			return
		}
		seen[entry] = true
		allows = append(allows, entry)
	}
	for _, pattern := range w.policy.Egress.Allow {
		host, port := splitAllowTarget(pattern)
		if strings.ContainsAny(host, "*?[") {
			continue
		}
		if addr, err := netip.ParseAddr(host); err == nil {
			add(net.IP(addr.AsSlice()), port)
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		out, err := w.adminRun(rctx, "nslookup", host)
		cancel()
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Fields(line)
			if len(fields) == 0 || !strings.HasPrefix(fields[0], "Address") {
				continue
			}
			if ip := net.ParseIP(fields[len(fields)-1]); ip != nil {
				add(ip, port)
			}
		}
	}
	return allows, nil
}

// permittedAllowIPs filters the addresses the allowlist resolved to the
// ones the chains may accept: types.DeniedAddress drops the ranges
// std/egress refuses, so a hostname resolving into CGNAT or private
// space never earns an ACCEPT rule, and each family's address feeds its
// own chain's allowlist.
func permittedAllowIPs(ips []net.IP, ranges types.PrivateRanges) []string {
	var out []string
	for _, ip := range ips {
		if types.DeniedAddress(ip, ranges) {
			continue
		}
		out = append(out, ip.String())
	}
	return out
}

// workloadResolvers reads the running anchor's /etc/resolv.conf through
// the archive API so the chain can permit the resolver the container
// actually uses. Docker's embedded DNS is 127.0.0.11 on loopback and
// already passes the loopback rule; Podman's resolver is the network
// gateway, which the loopback-only rule would drop. Any read or parse
// failure returns nil and changes nothing, keeping Docker's behaviour
// exactly as before.
func (w *workspace) workloadResolvers(ctx context.Context) []string {
	target := w.anchorID
	if target == "" {
		target = w.containerID
	}
	res, err := w.api.CopyFromContainer(ctx, target, client.CopyFromContainerOptions{
		SourcePath: "/etc/resolv.conf",
	})
	if err != nil {
		return nil
	}
	defer func() { _ = res.Content.Close() }()
	body, err := io.ReadAll(res.Content)
	if err != nil {
		return nil
	}
	tr := tar.NewReader(bytes.NewReader(body))
	if _, err := tr.Next(); err != nil {
		return nil
	}
	return parseResolvers(tr, w.policy.Egress.PrivateRanges)
}

// parseResolvers extracts the unique nameserver addresses from a
// resolv.conf stream; resolverPermitted decides which earn an ACCEPT
// rule.
func parseResolvers(r io.Reader, ranges types.PrivateRanges) []string {
	seen := map[string]bool{}
	var resolvers []string
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) != 2 || fields[0] != "nameserver" {
			continue
		}
		ip := net.ParseIP(fields[1])
		if ip == nil || seen[fields[1]] || !resolverPermitted(ip, ranges) {
			continue
		}
		seen[fields[1]] = true
		resolvers = append(resolvers, fields[1])
	}
	return resolvers
}

// resolverPermitted admits a nameserver unless it is link-local, which
// no policy reopens, or multicast under DenyPrivate, which
// types.DeniedAddress refuses. The private, loopback and CGNAT clauses
// stay lifted: the Podman gateway resolver is a private address that
// must keep answering under DenyPrivate.
func resolverPermitted(ip net.IP, ranges types.PrivateRanges) bool {
	return !ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() &&
		(ranges == types.AllowPrivate || !ip.IsMulticast())
}

// dialFailureMarkers are the stderr signatures of a connect refused at
// the network layer, used on the NetworkMode "none" path where no
// netfilter counter exists.
var dialFailureMarkers = []string{
	"dial failed",
	"bad address", "name resolution", "network unreachable",
	"no route to host",
}

// observeEgress reports denials to the Recorder for the exec just run
// (D4): one refusal observation per affected Exec, never per dropped
// packet. On the bridge path a positive DROP delta is the primary
// evidence; the classified resolution-refusal fallback records only
// when the same Exec carries no DROP evidence, so the two sources are
// never double-counted. A process failure, a sleep timeout or a
// reachable server refusing a connection is not policy denial.
func (w *workspace) observeEgress(ctx context.Context, res types.ExecResult) {
	if w.rec == nil {
		return
	}
	if len(w.policy.Egress.Allow) == 0 {
		// NetworkMode "none" has no counter: the refusal is classified
		// from the exec's stderr alone.
		if res.ExitCode != 0 && containsAny(strings.ToLower(string(res.Stderr)), dialFailureMarkers) {
			w.rec.RecordDenial()
		}
		return
	}
	if !w.chainReadyIs() {
		return
	}
	// The observation runs against the anchor, which owns the network
	// namespace the workload shares; the dedicated egress mutex
	// serializes the counter read-modify-write across concurrent Exec
	// calls without blocking the exec environment.
	w.egressMu.Lock()
	defer w.egressMu.Unlock()
	// The read runs in its own goroutine with a wall-clock guard: a
	// transport that cannot be interrupted by context cancellation
	// must never hold the public Exec past the fresh ten-second
	// administration bound. A stalled read records nothing rather than
	// a false clean result or a fabricated denial.
	type counterRead struct {
		out []byte
		err error
	}
	ch := make(chan counterRead, 1)
	go func() {
		out, err := w.adminRun(ctx, "sh", "-c",
			"iptables -L "+egressDenyChain+" -vnx; ip6tables -L "+egressDenyChain+" -vnx")
		ch <- counterRead{out: out, err: err}
	}()
	var out []byte
	select {
	case r := <-ch:
		if r.err != nil {
			return
		}
		out = r.out
	case <-time.After(adminTimeout):
		return
	}
	var dropped uint64
	// `iptables -L -vnx` prints a Chain header and a column header
	// before the rule lines; the counted DROP rule is the line whose
	// target field is DROP, summed across both families' deny chains.
	for _, line := range strings.Split(string(out), "\n") {
		lineFields := strings.Fields(line)
		if len(lineFields) < 3 || lineFields[2] != "DROP" {
			continue
		}
		var n uint64
		if _, err := fmt.Sscanf(lineFields[0], "%d", &n); err != nil {
			return
		}
		dropped += n
	}
	delta := int64(dropped) - int64(w.denySeen)
	w.denySeen = dropped
	if delta > 0 {
		// Packet retransmissions are one refusal observation.
		w.rec.RecordDenial()
		return
	}
	if res.ExitCode != 0 && containsAny(strings.ToLower(string(res.Stderr)), dialFailureMarkers) {
		w.rec.RecordDenial()
	}
}

func containsAny(s string, markers []string) bool {
	for _, m := range markers {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}
