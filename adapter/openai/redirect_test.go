package openai_test

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/victorzhuk/gohan/adapter/openai"
	"github.com/victorzhuk/gohan/core/types"
)

func redirectRequest() types.ModelRequest {
	return types.ModelRequest{
		Messages: []types.Message{
			{ID: "redirect", Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "redirect probe"}}},
		},
	}
}

func redirectProvider(t *testing.T, transport openai.Transport, endpoint string) *openai.Provider {
	t.Helper()
	p, err := openai.New(openai.Config{
		Profile: types.ModelProfile{
			Name:    fixtureProfile,
			Version: fixtureVersion,
			Keys:    types.PlatformKey,
			Caps:    proofCaps(nil),
		},
		Keys:      simpleKeys(fixtureKeyID, fixtureToken),
		Transport: transport,
		Endpoint:  endpoint,
	})
	if err != nil {
		t.Fatalf("build provider: %v", err)
	}
	return p
}

func TestGenerateRefusesRedirectsOnCallerClient(t *testing.T) {
	var targetHits atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
	}))
	defer target.Close()

	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer source.Close()

	caller := source.Client()
	p := redirectProvider(t, caller, source.URL)

	err := drainErr(p, redirectRequest())
	var modelErr *types.ModelError
	if !errors.As(err, &modelErr) || modelErr.Status != http.StatusFound {
		t.Fatalf("generate error %#v, want the 302 response reported", err)
	}
	if targetHits.Load() != 0 {
		t.Errorf("redirect target received %d requests, want 0", targetHits.Load())
	}
	if caller.CheckRedirect != nil {
		t.Errorf("caller client CheckRedirect was mutated, want nil on the original")
	}
}

func TestGenerateKeepsCallerRedirectPolicy(t *testing.T) {
	var targetHits atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	}))
	defer target.Close()

	var policyRuns atomic.Int64
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer source.Close()

	caller := source.Client()
	caller.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		policyRuns.Add(1)
		return nil
	}

	p := redirectProvider(t, caller, source.URL)
	if err := drainErr(p, redirectRequest()); err != nil {
		t.Fatalf("generate with an explicit follow policy: %v", err)
	}
	if policyRuns.Load() != 1 {
		t.Errorf("caller redirect policy ran %d times, want 1", policyRuns.Load())
	}
	if targetHits.Load() != 1 {
		t.Errorf("redirect target received %d requests, want 1", targetHits.Load())
	}
}

// wrappingClient embeds a caller client: the provider must treat it as a
// Transport implementation that owns its redirect behavior, not as an
// *http.Client to copy.
type wrappingClient struct {
	*http.Client
}

func TestGenerateWrapperTransportOwnsRedirects(t *testing.T) {
	var targetHits atomic.Int64
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		targetHits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	}))
	defer target.Close()

	var policyRuns atomic.Int64
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	defer source.Close()

	caller := source.Client()
	caller.CheckRedirect = func(_ *http.Request, _ []*http.Request) error {
		policyRuns.Add(1)
		return nil
	}

	p := redirectProvider(t, &wrappingClient{Client: caller}, source.URL)
	if err := drainErr(p, redirectRequest()); err != nil {
		t.Fatalf("generate with a wrapper transport that follows redirects: %v", err)
	}
	if targetHits.Load() != 1 {
		t.Errorf("redirect target received %d requests, want 1: the wrapper owns redirect refusal", targetHits.Load())
	}
	if caller.CheckRedirect == nil {
		t.Errorf("caller client CheckRedirect was mutated, want the caller policy untouched")
	}
}

type redirectingTransport struct{ calls int }

func (t *redirectingTransport) Do(*http.Request) (*http.Response, error) {
	t.calls++
	return &http.Response{
		StatusCode: http.StatusFound,
		Body:       io.NopCloser(strings.NewReader("")),
		Header:     make(http.Header),
	}, nil
}

func TestGenerateLeavesNonClientTransport(t *testing.T) {
	tp := &redirectingTransport{}
	p := redirectProvider(t, tp, "https://api.test/v1")

	err := drainErr(p, redirectRequest())
	var modelErr *types.ModelError
	if !errors.As(err, &modelErr) || modelErr.Status != http.StatusFound {
		t.Fatalf("generate error %#v, want the 302 response reported", err)
	}
	if tp.calls != 1 {
		t.Errorf("transport received %d requests, want 1", tp.calls)
	}
}
