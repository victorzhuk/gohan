// Package egress builds policy-checked HTTP clients. A client's time limit
// covers the whole response including the body read; the per-request transport
// and the limit are released exactly once when the body ends.
package egress

import (
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

type config struct {
	proxy   *url.URL
	timeout time.Duration
}

type Option func(*config)

var ErrEgressProxyUnsupported = errors.New("egress proxy scheme is unsupported")

var resolveHost = func(ctx context.Context, host string) ([]net.IPAddr, error) {
	return net.DefaultResolver.LookupIPAddr(ctx, host)
}

var dialAddress = (&net.Dialer{}).DialContext

func WithProxy(proxyURL *url.URL) Option {
	return func(c *config) { c.proxy = proxyURL }
}

func WithTimeout(d time.Duration) Option {
	return func(c *config) { c.timeout = d }
}

func Client(p types.EgressPolicy, opts ...Option) *http.Client {

	var c config
	for _, opt := range opts {
		opt(&c)
	}
	p = normalize(p)
	if p.Timeout > 0 {
		c.timeout = p.Timeout
	}
	tr := &transport{policy: p, cfg: c}
	client := &http.Client{Transport: tr}
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) > p.MaxRedirects {
			return tr.denied(req.Context(), req.URL, "redirect limit exceeded")
		}
		if crossOrigin(via, req) {
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
		}
		if err := tr.validate(req.Context(), req.URL); err != nil {
			return err
		}
		return tr.checkRedirectDeadline(req)
	}
	return client
}

// crossOrigin reports whether any hop in the redirect chain changed origin
// from via[0].URL. Comparing every hop catches a chain that leaves the origin
// and later returns to it.
func crossOrigin(via []*http.Request, req *http.Request) bool {
	if len(via) == 0 {
		return false
	}
	origin := via[0].URL
	if !sameOriginEndpoint(origin, req.URL) {
		return true
	}
	for _, hop := range via[1:] {
		if !sameOriginEndpoint(origin, hop.URL) {
			return true
		}
	}
	return false
}

// sameOriginEndpoint reports whether two URLs share scheme, hostname and
// effective port. Credentials never cross an endpoint change, so an https to
// http downgrade on the same host counts as a change.
func sameOriginEndpoint(a, b *url.URL) bool {
	return strings.EqualFold(a.Scheme, b.Scheme) &&
		strings.EqualFold(a.Hostname(), b.Hostname()) &&
		effectivePort(a) == effectivePort(b)
}

func effectivePort(u *url.URL) string {
	if port := u.Port(); port != "" {
		return port
	}
	if strings.EqualFold(u.Scheme, "https") {
		return "443"
	}
	return "80"
}

type chainStartKey struct{}

type chainCancelKey struct{}

func (t *transport) checkRedirectDeadline(req *http.Request) error {
	if t.cfg.timeout <= 0 {
		return nil
	}
	start := time.Now()
	if req.Response != nil && req.Response.Request != nil {
		if stamped, ok := req.Response.Request.Context().Value(chainStartKey{}).(time.Time); ok {
			start = stamped
		}
	}
	remaining := time.Until(start.Add(t.cfg.timeout))
	if remaining <= 0 {
		return t.denied(req.Context(), req.URL, "timeout")
	}
	ctx, cancel := context.WithTimeout(req.Context(), remaining)
	ctx = context.WithValue(ctx, chainStartKey{}, start)
	ctx = context.WithValue(ctx, chainCancelKey{}, cancel)
	*req = *req.WithContext(ctx)
	return nil
}

// normalize applies the defaults every policy consumer shares: https as
// the scheme floor, DenyPrivate unless explicitly allowed, and the
// redirect and byte caps.
func normalize(p types.EgressPolicy) types.EgressPolicy {
	if len(p.Schemes) == 0 {
		p.Schemes = []string{"https"}
	}
	if p.PrivateRanges != types.AllowPrivate {
		p.PrivateRanges = types.DenyPrivate
	}
	if p.MaxRedirects <= 0 {
		p.MaxRedirects = 3
	}
	if p.MaxBytes <= 0 {
		p.MaxBytes = 8 << 20
	}
	return p
}

// CheckURL reports whether u passes policy p: allowed scheme, host allow list
// and every resolved address. A delivery boundary applies it before handing a
// caller-supplied URL to an HTTP client. A non-empty Allow keeps the Client
// semantics: the host must match the list. An empty Allow means the gate
// carries no allow list: every host is eligible and only the resolved-address
// rules decide, while Client with an empty Allow still refuses every host.
func CheckURL(ctx context.Context, p types.EgressPolicy, u *url.URL) error {
	t := transport{policy: normalize(p), gate: true}
	_, err := t.validatedIPs(ctx, u)
	return err
}

type transport struct {
	policy types.EgressPolicy
	cfg    config
	// gate marks a transport built by CheckURL: it checks a caller-supplied
	// URL for a delivery boundary, not a client dispatch, so an empty Allow
	// means "no allow list" instead of "refuse every host".
	gate bool
}

// RoundTrip resolves and checks the host once, dials the checked address, and
// returns a body whose lifetime carries the policy time limit: the limit ends
// when the body ends, and the per-response release runs exactly once on the
// first terminal read, the first Close, or an early return before a response.
func (t *transport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	start, ok := ctx.Value(chainStartKey{}).(time.Time)
	if !ok {
		start = time.Now()
	}
	chainCancel, _ := ctx.Value(chainCancelKey{}).(context.CancelFunc)
	var cancel context.CancelFunc
	if t.cfg.timeout > 0 {
		deadline := start.Add(t.cfg.timeout)
		if existing, has := ctx.Deadline(); !has || existing.After(deadline) {
			remaining := time.Until(deadline)
			if remaining <= 0 {
				if chainCancel != nil {
					chainCancel()
				}
				return nil, t.denied(ctx, req.URL, "timeout")
			}
			ctx, cancel = context.WithDeadline(ctx, deadline)
			req = req.WithContext(ctx)
		}
	}
	scheme := strings.ToLower(req.URL.Scheme)
	base := &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}}
	release := func() {
		base.CloseIdleConnections()
		if cancel != nil {
			cancel()
		}
		if chainCancel != nil {
			chainCancel()
		}
	}
	ips, err := t.validatedIPs(ctx, req.URL)
	if err != nil {
		release()
		return nil, err
	}
	original := req
	port := req.URL.Port()
	if port == "" {
		port = "443"
		if scheme == "http" {
			port = "80"
		}
	}
	pinned := net.JoinHostPort(ips[0].IP.String(), port)
	if t.cfg.proxy != nil {
		if t.cfg.proxy.Scheme != "http" && t.cfg.proxy.Scheme != "https" {
			err := errors.Join(t.denied(req.Context(), req.URL, "proxy scheme not supported"), ErrEgressProxyUnsupported)
			release()
			return nil, err
		}
		base.Proxy = http.ProxyURL(t.cfg.proxy)
		base.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
			return t.dialChecked(ctx, network, address, original.URL)
		}
		if t.cfg.proxy.Scheme == "https" {
			proxyName := t.cfg.proxy.Hostname()
			base.DialTLSContext = func(ctx context.Context, network, address string) (net.Conn, error) {
				conn, err := t.dialChecked(ctx, network, address, original.URL)
				if err != nil {
					return nil, err
				}
				tlsConn := tls.Client(conn, &tls.Config{MinVersion: tls.VersionTLS12, ServerName: proxyName})
				if err := tlsConn.HandshakeContext(ctx); err != nil {
					_ = conn.Close()
					return nil, err
				}
				return tlsConn, nil
			}
		}
		if scheme == "https" {
			base.TLSClientConfig.ServerName = req.URL.Hostname()
		}
		req = t.routingClone(ctx, req, pinned)
	} else {
		ip := ips[0].IP
		base.DialContext = func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialAddress(ctx, network, net.JoinHostPort(ip.String(), port))
		}
	}
	resp, err := base.RoundTrip(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(original.Context().Err(), context.DeadlineExceeded) {
			err = t.denied(original.Context(), original.URL, "timeout")
		}
		release()
		return nil, err
	}
	resp.Request = original.WithContext(context.WithValue(original.Context(), chainStartKey{}, start))
	if resp.ContentLength > t.policy.MaxBytes {
		_ = resp.Body.Close()
		release()
		return nil, t.denied(original.Context(), original.URL, "size limit "+strconv.FormatInt(t.policy.MaxBytes, 10))
	}
	resp.Body = &limitedBody{
		ReadCloser: resp.Body,
		limit:      t.policy.MaxBytes,
		release:    release,
		deny: func() error {
			return t.denied(original.Context(), original.URL, "size limit "+strconv.FormatInt(t.policy.MaxBytes, 10))
		},
	}
	return resp, nil
}

func (t *transport) routingClone(ctx context.Context, req *http.Request, pinned string) *http.Request {
	clone := req.Clone(ctx)
	pu := *req.URL
	pu.Host = pinned
	if strings.EqualFold(req.URL.Scheme, "http") {
		target := pu.EscapedPath()
		if !strings.HasPrefix(target, "/") {
			target = "/" + target
		}
		pu.Opaque = "http://" + pu.Host + target
	}
	clone.URL = &pu
	if clone.Host == "" {
		clone.Host = req.URL.Host
	}
	return clone
}

func (t *transport) validate(ctx context.Context, u *url.URL) error {
	return t.validateRedirect(ctx, u)
}

func (t *transport) validateRedirect(ctx context.Context, u *url.URL) error {
	schemeOK := false
	for _, scheme := range t.policy.Schemes {
		if strings.EqualFold(scheme, u.Scheme) {
			schemeOK = true
			break
		}
	}
	if !schemeOK {
		return t.denied(ctx, u, "scheme not allowed")
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return t.denied(ctx, u, "host not allowed")
	}
	port := effectivePort(u)
	if ip := net.ParseIP(host); ip != nil && literalAllowed(host, port, t.policy.Allow) {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && types.DeniedAddress(ip, t.policy.PrivateRanges) {
		return t.denied(ctx, u, addressReason(ip))
	}
	if (t.gate && len(t.policy.Allow) == 0) || hostAllowed(host, port, t.policy.Allow) {
		return nil
	}
	return t.denied(ctx, u, "host not allowed")
}

func addressReason(ip net.IP) string {
	if ip.IsLoopback() {
		return "loopback"
	}
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return "link-local"
	}
	return "private range"
}

func literalAllowed(host, port string, patterns []string) bool {
	return hostAllowed(host, port, patterns)
}

func (t *transport) validatedIPs(ctx context.Context, u *url.URL) ([]net.IPAddr, error) {
	if err := t.validateRedirect(ctx, u); err != nil {
		return nil, err
	}
	host := strings.ToLower(u.Hostname())
	if ip := net.ParseIP(host); ip != nil {
		return []net.IPAddr{{IP: ip}}, nil
	}
	ips, err := resolveHost(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil, t.denied(ctx, u, "host not allowed")
	}
	for _, addr := range ips {
		if types.DeniedAddress(addr.IP, t.policy.PrivateRanges) {
			if literalAllowed(host, effectivePort(u), t.policy.Allow) && net.ParseIP(host) != nil {
				continue
			}
			return nil, t.denied(ctx, u, addressReason(addr.IP))
		}
	}
	return ips, nil
}

func (t *transport) dialChecked(ctx context.Context, network, address string, u *url.URL) (net.Conn, error) {
	host, port, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	ips, err := resolveHost(ctx, host)
	if err != nil || len(ips) == 0 {
		return nil, t.denied(ctx, u, "host not allowed")
	}
	for _, addr := range ips {
		if types.DeniedAddress(addr.IP, t.policy.PrivateRanges) {
			return nil, t.denied(ctx, u, addressReason(addr.IP))
		}
	}
	return dialAddress(ctx, network, net.JoinHostPort(ips[0].IP.String(), port))
}

func hostAllowed(host, port string, patterns []string) bool {
	hostAddr, hostLiteral := literalHost(host)
	for _, pattern := range patterns {
		pHost, pPort := splitHostPattern(pattern)
		if pPort != "" && pPort != port {
			continue
		}
		if hostLiteral {
			if pAddr, ok := literalHost(pHost); ok && pAddr == hostAddr {
				return true
			}
			continue
		}
		if hostPatternMatches(strings.ToLower(pHost), host) {
			return true
		}
	}
	return false
}

func splitHostPattern(pattern string) (host, port string) {
	if ap, err := netip.ParseAddrPort(pattern); err == nil {
		return ap.Addr().String(), strconv.FormatUint(uint64(ap.Port()), 10)
	}
	candidate := pattern
	if strings.HasPrefix(candidate, "[") && strings.HasSuffix(candidate, "]") {
		candidate = candidate[1 : len(candidate)-1]
	}
	if addr, err := netip.ParseAddr(candidate); err == nil {
		return addr.String(), ""
	}
	if i := strings.LastIndex(pattern, ":"); i >= 0 && !strings.Contains(pattern[i+1:], "*") {
		return pattern[:i], pattern[i+1:]
	}
	return pattern, ""
}

func literalHost(host string) (netip.Addr, bool) {
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		host = host[1 : len(host)-1]
	}
	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

// hostPatternMatches reports whether host equals the pattern label for
// label, a `*` label standing for any one label. Any other pattern syntax
// matches nothing, so a malformed pattern can never grant access.
func hostPatternMatches(pattern, host string) bool {
	if strings.ContainsAny(pattern, `?[]\`) {
		return false
	}
	patternLabels, hostLabels := strings.Split(pattern, "."), strings.Split(host, ".")
	if len(patternLabels) != len(hostLabels) {
		return false
	}
	for i, label := range patternLabels {
		if label == "*" {
			continue
		}
		if strings.Contains(label, "*") || !strings.EqualFold(label, hostLabels[i]) {
			return false
		}
	}
	return true
}

func (t *transport) denied(_ context.Context, u *url.URL, reason string) error {
	return types.EgressDenied{URL: u.String(), Reason: reason}
}

type limitedBody struct {
	io.ReadCloser
	limit   int64
	read    int64
	done    bool
	deny    func() error
	release func()
	once    sync.Once
}

// releaseOnce runs the per-response release exactly once. It also closes the
// embedded body on every terminal read result so the caller does not have to
// close the body to release the transport.
func (b *limitedBody) releaseOnce() {
	if b.release != nil {
		b.once.Do(b.release)
	}
}

// Close releases the transport once and closes the underlying body. Repeated
// calls are safe.
func (b *limitedBody) Close() error {
	b.releaseOnce()
	return b.ReadCloser.Close()
}

// Read enforces the byte cap. Any terminal read result, including io.EOF and
// the policy deadline error, closes the underlying body and releases the
// transport before returning the bytes and the original error unchanged.
func (b *limitedBody) Read(p []byte) (int, error) {
	if b.done {
		b.releaseOnce()
		_ = b.ReadCloser.Close()
		return 0, io.EOF
	}
	if b.read >= b.limit {
		var probe [1]byte
		n, err := b.ReadCloser.Read(probe[:])
		if n > 0 {
			b.releaseOnce()
			_ = b.ReadCloser.Close()
			return 0, b.deny()
		}
		if err != nil {
			b.done = true
			b.releaseOnce()
			_ = b.ReadCloser.Close()
		}
		return 0, err
	}
	remaining := b.limit - b.read
	if int64(len(p)) > remaining {
		p = p[:remaining]
	}
	n, err := b.ReadCloser.Read(p)
	b.read += int64(n)
	if err != nil {
		b.done = true
		b.releaseOnce()
		_ = b.ReadCloser.Close()
	}
	return n, err
}
