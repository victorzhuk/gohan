package langfuse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"time"
)

const defaultBaseURL = "https://cloud.langfuse.com/api/public"

// maxResponseBytes caps every response read at the Langfuse payload
// limit, so a misbehaving server cannot exhaust memory.
const maxResponseBytes = 5 << 20

// ErrNoCredential reports that no Langfuse API credential is configured.
var ErrNoCredential = errors.New("gohan/langfuse: no API credential configured")

// ErrUnauthorized reports a 401 or 403 from the Langfuse API.
var ErrUnauthorized = errors.New("gohan/langfuse: unauthorized")

// ErrNotFound reports a 404 from the Langfuse API.
var ErrNotFound = errors.New("gohan/langfuse: not found")

type config struct {
	publicKey string
	secretKey string
	baseURL   string
	label     string
	http      *http.Client
}

// Option configures the Langfuse adapter.
type Option func(*config)

// WithPublicKey sets the Langfuse public key.
func WithPublicKey(key string) Option {
	return func(c *config) { c.publicKey = key }
}

// WithSecretKey sets the Langfuse secret key.
func WithSecretKey(key string) Option {
	return func(c *config) { c.secretKey = key }
}

// WithBaseURL sets the Langfuse API base URL.
func WithBaseURL(u string) Option {
	return func(c *config) { c.baseURL = u }
}

// WithHTTPClient sets the HTTP client every request goes through.
func WithHTTPClient(h *http.Client) Option {
	return func(c *config) { c.http = h }
}

// WithLabel sets the prompt and skill label lookups resolve under.
func WithLabel(label string) Option {
	return func(c *config) { c.label = label }
}

func newConfig(opts ...Option) (config, error) {
	cfg := config{
		publicKey: os.Getenv("LANGFUSE_PUBLIC_KEY"),
		secretKey: os.Getenv("LANGFUSE_SECRET_KEY"),
		baseURL:   os.Getenv("LANGFUSE_BASE_URL"),
	}
	for _, opt := range opts {
		opt(&cfg)
	}
	if cfg.baseURL == "" {
		cfg.baseURL = defaultBaseURL
	}
	if cfg.label == "" {
		cfg.label = "production"
	}
	if cfg.publicKey == "" || cfg.secretKey == "" {
		return config{}, ErrNoCredential
	}
	return cfg, nil
}

type client struct {
	baseURL   string
	publicKey string
	secretKey string
	label     string
	http      *http.Client
}

func newClient(c config) *client {
	httpClient := c.http
	if httpClient == nil {
		httpClient = &http.Client{
			Timeout: 30 * time.Second,
			// A redirect must not replay the credentialed ingestion body
			// to another location.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	return &client{
		baseURL:   c.baseURL,
		publicKey: c.publicKey,
		secretKey: c.secretKey,
		label:     c.label,
		http:      httpClient,
	}
}

// call performs one bounded exchange and returns the status plus the
// response body so 207 ingestion batches stay readable. It maps the
// shared status contract and never retries; the export pipeline owns
// retries and reads stay single-attempt.
func (c *client) call(ctx context.Context, name, method, path string, body any) (int, []byte, error) {
	var r io.Reader
	if body != nil {
		buf, err := json.Marshal(body)
		if err != nil {
			return 0, nil, fmt.Errorf("gohan/langfuse: %s: %w", name, err)
		}
		r = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, r)
	if err != nil {
		return 0, nil, fmt.Errorf("gohan/langfuse: %s: %w", name, err)
	}
	req.SetBasicAuth(c.publicKey, c.secretKey)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return 0, nil, fmt.Errorf("gohan/langfuse: %s: %w", name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return resp.StatusCode, nil, fmt.Errorf("gohan/langfuse: %s: %w", name, err)
	}
	switch resp.StatusCode {
	case http.StatusNotFound:
		return resp.StatusCode, nil, fmt.Errorf("gohan/langfuse: %s: %w", name, ErrNotFound)
	case http.StatusUnauthorized, http.StatusForbidden:
		return resp.StatusCode, nil, fmt.Errorf("gohan/langfuse: %s: %w", name, ErrUnauthorized)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, nil, fmt.Errorf("gohan/langfuse: %s: status %d", name, resp.StatusCode)
	}
	return resp.StatusCode, data, nil
}

func (c *client) get(ctx context.Context, name, path string, out any) error {
	_, data, err := c.call(ctx, name, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("gohan/langfuse: %s: %w", name, err)
	}
	return nil
}

type pageMeta struct {
	Page       int `json:"page"`
	TotalPages int `json:"totalPages"`
}
