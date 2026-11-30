package docker

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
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
		return "", "", fmt.Errorf("docker: create egress network: %w", err)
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

// installEgressChain builds the default-deny egress chain in the
// anchor's network namespace, which the workload shares (D4). Docker's
// embedded DNS on 127.0.0.11 rides loopback and stays reachable; each
// allowlisted host is resolved once and permitted by address; under
// AllowPrivate the private ranges pass, under DenyPrivate they fall to
// the default deny, matching std/egress. The whole installation runs
// through the private administration runner against the anchor only and
// is bounded by a fresh adminTimeout per administration operation,
// independently of the workload policy. The chain requires iptables
// already present in the base image; setup installs no packages.
func (w *workspace) installEgressChain(ctx context.Context) error {
	out, err := w.adminExec(ctx, "sh", "-c", "command -v iptables")
	if err != nil {
		// An administration transport failure fails the setup closed
		// too: an unprobed anchor proves nothing about enforcement.
		return fmt.Errorf("docker: probe iptables: %w", err)
	}
	if out.ExitCode != 0 {
		return fmt.Errorf("docker: base image %s lacks iptables", w.baseImage)
	}
	w.egressAllowIPs = w.resolveAllowInside(ctx)
	w.egressResolvers = w.workloadResolvers(ctx)
	for _, cmd := range w.egressRules() {
		if _, err := w.adminRun(ctx, "sh", "-c", cmd); err != nil {
			return fmt.Errorf("docker: egress rule %q: %w", cmd, err)
		}
	}
	return nil
}

// egressRules returns the iptables commands building the chain for this
// workspace's policy. The order is the match order: loopback, the IPv4
// link-local denial, the private-range decision, the allowlist, the
// resolvers, then the counted deny.
func (w *workspace) egressRules() []string {
	p := w.policy.Egress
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
	if p.PrivateRanges == types.AllowPrivate {
		for _, cidr := range privateCIDRs {
			cmds = append(cmds, fmt.Sprintf("iptables -A %s -d %s -j ACCEPT", egressChain, cidr))
		}
	}
	for _, ip := range w.egressAllowIPs {
		cmds = append(cmds, fmt.Sprintf("iptables -A %s -d %s -j ACCEPT", egressChain, ip))
	}
	for _, ip := range w.egressResolvers {
		cmds = append(cmds, fmt.Sprintf("iptables -A %s -d %s -p udp --dport 53 -j ACCEPT", egressChain, ip))
		cmds = append(cmds, fmt.Sprintf("iptables -A %s -d %s -p tcp --dport 53 -j ACCEPT", egressChain, ip))
	}
	cmds = append(cmds, fmt.Sprintf("iptables -A %s -j %s", egressChain, egressDenyChain))
	return cmds
}

// linkLocalCIDR is the IPv4 link-local range, denied ahead of every ACCEPT.
const linkLocalCIDR = "169.254.0.0/16"

// privateCIDRs are the private ranges AllowPrivate admits, matching
// std/egress's RFC 1918 and shared-address rules; link-local is denied
// separately because no policy admits it.
var privateCIDRs = []string{
	"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10",
}

// resolveAllowInside resolves the literal allow entries with the
// container's own resolver, so the chain permits the addresses the
// container itself dial. Wildcard entries resolve to nothing and so
// permit nothing at the network layer; the deny stays default. Resolved
// addresses the shared types.DeniedAddress refuses are dropped under
// DenyPrivate, matching std/egress.
func (w *workspace) resolveAllowInside(ctx context.Context) []string {
	var resolved []net.IP
	for _, pattern := range w.policy.Egress.Allow {
		host := pattern
		if i := strings.LastIndex(pattern, ":"); i >= 0 {
			host = pattern[:i]
		}
		if strings.ContainsAny(host, "*?[") {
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
				resolved = append(resolved, ip)
			}
		}
	}
	return permittedAllowIPs(resolved, w.policy.Egress.PrivateRanges)
}

// permittedAllowIPs filters the addresses the allowlist resolved to the
// ones the chain may accept: the OUTPUT filter chain is IPv4, so IPv6
// answers fall to the default deny, and types.DeniedAddress drops the
// ranges std/egress refuses, so a hostname resolving into CGNAT or
// private space never earns an ACCEPT rule.
func permittedAllowIPs(ips []net.IP, ranges types.PrivateRanges) []string {
	var out []string
	for _, ip := range ips {
		if ip.To4() == nil || types.DeniedAddress(ip, ranges) {
			continue
		}
		out = append(out, ip.String())
	}
	return out
}

// workloadResolvers reads the workload's own /etc/resolv.conf through
// the archive API so the chain can permit the resolver the container
// actually uses. Docker's embedded DNS is 127.0.0.11 on loopback and
// already passes the loopback rule; Podman's resolver is the network
// gateway, which the loopback-only rule would drop. Any read or parse
// failure returns nil and changes nothing, keeping Docker's behaviour
// exactly as before.
func (w *workspace) workloadResolvers(ctx context.Context) []string {
	res, err := w.api.CopyFromContainer(ctx, w.containerID, client.CopyFromContainerOptions{
		SourcePath: "/etc/resolv.conf",
	})
	if err != nil {
		return nil
	}
	defer res.Content.Close()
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

// parseResolvers extracts the unique IPv4 nameserver addresses from a
// resolv.conf stream. A multicast resolver earns no ACCEPT rule under
// DenyPrivate, matching the policy layer's refusal; unicast resolvers
// stay in both modes because the Podman gateway is a private address
// that must keep answering under DenyPrivate.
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
		if ip == nil || ip.To4() == nil || seen[fields[1]] {
			continue
		}
		if ip.IsMulticast() && ranges == types.DenyPrivate {
			continue
		}
		seen[fields[1]] = true
		resolvers = append(resolvers, fields[1])
	}
	return resolvers
}

// dialFailureMarkers are the stderr signatures of a connect refused at
// the network layer, used on the NetworkMode "none" path where no
// netfilter counter exists.
var dialFailureMarkers = []string{
	"dial failed",
	"bad address", "name resolution", "network unreachable",
	"no route to host", "connection refused", "timed out", "try again",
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
		out, err := w.adminRun(ctx, "iptables", "-L", egressDenyChain, "-vnx")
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
	// target field is DROP.
	for _, line := range strings.Split(string(out), "\n") {
		lineFields := strings.Fields(line)
		if len(lineFields) >= 3 && lineFields[2] == "DROP" {
			if _, err := fmt.Sscanf(lineFields[0], "%d", &dropped); err != nil {
				return
			}
			break
		}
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
