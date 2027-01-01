package openai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"time"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/tokens"
)

// Embed limits are adapter-declared policy: the embeddings endpoint serves
// at most 2048 inputs and 300000 tokens per request, and refuses a single
// input above 8192 tokens.
const (
	EmbedMaxItemsPerRequest  = 2048
	EmbedMaxTokensPerRequest = 300000
	EmbedMaxTokensPerInput   = 8192
)

const maxEmbedResponseBytes = 8 << 20

// EmbedConfig builds a ProviderEmbedder. The profile carries the capability
// decisions; the endpoint and key source carry the deployment specifics.
type EmbedConfig struct {
	Profile   types.ModelProfile
	Endpoint  string
	Transport Transport
	Keys      types.ProviderKeySource
	Tokens    types.TokenEstimator
	Now       func() time.Time
}

// ProviderEmbedder embeds texts with the /embeddings primitive over the same
// endpoint and credential seam the Provider uses. It splits inputs that
// exceed the endpoint limits into sequential sub-batches and reports the
// usage of the sub-batches that completed.
type ProviderEmbedder struct {
	profile   types.ModelProfile
	endpoint  string
	transport Transport
	keys      types.ProviderKeySource
	estimator types.TokenEstimator
	now       func() time.Time
}

var _ types.Embedder = (*ProviderEmbedder)(nil)

// NewEmbedder pins the embedder to the provider configuration. Only the
// profile name and the key source are required: an embeddings endpoint
// serves a profile that streams nothing.
func NewEmbedder(cfg EmbedConfig) (*ProviderEmbedder, error) {
	p := cfg.Profile
	if p.Name == "" {
		return nil, fmt.Errorf("profile %q: embeddings need a profile name", p.Name)
	}
	if cfg.Keys == nil {
		return nil, fmt.Errorf("profile %q has no provider key source", p.Name)
	}
	endpoint := cfg.Endpoint
	if endpoint == "" {
		endpoint = defaultEndpoint
	}
	estimator := cfg.Tokens
	if estimator == nil {
		estimator = tokens.Heuristic
	}
	now := cfg.Now
	if now == nil {
		now = time.Now
	}
	return &ProviderEmbedder{
		profile:   p,
		endpoint:  endpoint,
		transport: refusingTransport(cfg.Transport),
		keys:      cfg.Keys,
		estimator: estimator,
		now:       now,
	}, nil
}

// Profile reports the profile the embedder was built with.
func (e *ProviderEmbedder) Profile() types.ModelProfile { return e.profile }

// Embed sends the request's texts in order. Validation runs before the
// transport; a mid-batch failure stops the run and reports the usage of the
// sub-batches that completed with nil vectors.
func (e *ProviderEmbedder) Embed(ctx context.Context, req types.EmbedRequest) (types.EmbedResponse, error) {
	if err := ctx.Err(); err != nil {
		return types.EmbedResponse{}, context.Cause(ctx)
	}
	if len(req.Texts) == 0 {
		return types.EmbedResponse{}, e.refuse(types.ClassPermanent, "gohan.embed_empty_input",
			"embed request carries no texts")
	}
	if req.Dimensions < 0 || (req.Dimensions != 0 && !slices.Contains(e.profile.Caps.Embed.Dimensions, req.Dimensions)) {
		return types.EmbedResponse{}, e.refuse(types.ClassPermanent, "gohan.embed_dimensions_unsupported",
			fmt.Sprintf("profile %q does not serve %d-dimension vectors", e.profile.Name, req.Dimensions))
	}
	estimates := make([]int, len(req.Texts))
	for i, text := range req.Texts {
		if text == "" {
			return types.EmbedResponse{}, e.refuse(types.ClassPermanent, "gohan.embed_empty_text",
				fmt.Sprintf("input %d is empty", i))
		}
		est := e.estimator.Estimate(embedEstimateRequest(text), e.profile.Caps)
		if est > EmbedMaxTokensPerInput {
			return types.EmbedResponse{}, e.refuse(types.ClassPermanent, "gohan.embed_input_too_large",
				fmt.Sprintf("input %d estimates %d tokens, above the %d-token input cap", i, est, EmbedMaxTokensPerInput))
		}
		estimates[i] = est
	}
	cred, err := e.resolveKey(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return types.EmbedResponse{}, context.Cause(ctx)
		}
		return types.EmbedResponse{}, &types.ModelError{
			Class:    types.ClassPermanent,
			Provider: e.profile.Name,
			Code:     "gohan.embed_key_unresolved",
			Err:      err,
		}
	}
	vectors := make([]types.Embedding, len(req.Texts))
	usage := types.EmbedUsage{KeyID: cred.ID}
	var expected int
	for _, batch := range splitEmbedInput(estimates) {
		if cause := context.Cause(ctx); cause != nil {
			return types.EmbedResponse{Usage: usage}, cause
		}
		served, data, promptTokens, err := e.post(ctx, cred, req.Texts[batch.offset:batch.offset+batch.count], req.Dimensions)
		if err != nil {
			if ctx.Err() != nil {
				return types.EmbedResponse{Usage: usage}, context.Cause(ctx)
			}
			return types.EmbedResponse{Usage: usage}, err
		}
		if cause := context.Cause(ctx); cause != nil {
			return types.EmbedResponse{Usage: usage}, cause
		}
		if served == "" {
			return types.EmbedResponse{Usage: usage}, e.refuse(types.ClassPermanent, "gohan.embed_model_missing",
				"embeddings response carries no model")
		}
		if usage.ModelVersion == "" {
			usage.ModelVersion = served
		} else if served != usage.ModelVersion {
			return types.EmbedResponse{Usage: usage}, redactModelError(e.refuse(types.ClassPermanent, "gohan.embed_model_changed",
				fmt.Sprintf("embeddings response served model %q, request started with %q", served, usage.ModelVersion)), cred.Token)
		}
		if len(data) != batch.count {
			return types.EmbedResponse{Usage: usage}, e.refuse(types.ClassPermanent, "gohan.embed_response_shape",
				fmt.Sprintf("embeddings response carries %d vectors for %d inputs", len(data), batch.count))
		}
		sub, err := e.placeEmbeddings(served, data, batch.count, req.Dimensions, &expected)
		if err != nil {
			return types.EmbedResponse{Usage: usage}, err
		}
		if e.profile.Caps.StrictVersion && e.profile.Version != "" && served != e.profile.Version {
			usage.InputTokens += batchTokens(batch, promptTokens, &usage)
			return types.EmbedResponse{Usage: usage}, &types.ModelError{
				Class:    types.ClassVersionDrift,
				Provider: e.profile.Name,
				Err: fmt.Errorf("served model version %q drifts from pinned profile version %q",
					redactToken(cred.Token, served), e.profile.Version),
			}
		}
		copy(vectors[batch.offset:], sub)
		usage.InputTokens += batchTokens(batch, promptTokens, &usage)
		if cause := context.Cause(ctx); cause != nil {
			return types.EmbedResponse{Usage: usage}, cause
		}
	}
	return types.EmbedResponse{Vectors: vectors, Usage: usage}, nil
}

// batchTokens reports the sub-batch's token count and marks the aggregate
// estimated when the provider reported none; the split estimates stand in
// for a missing usage block.
func batchTokens(batch embedSubBatch, promptTokens int, usage *types.EmbedUsage) int {
	if promptTokens > 0 {
		return promptTokens
	}
	usage.Estimated = true
	return batch.tokens
}

// placeEmbeddings validates one sub-batch's vectors: the indexes must
// permute 0..n-1 and every length must match the call's expected width, the
// request dimensions when pinned, else the first vector's length. The
// returned slice sits in request order regardless of response order.
func (e *ProviderEmbedder) placeEmbeddings(served string, data []wireEmbedding, count, dimensions int, expected *int) ([]types.Embedding, error) {
	seen := make([]bool, count)
	sub := make([]types.Embedding, count)
	for _, item := range data {
		if item.Index == nil {
			return nil, e.refuse(types.ClassPermanent, "gohan.embed_response_shape",
				"embeddings response entry carries no index")
		}
		index := *item.Index
		if index < 0 || index >= count || seen[index] {
			return nil, e.refuse(types.ClassPermanent, "gohan.embed_response_shape",
				fmt.Sprintf("embeddings response index %d is outside 0..%d or repeated", index, count-1))
		}
		seen[index] = true
		width := len(item.Embedding)
		if width == 0 {
			return nil, e.refuse(types.ClassPermanent, "gohan.embed_vector_length",
				fmt.Sprintf("embeddings vector %d carries no dimensions", index))
		}
		if dimensions == 0 && *expected == 0 {
			*expected = width
		}
		want := *expected
		if dimensions != 0 {
			want = dimensions
		}
		if width != want {
			return nil, e.refuse(types.ClassPermanent, "gohan.embed_vector_length",
				fmt.Sprintf("embeddings vector %d carries %d dimensions, want %d", index, width, want))
		}
		sub[index] = types.Embedding{
			Vector:       item.Embedding,
			ModelVersion: served,
			Dimensions:   width,
		}
	}
	for i, ok := range seen {
		if !ok {
			return nil, e.refuse(types.ClassPermanent, "gohan.embed_response_shape",
				fmt.Sprintf("embeddings response misses vector for input %d", i))
		}
	}
	return sub, nil
}

// splitEmbedInput folds input order into greedy sub-batches: one grows
// until the next input would break the item or token cap, then a new one
// starts. A batch at exactly both caps stays whole.
func splitEmbedInput(estimates []int) []embedSubBatch {
	var batches []embedSubBatch
	start, sum := 0, 0
	for i, est := range estimates {
		if i-start == EmbedMaxItemsPerRequest || sum+est > EmbedMaxTokensPerRequest {
			batches = append(batches, embedSubBatch{offset: start, count: i - start, tokens: sum})
			start, sum = i, 0
		}
		sum += est
	}
	return append(batches, embedSubBatch{offset: start, count: len(estimates) - start, tokens: sum})
}

type embedSubBatch struct {
	offset int
	count  int
	tokens int
}

func embedEstimateRequest(text string) types.ModelRequest {
	return types.ModelRequest{
		Messages: []types.Message{{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: text}}}},
	}
}

func (e *ProviderEmbedder) refuse(class types.ErrorClass, code, message string) *types.ModelError {
	return &types.ModelError{
		Class:    class,
		Provider: e.profile.Name,
		Code:     code,
		Err:      errors.New(message),
	}
}

// resolveKey resolves the credential for one embed call. TenantKey fails
// closed before any lookup when the context carries no tenant; under
// TenantOrPlatformKey only a missing tenant key falls back to the platform
// credential.
func (e *ProviderEmbedder) resolveKey(ctx context.Context) (types.ProviderCredential, error) {
	tenant := ""
	if principal, ok := types.PrincipalFrom(ctx); ok {
		tenant = principal.Tenant
	}
	switch e.profile.Keys {
	case types.TenantKey:
		if tenant == "" {
			return types.ProviderCredential{}, fmt.Errorf("profile %q requires a tenant principal with a provider key", e.profile.Name)
		}
		return e.credential(ctx, tenant)
	case types.TenantOrPlatformKey:
		if tenant != "" {
			cred, err := e.keys.ProviderKey(ctx, e.profile.Name, tenant)
			if err == nil {
				return e.validated(ctx, cred)
			}
			if !errors.Is(err, types.ErrNoProviderKey) {
				return types.ProviderCredential{}, fmt.Errorf("resolve provider key: %w", err)
			}
		}
	}
	return e.credential(ctx, "")
}

func (e *ProviderEmbedder) credential(ctx context.Context, tenant string) (types.ProviderCredential, error) {
	cred, err := e.keys.ProviderKey(ctx, e.profile.Name, tenant)
	if err != nil {
		return types.ProviderCredential{}, fmt.Errorf("resolve provider key: %w", err)
	}
	return e.validated(ctx, cred)
}

func (e *ProviderEmbedder) validated(ctx context.Context, cred types.ProviderCredential) (types.ProviderCredential, error) {
	if v, ok := e.keys.(types.ProviderKeyValidator); ok {
		if err := v.Validate(ctx, e.profile.Name, cred); err != nil {
			return types.ProviderCredential{}, fmt.Errorf("validate provider key: %w", err)
		}
	}
	return cred, nil
}

// post sends one sub-batch. The profile's FirstChunk timeout bounds the
// wait for the response; the caller's earlier deadline wins.
func (e *ProviderEmbedder) post(ctx context.Context, cred types.ProviderCredential, texts []string, dimensions int) (string, []wireEmbedding, int, error) {
	callCtx := ctx
	if d := e.profile.Timeout.FirstChunk; d > 0 {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(ctx, d)
		defer cancel()
	}
	body, err := json.Marshal(wireEmbedRequest{
		Model:      e.profile.Version,
		Input:      texts,
		Dimensions: dimensions,
	})
	if err != nil {
		return "", nil, 0, &types.ModelError{
			Class:    types.ClassPermanent,
			Provider: e.profile.Name,
			Err:      fmt.Errorf("encode request: %w", err),
		}
	}
	hreq, err := http.NewRequestWithContext(callCtx, http.MethodPost, e.endpoint+"/embeddings", bytes.NewReader(body))
	if err != nil {
		return "", nil, 0, &types.ModelError{
			Class:    types.ClassPermanent,
			Provider: e.profile.Name,
			Err:      fmt.Errorf("build request: %w", err),
		}
	}
	hreq.Header.Set("Content-Type", "application/json")
	hreq.Header.Set("Authorization", "Bearer "+cred.Token)
	resp, err := e.transport.Do(hreq)
	if err != nil {
		if cause := context.Cause(ctx); cause != nil {
			return "", nil, 0, cause
		}
		return "", nil, 0, &types.ModelError{
			Class:    types.ClassTransient,
			Provider: e.profile.Name,
			Err:      errors.New("send request: " + redactToken(cred.Token, err.Error())),
		}
	}
	defer func() { _ = resp.Body.Close() }()
	if cause := context.Cause(ctx); cause != nil {
		return "", nil, 0, cause
	}
	if resp.StatusCode/100 != 2 {
		return "", nil, 0, classifyResponseError(e.profile.Name, cred.Token, e.now, resp)
	}
	payload, err := io.ReadAll(io.LimitReader(resp.Body, maxEmbedResponseBytes+1))
	if cause := context.Cause(ctx); cause != nil {
		return "", nil, 0, cause
	}
	if err != nil {
		return "", nil, 0, &types.ModelError{
			Class:    types.ClassTransient,
			Provider: e.profile.Name,
			Err:      errors.New("read response: " + redactToken(cred.Token, err.Error())),
		}
	}
	if len(payload) > maxEmbedResponseBytes {
		return "", nil, 0, e.refuse(types.ClassPermanent, "gohan.embed_response_cap",
			fmt.Sprintf("embeddings response exceeds %d bytes", maxEmbedResponseBytes))
	}
	var wire wireEmbedResponse
	if err := json.Unmarshal(payload, &wire); err != nil {
		return "", nil, 0, &types.ModelError{
			Class:    types.ClassPermanent,
			Provider: e.profile.Name,
			Err:      errors.New("decode response: " + redactToken(cred.Token, err.Error())),
		}
	}
	return wire.Model, wire.Data, wire.Usage.PromptTokens, nil
}

type wireEmbedRequest struct {
	Model      string   `json:"model"`
	Input      []string `json:"input"`
	Dimensions int      `json:"dimensions,omitempty"`
}

type wireEmbedding struct {
	Index     *int      `json:"index"`
	Embedding []float32 `json:"embedding"`
}

type wireEmbedResponse struct {
	Model string          `json:"model"`
	Data  []wireEmbedding `json:"data"`
	Usage struct {
		PromptTokens int `json:"prompt_tokens"`
	} `json:"usage"`
}
