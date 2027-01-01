package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// compactKeys is the credential stub of the compactor tests.
type compactKeys struct{}

func (compactKeys) ProviderKey(context.Context, string, string) (types.ProviderCredential, error) {
	return types.ProviderCredential{Token: "k"}, nil
}

// compactTransport is the stub transport of the compactor tests: it records
// the request and answers with a fixed body.
type compactTransport struct {
	status int
	body   string

	gotPath string
	gotBody []byte
}

func (t *compactTransport) Do(r *http.Request) (*http.Response, error) {
	t.gotPath = r.URL.Path
	t.gotBody, _ = io.ReadAll(r.Body)
	return &http.Response{
		StatusCode: t.status,
		Body:       io.NopCloser(strings.NewReader(t.body)),
		Header:     http.Header{},
	}, nil
}

func opaqueTestProfile(mode types.CompactionMode) types.ModelProfile {
	return types.ModelProfile{
		Name:          "oai-opaque",
		Version:       "oai-x",
		ContextWindow: 128,
		Caps: types.Caps{
			Streaming:  true,
			Compaction: mode,
			Fidelity: map[types.BlockKind]types.Fidelity{
				types.KindText:       types.Preserved,
				types.KindToolUse:    types.Preserved,
				types.KindToolResult: types.Preserved,
			},
		},
	}
}

const compactItem = `{"type":"item","encrypted_content":"Zm9vYmFy"}`

const compactOutput = `[{"type":"compaction","encrypted_content":"Zm9vYmFy"}]`

const compactReply = `{"id":"resp_1","output":` + compactOutput + `}`

type compactKeySource struct {
	id, token string
	byTenant  map[string]types.ProviderCredential
	errs      map[string]error
	calls     []string
	validate  error
}

func (k *compactKeySource) ProviderKey(_ context.Context, _, tenant string) (types.ProviderCredential, error) {
	k.calls = append(k.calls, tenant)
	if err, ok := k.errs[tenant]; ok {
		return types.ProviderCredential{}, err
	}
	if cred, ok := k.byTenant[tenant]; ok {
		return cred, nil
	}
	return types.ProviderCredential{ID: k.id, Token: k.token}, nil
}

func (k *compactKeySource) Validate(context.Context, string, types.ProviderCredential) error {
	return k.validate
}

func TestProviderCompact(t *testing.T) {
	history := stores.History{
		Version: 4,
		Messages: []types.Message{
			{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "one"}}},
			{Role: types.RoleAssistant, Blocks: []types.Block{types.Text{Text: "two"}}},
		},
	}

	t.Run("model.compaction-wire-compatible", func(t *testing.T) {
		tr := &compactTransport{status: 200, body: compactReply}
		cfg := Config{Endpoint: "https://api.test/v1", Profile: opaqueTestProfile(types.CompactionOpaqueCap), Transport: tr, Keys: compactKeys{}}
		c, err := NewProviderCompact(cfg)
		if err != nil {
			t.Fatalf("constructor: %v", err)
		}
		comp, err := c.Compact(context.Background(), history, cfg.Profile)
		if err != nil {
			t.Fatalf("compact: %v", err)
		}
		if comp.Kind != types.CompactionOpaque || comp.CoversUpTo != 4 || comp.Model != "oai-opaque" {
			t.Fatalf("compaction %+v: want opaque kind, cover 4, bound to oai-opaque", comp)
		}
		if comp.Opaque.Provider != "oai-opaque" {
			t.Fatalf("opaque provider %q: want the endpoint identity", comp.Opaque.Provider)
		}
		item, ok := comp.Opaque.Value.(json.RawMessage)
		if !ok || string(item) != compactOutput {
			t.Fatalf("opaque value %v: want the output items verbatim", comp.Opaque.Value)
		}
		if tr.gotPath != "/v1/responses/compact" {
			t.Fatalf("compact path %q: want the compact primitive", tr.gotPath)
		}
		var sent map[string]json.RawMessage
		if err := json.Unmarshal(tr.gotBody, &sent); err != nil {
			t.Fatalf("decode compact request: %v", err)
		}
		if _, ok := sent["messages"]; ok {
			t.Fatalf("compact request %s carries chat messages, want Responses input", tr.gotBody)
		}
		if _, ok := sent["input"]; !ok {
			t.Fatalf("compact request %s carries no Responses input", tr.gotBody)
		}
	})

	t.Run("replays-output-items", func(t *testing.T) {
		p, err := New(Config{
			Profile:   opaqueTestProfile(types.CompactionOpaqueCap),
			Endpoint:  "https://api.test/v1",
			Transport: &compactTransport{status: 200},
			Keys:      compactKeys{},
		})
		if err != nil {
			t.Fatalf("provider: %v", err)
		}
		req := types.ModelRequest{Messages: []types.Message{
			{Role: types.RoleAssistant, Blocks: []types.Block{types.Compaction{
				Kind: types.CompactionOpaque, CoversUpTo: 1, Model: "oai-opaque",
				Opaque: types.Raw{Provider: "oai-opaque", Value: json.RawMessage(compactOutput)},
			}}},
		}}
		body, err := p.assembleBody(t.Context(), req)
		if err != nil {
			t.Fatalf("assemble: %v", err)
		}
		payload, err := marshalBody(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		sent, _ := io.ReadAll(payload)
		if !bytes.Contains(sent, []byte(`{"type":"compaction","encrypted_content":"Zm9vYmFy"}`)) {
			t.Fatalf("request %s: want the output item byte-identical", sent)
		}
	})

	t.Run("refuses-unsupported-endpoint", func(t *testing.T) {
		_, err := NewProviderCompact(Config{
			Endpoint: "https://api.test/v1/chat/completions",
			Profile:  opaqueTestProfile(types.CompactionOpaqueCap),
			Keys:     compactKeys{},
		})
		if err == nil || !strings.Contains(err.Error(), "chat/completions") {
			t.Fatalf("constructor error %v: want the unsupported endpoint refused", err)
		}
	})

	t.Run("refuses-tenant-key-without-principal", func(t *testing.T) {
		profile := opaqueTestProfile(types.CompactionOpaqueCap)
		profile.Keys = types.TenantKey
		keys := &compactKeySource{id: "k", token: "tok"}
		tr := &compactTransport{status: 200, body: compactReply}
		c, err := NewProviderCompact(Config{Endpoint: "https://api.test/v1", Profile: profile, Transport: tr, Keys: keys})
		if err != nil {
			t.Fatalf("constructor: %v", err)
		}
		if _, err := c.Compact(context.Background(), history, profile); err == nil || !errors.Is(err, types.ErrNoPrincipal) {
			t.Fatalf("compact without a principal = %v, want ErrNoPrincipal", err)
		}
		ctx := types.WithPrincipal(context.Background(), types.Principal{Subject: "u1"})
		if _, err := c.Compact(ctx, history, profile); err == nil || !errors.Is(err, types.ErrNoPrincipal) {
			t.Fatalf("compact with an empty tenant = %v, want ErrNoPrincipal", err)
		}
		if len(keys.calls) != 0 || tr.gotPath != "" {
			t.Fatalf("key lookups %v path %q, want none before the closed refusal", keys.calls, tr.gotPath)
		}
		ctx = types.WithPrincipal(context.Background(), types.Principal{Subject: "u1", Tenant: "tenant-a"})
		if _, err := c.Compact(ctx, history, profile); err != nil {
			t.Fatalf("compact with a tenant principal: %v", err)
		}
		if len(keys.calls) != 1 || keys.calls[0] != "tenant-a" {
			t.Fatalf("key lookups %v, want the tenant credential", keys.calls)
		}
	})

	t.Run("validates-resolved-credential", func(t *testing.T) {
		keys := &compactKeySource{id: "k", token: "tok", validate: errors.New("credential revoked")}
		tr := &compactTransport{status: 200, body: compactReply}
		profile := opaqueTestProfile(types.CompactionOpaqueCap)
		c, err := NewProviderCompact(Config{Endpoint: "https://api.test/v1", Profile: profile, Transport: tr, Keys: keys})
		if err != nil {
			t.Fatalf("constructor: %v", err)
		}
		if _, err := c.Compact(context.Background(), history, profile); err == nil || !strings.Contains(err.Error(), "credential revoked") {
			t.Fatalf("compact error %v, want the validation failure", err)
		}
		if tr.gotPath != "" {
			t.Fatalf("transport path %q, want no send behind a rejected credential", tr.gotPath)
		}
	})

	t.Run("refuses-redirects", func(t *testing.T) {
		var targetHits atomic.Int64
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			targetHits.Add(1)
			_, _ = io.WriteString(w, compactReply)
		}))
		defer target.Close()
		source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL, http.StatusFound)
		}))
		defer source.Close()
		profile := opaqueTestProfile(types.CompactionOpaqueCap)
		c, err := NewProviderCompact(Config{Endpoint: source.URL, Profile: profile, Transport: source.Client(), Keys: compactKeys{}})
		if err != nil {
			t.Fatalf("constructor: %v", err)
		}
		if _, err := c.Compact(context.Background(), history, profile); err == nil || !strings.Contains(err.Error(), "302") {
			t.Fatalf("compact error %v, want the redirect status reported", err)
		}
		if targetHits.Load() != 0 {
			t.Fatalf("redirect target received %d requests, want 0", targetHits.Load())
		}
	})

	t.Run("refuses-unserved-mode", func(t *testing.T) {
		for _, mode := range []types.CompactionMode{types.CompactionNone, types.CompactionTextCap} {
			cfg := Config{Endpoint: "https://api.test/v1", Profile: opaqueTestProfile(mode), Transport: &compactTransport{status: 200}, Keys: compactKeys{}}
			c, err := NewProviderCompact(cfg)
			if err != nil {
				t.Fatalf("constructor: %v", err)
			}
			_, err = c.Compact(context.Background(), history, cfg.Profile)
			if err == nil {
				t.Fatalf("mode %d: want a refusal", mode)
			}
			if !strings.Contains(err.Error(), "oai-opaque") {
				t.Fatalf("err %v: want the refusal to name the profile", err)
			}
		}
	})

	t.Run("opaque-item-passes-through-byte-identically", func(t *testing.T) {
		p, err := New(Config{
			Profile:   opaqueTestProfile(types.CompactionOpaqueCap),
			Endpoint:  "https://api.test/v1",
			Transport: &compactTransport{status: 200},
			Keys:      compactKeys{},
		})
		if err != nil {
			t.Fatalf("provider: %v", err)
		}
		req := types.ModelRequest{Messages: []types.Message{
			{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "tail"}}},
			{Role: types.RoleAssistant, Blocks: []types.Block{types.Compaction{
				Kind: types.CompactionOpaque, CoversUpTo: 1, Model: "oai-opaque",
				Opaque: types.Raw{Provider: "oai-opaque", Value: json.RawMessage(compactItem)},
			}}},
		}}
		body, err := p.assembleBody(t.Context(), req)
		if err != nil {
			t.Fatalf("assemble: %v", err)
		}
		payload, err := marshalBody(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		sent, _ := io.ReadAll(payload)
		if !bytes.Contains(sent, []byte(compactItem)) {
			t.Fatalf("request %s: want the opaque item byte-identical", sent)
		}
	})

	t.Run("foreign-opaque-item-is-not-encoded", func(t *testing.T) {
		p, err := New(Config{
			Profile:   opaqueTestProfile(types.CompactionOpaqueCap),
			Endpoint:  "https://api.test/v1",
			Transport: &compactTransport{status: 200},
			Keys:      compactKeys{},
		})
		if err != nil {
			t.Fatalf("provider: %v", err)
		}
		req := types.ModelRequest{Messages: []types.Message{
			{Role: types.RoleAssistant, Blocks: []types.Block{types.Compaction{
				Kind: types.CompactionOpaque, Model: "other",
				Opaque: types.Raw{Provider: "other", Value: json.RawMessage(compactItem)},
			}}},
		}}
		body, err := p.assembleBody(t.Context(), req)
		if err != nil {
			t.Fatalf("assemble: %v", err)
		}
		payload, err := marshalBody(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		sent, _ := io.ReadAll(payload)
		if bytes.Contains(sent, []byte("encrypted_content")) {
			t.Fatalf("request %s: want no foreign opaque item", sent)
		}
	})
}
