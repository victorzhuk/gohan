package e2b

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// envdPort is the envd HTTPS port published by the provider spec.
const envdPort = 49983

// connectFlagPayload marks a Connect envelope carrying a message; connectFlagEndStream
// marks the end-of-stream trailer.
const (
	connectFlagPayload    = 0x00
	connectFlagEndStream  = 0x02
	connectJSONCodec      = "application/connect+json"
	execSignalKill        = "SIGNAL_SIGKILL"
	execProcessService    = "process.Process"
	errNoEnvdEndpointText = "gohan/e2b: no sandbox domain configured"
)

var errNoEnvdEndpoint = errors.New(errNoEnvdEndpointText)

// defaultEnvdTimeout bounds one unary envd call when the caller passes no
// earlier deadline. It matches the control-plane client.
const defaultEnvdTimeout = 30 * time.Second

type envdClient struct {
	base    string
	token   string
	http    *http.Client
	timeout time.Duration
}

// newEnvdClient composes the envd base URL from the sandbox id and its
// domain; a scheme prefix or trailing slash on the domain is provider
// input, not an error.
func newEnvdClient(sandboxID, token, domain string) *envdClient {
	host := domain
	if i := strings.Index(host, "://"); i >= 0 {
		host = host[i+3:]
	}
	host = strings.TrimSuffix(host, "/")
	if host == "" {
		return &envdClient{token: token, http: &http.Client{CheckRedirect: checkRedirect}, timeout: defaultEnvdTimeout}
	}
	return &envdClient{
		base:    "https://" + strconv.Itoa(envdPort) + "-" + sandboxID + "." + host,
		token:   token,
		http:    &http.Client{CheckRedirect: checkRedirect},
		timeout: defaultEnvdTimeout,
	}
}

// callContext bounds one unary call by the client timeout. A zero timeout
// falls back to the default.
func (e *envdClient) callContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, e.callTimeout())
}

func (e *envdClient) callTimeout() time.Duration {
	if e.timeout > 0 {
		return e.timeout
	}
	return defaultEnvdTimeout
}

// cancelOnClose releases the per-call timeout when the caller closes a
// streamed response body.
type cancelOnClose struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (c *cancelOnClose) Close() error {
	err := c.ReadCloser.Close()
	c.cancel()
	return err
}

func (e *envdClient) get(ctx context.Context, path string) (io.ReadCloser, error) {
	if e.base == "" {
		return nil, errNoEnvdEndpoint
	}
	ctx, cancel := e.callContext(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, e.base+"/files?path="+url.QueryEscape(path), nil)
	if err != nil {
		cancel()
		return nil, err
	}
	req.Header.Set("X-Access-Token", e.token)
	resp, err := redirectClient(e.http).Do(req)
	if err != nil {
		cancel()
		return nil, err
	}
	if resp.StatusCode == http.StatusNotFound {
		drainBody(resp.Body)
		_ = resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("gohan/e2b: get %q: %w", path, ErrNotFound)
	}
	if resp.StatusCode != http.StatusOK {
		drainBody(resp.Body)
		_ = resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("gohan/e2b: get %q: unexpected status %d", path, resp.StatusCode)
	}
	return &cancelOnClose{ReadCloser: resp.Body, cancel: cancel}, nil
}

func (e *envdClient) put(ctx context.Context, path string, r io.Reader) error {
	if e.base == "" {
		return errNoEnvdEndpoint
	}
	ctx, cancel := e.callContext(ctx)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.base+"/files?path="+url.QueryEscape(path), r)
	if err != nil {
		return err
	}
	req.Header.Set("X-Access-Token", e.token)
	req.Header.Set("Content-Type", "application/octet-stream")
	resp, err := redirectClient(e.http).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	drainBody(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("gohan/e2b: put %q: unexpected status %d", path, resp.StatusCode)
	}
	return nil
}

type processSelector struct {
	Tag string `json:"tag,omitempty"`
}

type processSpec struct {
	Cmd  string            `json:"cmd"`
	Args []string          `json:"args,omitempty"`
	Envs map[string]string `json:"envs,omitempty"`
	Cwd  string            `json:"cwd,omitempty"`
}

type startRequest struct {
	Process processSpec `json:"process"`
	Stdin   bool        `json:"stdin"`
	Tag     string      `json:"tag"`
}

type sendInputRequest struct {
	Process processSelector `json:"process"`
	Input   struct {
		Stdin []byte `json:"stdin"`
	} `json:"input"`
}

type sendSignalRequest struct {
	Process processSelector `json:"process"`
	Signal  string          `json:"signal"`
}

type closeStdinRequest struct {
	Process processSelector `json:"process"`
}

type startEvent struct {
	Pid int32 `json:"pid"`
}

type dataEvent struct {
	Stdout []byte `json:"stdout,omitempty"`
	Stderr []byte `json:"stderr,omitempty"`
}

type endEvent struct {
	ExitCode int32  `json:"exitCode"`
	Exited   bool   `json:"exited"`
	Status   string `json:"status,omitempty"`
	Error    string `json:"error,omitempty"`
}

type processEvent struct {
	Start     *startEvent `json:"start,omitempty"`
	Data      *dataEvent  `json:"data,omitempty"`
	End       *endEvent   `json:"end,omitempty"`
	Keepalive *struct{}   `json:"keepalive,omitempty"`
}

type startResponse struct {
	Event processEvent `json:"event"`
}

type connectError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type endStreamTrailer struct {
	Error *connectError `json:"error,omitempty"`
}

const maxFrameBytes = 1 << 20

type execStream struct {
	body   io.ReadCloser
	br     *bufio.Reader
	cancel context.CancelCauseFunc
}

// start opens the server-streaming Start call. The request body is one
// Connect envelope; the response body is a sequence of them. The handshake
// is bounded by caller cancellation and the envd client timeout; the body
// then outlives both so the exec loop owns teardown.
func (e *envdClient) start(ctx context.Context, req startRequest) (*execStream, error) {
	if e.base == "" {
		return nil, errNoEnvdEndpoint
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	buf.WriteByte(connectFlagPayload)
	var lenBytes [4]byte
	binary.BigEndian.PutUint32(lenBytes[:], uint32(len(payload)))
	buf.Write(lenBytes[:])
	buf.Write(payload)

	streamCtx, cancel := context.WithCancelCause(context.WithoutCancel(ctx))
	stopCaller := context.AfterFunc(ctx, func() { cancel(ctx.Err()) })
	timer := time.AfterFunc(e.callTimeout(), func() { cancel(context.DeadlineExceeded) })
	httpReq, err := http.NewRequestWithContext(streamCtx, http.MethodPost, e.base+"/"+execProcessService+"/Start", &buf)
	if err != nil {
		stopCaller()
		timer.Stop()
		cancel(err)
		return nil, err
	}
	httpReq.Header.Set("X-Access-Token", e.token)
	httpReq.Header.Set("Content-Type", connectJSONCodec)
	resp, err := redirectClient(e.http).Do(httpReq)
	stopCaller()
	timer.Stop()
	if err != nil {
		cause := context.Cause(streamCtx)
		cancel(err)
		if cause != nil {
			return nil, cause
		}
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		excerpt, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		drainRemaining(resp.Body, int64(len(excerpt)))
		_ = resp.Body.Close()
		cancel(nil)
		return nil, fmt.Errorf("gohan/e2b: exec: Start: unexpected status %d: %s", resp.StatusCode, bytes.TrimSpace(excerpt))
	}
	return &execStream{body: resp.Body, br: bufio.NewReader(resp.Body), cancel: cancel}, nil
}

// next returns the next process event. io.EOF marks a clean
// end-of-stream; any other error is a transport or protocol failure.
func (s *execStream) next() (processEvent, error) {
	var header [5]byte
	if _, err := io.ReadFull(s.br, header[:]); err != nil {
		return processEvent{}, err
	}
	flag := header[0]
	n := binary.BigEndian.Uint32(header[1:])
	if uint64(n) > uint64(maxFrameBytes) {
		return processEvent{}, fmt.Errorf("gohan/e2b: exec: frame length %d exceeds %d", n, maxFrameBytes)
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(s.br, payload); err != nil {
		return processEvent{}, err
	}
	switch flag {
	case connectFlagPayload:
		var res startResponse
		if err := json.Unmarshal(payload, &res); err != nil {
			return processEvent{}, err
		}
		return res.Event, nil
	case connectFlagEndStream:
		var trailer endStreamTrailer
		if len(payload) > 0 {
			if err := json.Unmarshal(payload, &trailer); err != nil {
				return processEvent{}, err
			}
		}
		if trailer.Error != nil {
			return processEvent{}, fmt.Errorf("gohan/e2b: exec: connect error %s: %s", trailer.Error.Code, trailer.Error.Message)
		}
		return processEvent{}, io.EOF
	default:
		return processEvent{}, fmt.Errorf("gohan/e2b: exec: unexpected connect flag 0x%02x", flag)
	}
}

func (s *execStream) close() {
	_ = s.body.Close()
	if s.cancel != nil {
		s.cancel(nil)
	}
}

func (e *envdClient) unary(ctx context.Context, method string, in any) error {
	if e.base == "" {
		return errNoEnvdEndpoint
	}
	ctx, cancel := e.callContext(ctx)
	defer cancel()
	payload, err := json.Marshal(in)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.base+"/"+execProcessService+"/"+method, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("X-Access-Token", e.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := redirectClient(e.http).Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		excerpt, _ := io.ReadAll(io.LimitReader(resp.Body, 256))
		drainRemaining(resp.Body, int64(len(excerpt)))
		return fmt.Errorf("gohan/e2b: exec: %s: unexpected status %d: %s", method, resp.StatusCode, bytes.TrimSpace(excerpt))
	}
	drainBody(resp.Body)
	return nil
}
