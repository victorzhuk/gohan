package e2b

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const defaultAPIURL = "https://api.e2b.app"

// ErrNoCredential reports that no E2B API credential is configured.
var ErrNoCredential = errors.New("gohan/e2b: no API credential configured")

// ErrNoTemplate reports that no sandbox template is configured for a
// fresh open.
var ErrNoTemplate = errors.New("gohan/e2b: no sandbox template configured")

// ErrUnauthorized reports a 401 from the E2B control plane.
var ErrUnauthorized = errors.New("gohan/e2b: unauthorized")

// ErrNotFound reports a 404 from the E2B control plane.
var ErrNotFound = errors.New("gohan/e2b: not found")

// ErrConflict reports a 409 from the E2B control plane.
var ErrConflict = errors.New("gohan/e2b: conflict")

type config struct {
	apiKey        string
	apiURL        string
	sandboxDomain string
	template      string
}

// Option configures the E2B sandbox adapter.
type Option func(*config)

// WithAPIKey sets the E2B API credential.
func WithAPIKey(key string) Option {
	return func(c *config) { c.apiKey = key }
}

// WithAPIURL sets the E2B control-plane base URL.
func WithAPIURL(u string) Option {
	return func(c *config) { c.apiURL = u }
}

// WithTemplate sets the sandbox template fresh opens create from.
func WithTemplate(t string) Option {
	return func(c *config) { c.template = t }
}

// WithSandboxDomain sets the domain sandboxes are reachable under.
func WithSandboxDomain(d string) Option {
	return func(c *config) { c.sandboxDomain = d }
}

func newConfig(opts ...Option) (config, error) {
	cfg := config{
		apiKey:        os.Getenv("E2B_API_KEY"),
		apiURL:        os.Getenv("E2B_API_URL"),
		sandboxDomain: os.Getenv("E2B_SANDBOX_URL"),
	}
	if cfg.sandboxDomain == "" {
		cfg.sandboxDomain = os.Getenv("E2B_DOMAIN")
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	if cfg.apiURL == "" {
		cfg.apiURL = defaultAPIURL
	}
	if cfg.apiKey == "" {
		return config{}, ErrNoCredential
	}
	return cfg, nil
}

type client struct {
	baseURL string
	apiKey  string
	http    *http.Client
}

func newClient(c config) *client {
	return &client{
		baseURL: c.apiURL,
		apiKey:  c.apiKey,
		http: &http.Client{
			Timeout:       30 * time.Second,
			CheckRedirect: checkRedirect,
		},
	}
}

// checkRedirect refuses cross-host redirects and same-host HTTPS to HTTP
// downgrades so credential headers never cross to another origin.
func checkRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("gohan/e2b: stopped after 10 redirects")
	}
	prev := via[len(via)-1]
	if !strings.EqualFold(req.URL.Host, prev.URL.Host) {
		return fmt.Errorf("gohan/e2b: refusing cross-host redirect to %s", req.URL.Host)
	}
	if prev.URL.Scheme == "https" && req.URL.Scheme != "https" {
		return fmt.Errorf("gohan/e2b: refusing HTTPS downgrade redirect to %s", req.URL.Scheme)
	}
	return nil
}

// redirectClient returns an HTTP client that enforces checkRedirect.
func redirectClient(hc *http.Client) *http.Client {
	if hc == nil {
		return &http.Client{CheckRedirect: checkRedirect}
	}
	if hc.CheckRedirect != nil {
		return hc
	}
	clone := *hc
	clone.CheckRedirect = checkRedirect
	return &clone
}

type networkConfig struct {
	AllowInternetAccess *bool    `json:"allow_internet_access,omitempty"`
	AllowOut            []string `json:"allowOut,omitempty"`
	DenyOut             []string `json:"denyOut,omitempty"`
}

type createRequest struct {
	TemplateID          string            `json:"templateID"`
	Metadata            map[string]string `json:"metadata,omitempty"`
	Network             *networkConfig    `json:"network,omitempty"`
	AllowInternetAccess *bool             `json:"allow_internet_access,omitempty"`
}

type sandboxInfo struct {
	SandboxID       string `json:"sandboxID"`
	SandboxDomain   string `json:"sandboxDomain,omitempty"`
	EnvdAccessToken string `json:"envdAccessToken,omitempty"`
	Domain          string `json:"domain,omitempty"`
}

type snapshotInfo struct {
	SnapshotID string `json:"snapshotID"`
}

type sandboxRow struct {
	SandboxID string            `json:"sandboxID"`
	State     string            `json:"state"`
	Metadata  map[string]string `json:"metadata"`
}

type listPage struct {
	Sandboxes []sandboxRow `json:"sandboxes"`
	NextToken string       `json:"nextToken"`
}

func (c *client) do(ctx context.Context, call, method, path string, body any) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return nil, fmt.Errorf("gohan/e2b: %s: %w", call, err)
		}
		r = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, r)
	if err != nil {
		return nil, fmt.Errorf("gohan/e2b: %s: %w", call, err)
	}
	req.Header.Set("X-API-Key", c.apiKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := redirectClient(c.http).Do(req)
	if err != nil {
		return nil, fmt.Errorf("gohan/e2b: %s: %w", call, err)
	}
	return resp, nil
}

func statusErr(call string, status int) error {
	switch status {
	case http.StatusUnauthorized:
		return fmt.Errorf("gohan/e2b: %s: %w", call, ErrUnauthorized)
	case http.StatusNotFound:
		return fmt.Errorf("gohan/e2b: %s: %w", call, ErrNotFound)
	case http.StatusConflict:
		return fmt.Errorf("gohan/e2b: %s: %w", call, ErrConflict)
	}
	return fmt.Errorf("gohan/e2b: %s: unexpected status %d", call, status)
}

// drainLimit bounds what an ignored response may make the client read before the body closes.
const drainLimit = 64 << 10

func drainBody(r io.Reader) {
	drainRemaining(r, 0)
}

func drainRemaining(r io.Reader, already int64) {
	if already >= drainLimit {
		return
	}
	_, _ = io.CopyN(io.Discard, r, drainLimit-already)
}

func (c *client) call(ctx context.Context, call, method, path string, in, out any) error {
	resp, err := c.do(ctx, call, method, path, in)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		drainBody(resp.Body)
		return statusErr(call, resp.StatusCode)
	}
	if out == nil {
		drainBody(resp.Body)
		return nil
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		return fmt.Errorf("gohan/e2b: %s: %w", call, err)
	}
	return nil
}

func (c *client) create(ctx context.Context, req createRequest) (sandboxInfo, error) {
	var info sandboxInfo
	if err := c.call(ctx, "create", http.MethodPost, "/v2/sandboxes", req, &info); err != nil {
		return sandboxInfo{}, err
	}
	return info, nil
}

func (c *client) connect(ctx context.Context, id string) (sandboxInfo, error) {
	var info sandboxInfo
	if err := c.call(ctx, "connect", http.MethodPost, "/v2/sandboxes/"+url.PathEscape(id)+"/connect", nil, &info); err != nil {
		return sandboxInfo{}, err
	}
	return info, nil
}

func (c *client) pause(ctx context.Context, id string) error {
	return c.call(ctx, "pause", http.MethodPost, "/sandboxes/"+url.PathEscape(id)+"/pause", nil, nil)
}

func (c *client) snapshot(ctx context.Context, id string) (snapshotInfo, error) {
	var info snapshotInfo
	if err := c.call(ctx, "snapshot", http.MethodPost, "/sandboxes/"+url.PathEscape(id)+"/snapshots", struct{}{}, &info); err != nil {
		return snapshotInfo{}, err
	}
	return info, nil
}

func (c *client) kill(ctx context.Context, id string) error {
	return c.call(ctx, "kill", http.MethodDelete, "/sandboxes/"+url.PathEscape(id), nil, nil)
}

func (c *client) list(ctx context.Context, state, nextToken string) (listPage, error) {
	q := url.Values{}
	q.Set("limit", "100")
	if state != "" {
		q.Set("state", state)
	}
	if nextToken != "" {
		q.Set("nextToken", nextToken)
	}
	var page listPage
	if err := c.call(ctx, "list", http.MethodGet, "/sandboxes?"+q.Encode(), nil, &page); err != nil {
		return listPage{}, err
	}
	return page, nil
}

func (c *client) setNetwork(ctx context.Context, id string, n networkConfig) error {
	return c.call(ctx, "set network", http.MethodPut, "/sandboxes/"+url.PathEscape(id)+"/network", n, nil)
}
