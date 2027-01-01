package openai_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/adapter/openai"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
	"github.com/victorzhuk/gohan/std/tokens"
)

const (
	embedProfileName = "acme-embed"
	embedServedModel = "text-embed-1"
	embedKeyID       = "embed-key-1"
)

func embedProfile() types.ModelProfile {
	return types.ModelProfile{
		Name:     embedProfileName,
		Version:  embedServedModel,
		Endpoint: "embed.test/v1",
		Keys:     types.PlatformKey,
		Caps: types.Caps{
			Embed: types.EmbedCaps{Dimensions: []int{256, 1536}},
		},
		Pricing: types.Pricing{Input: 0.02},
	}
}

func buildEmbedder(t *testing.T, profile types.ModelProfile, keys types.ProviderKeySource, transport openai.Transport, endpoint string, estimator types.TokenEstimator) *openai.ProviderEmbedder {
	t.Helper()
	e, err := openai.NewEmbedder(openai.EmbedConfig{
		Profile:   profile,
		Endpoint:  endpoint,
		Transport: transport,
		Keys:      keys,
		Tokens:    estimator,
	})
	if err != nil {
		t.Fatalf("build embedder: %v", err)
	}
	return e
}

// embedCapture records what the embeddings endpoint received, in request
// order.
type embedCapture struct {
	mu      sync.Mutex
	n       int
	bodies  [][]byte
	headers []http.Header
}

func (c *embedCapture) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.n
}

func (c *embedCapture) request(i int) ([]byte, http.Header) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.bodies[i], c.headers[i]
}

// serveEmbed scripts the endpoint: respond maps the running request number
// to the reply.
func serveEmbed(t *testing.T, respond func(n int, body []byte) (status int, header http.Header, payload any)) (*embedCapture, *httptest.Server) {
	t.Helper()
	cap := &embedCapture{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		cap.mu.Lock()
		cap.n++
		n := cap.n
		cap.bodies = append(cap.bodies, body)
		cap.headers = append(cap.headers, r.Header.Clone())
		cap.mu.Unlock()
		status, header, payload := respond(n, body)
		for k, vs := range header {
			for _, v := range vs {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(status)
		switch p := payload.(type) {
		case nil:
		case string:
			_, _ = io.WriteString(w, p)
		case []byte:
			_, _ = w.Write(p)
		default:
			_ = json.NewEncoder(w).Encode(payload)
		}
	}))
	t.Cleanup(server.Close)
	return cap, server
}

func parseEmbedBody(body []byte) (input []string, dimensions int) {
	var req struct {
		Input      []string `json:"input"`
		Dimensions int      `json:"dimensions"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		panic(err)
	}
	return req.Input, req.Dimensions
}

// embedSuccess builds a success payload: one vector per input in data order,
// the usage block present only when promptTokens is non-negative.
func embedSuccess(model string, vecs [][]float32, promptTokens int, reverse bool) map[string]any {
	data := make([]map[string]any, len(vecs))
	for i, v := range vecs {
		data[i] = map[string]any{"index": i, "embedding": v}
	}
	if reverse {
		slices.Reverse(data)
	}
	payload := map[string]any{"model": model, "data": data}
	if promptTokens >= 0 {
		payload["usage"] = map[string]any{"prompt_tokens": promptTokens}
	}
	return payload
}

// embedFixtureIndex reads the six-digit identity the fixture texts carry
// after the "idx-" prefix.
func embedFixtureIndex(text string) int {
	idx, err := strconv.Atoi(text[4:10])
	if err != nil {
		panic(err)
	}
	return idx
}

type flatEstimator struct{ n int }

func (f flatEstimator) Estimate(types.ModelRequest, types.Caps) int { return f.n }

func embedClassErr(t *testing.T, err error) *types.ModelError {
	t.Helper()
	me, ok := errors.AsType[*types.ModelError](err)
	if !ok {
		t.Fatalf("error is %T (%v), want *types.ModelError", err, err)
	}
	return me
}

func embedSpanAttr(attrs []types.Attr, key string) (types.Attr, bool) {
	for _, a := range attrs {
		if a.Key == key {
			return a, true
		}
	}
	return types.Attr{}, false
}

type embedSpan struct {
	name  string
	start []types.Attr
	end   []types.Attr
	ended int
}

type embedSpanLog struct {
	mu    sync.Mutex
	spans []embedSpan
}

func (l *embedSpanLog) StartSpan(ctx context.Context, name string, attrs ...types.Attr) (context.Context, func(...types.Attr)) {
	l.mu.Lock()
	l.spans = append(l.spans, embedSpan{name: name, start: attrs})
	i := len(l.spans) - 1
	l.mu.Unlock()
	return ctx, func(end ...types.Attr) {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.spans[i].ended++
		l.spans[i].end = end
	}
}

func (l *embedSpanLog) Count(context.Context, string, int64, ...types.Attr) {}

func (l *embedSpanLog) Record(context.Context, string, float64, ...types.Attr) {}

func (l *embedSpanLog) snapshot() []embedSpan {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]embedSpan(nil), l.spans...)
}

type embedLedgerLog struct {
	mu      sync.Mutex
	records []chains.UsageRecord
}

func (l *embedLedgerLog) RecordUsage(_ context.Context, rec chains.UsageRecord) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.records = append(l.records, rec)
}

func (l *embedLedgerLog) snapshot() []chains.UsageRecord {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]chains.UsageRecord(nil), l.records...)
}

func embedRunContext(spans *embedSpanLog, st *chains.LimitsState, ledger *embedLedgerLog) context.Context {
	ctx := types.WithRunInfo(context.Background(), types.RunInfo{Flow: "embed", RunID: "embed-run"})
	if st != nil {
		ctx = chains.WithLimitsState(ctx, st)
	}
	if ledger != nil {
		ctx = chains.WithUsageRecorder(ctx, ledger)
	}
	if spans != nil {
		ctx = types.WithTelemetry(ctx, spans)
	}
	return ctx
}

func TestEmbedderScenarios(t *testing.T) {
	t.Run("model.embed-tenant-key", func(t *testing.T) {
		cap, server := serveEmbed(t, func(_ int, _ []byte) (int, http.Header, any) {
			return http.StatusOK, nil, embedSuccess(embedServedModel, [][]float32{{1, 2}}, 5, false)
		})
		tenantProfile := embedProfile()
		tenantProfile.Keys = types.TenantKey

		keys := &keySource{id: embedKeyID, token: tenantToken("platform")}
		e := buildEmbedder(t, tenantProfile, keys, server.Client(), server.URL, nil)

		_, err := e.Embed(context.Background(), types.EmbedRequest{Texts: []string{"alpha"}})
		if me := embedClassErr(t, err); me.Class != types.ClassPermanent {
			t.Errorf("class %d without a principal, want %d", me.Class, types.ClassPermanent)
		}
		if len(keys.calls) != 0 {
			t.Errorf("key source saw %d lookups without a principal, want 0: the platform credential is never consulted", len(keys.calls))
		}
		if n := cap.count(); n != 0 {
			t.Errorf("%d wire requests for a refusal before transport, want 0", n)
		}

		ctx := types.WithPrincipal(context.Background(), types.Principal{Subject: "u1"})
		_, err = e.Embed(ctx, types.EmbedRequest{Texts: []string{"alpha"}})
		if me := embedClassErr(t, err); me.Class != types.ClassPermanent {
			t.Errorf("class %d with an empty tenant, want %d", me.Class, types.ClassPermanent)
		}
		if len(keys.calls) != 0 {
			t.Errorf("key source saw %d lookups with an empty tenant, want 0", len(keys.calls))
		}

		tenantKeys := &keySource{
			byTenant: map[string]types.ProviderCredential{
				"tenant-a": {ID: "tenant-key-a", Token: tenantToken("a")},
			},
		}
		te := buildEmbedder(t, tenantProfile, tenantKeys, server.Client(), server.URL, nil)
		resp, err := te.Embed(types.WithPrincipal(context.Background(), types.Principal{Subject: "u1", Tenant: "tenant-a"}), types.EmbedRequest{Texts: []string{"alpha"}})
		if err != nil {
			t.Fatalf("embed with a tenant key: %v", err)
		}
		if resp.Usage.KeyID != "tenant-key-a" {
			t.Errorf("usage key id %q, want the tenant credential", resp.Usage.KeyID)
		}
		if len(tenantKeys.calls) != 1 || tenantKeys.calls[0].tenant != "tenant-a" {
			t.Errorf("key source saw %+v, want exactly the tenant lookup", tenantKeys.calls)
		}
		_, header := cap.request(0)
		if auth := header.Get("Authorization"); auth != "Bearer "+tenantToken("a") {
			t.Errorf("authorization %q, want the tenant credential on the wire", auth)
		}

		fallbackKeys := &keySource{
			id:    embedKeyID,
			token: tenantToken("platform"),
			errs:  map[string]error{"tenant-b": types.ErrNoProviderKey},
		}
		fe := buildEmbedder(t, func() types.ModelProfile {
			p := embedProfile()
			p.Keys = types.TenantOrPlatformKey
			return p
		}(), fallbackKeys, server.Client(), server.URL, nil)
		resp, err = fe.Embed(types.WithPrincipal(context.Background(), types.Principal{Subject: "u1", Tenant: "tenant-b"}), types.EmbedRequest{Texts: []string{"alpha"}})
		if err != nil {
			t.Fatalf("embed with the platform fallback: %v", err)
		}
		if resp.Usage.KeyID != embedKeyID {
			t.Errorf("usage key id %q, want the platform fallback credential", resp.Usage.KeyID)
		}
		if len(fallbackKeys.calls) != 2 || fallbackKeys.calls[0].tenant != "tenant-b" || fallbackKeys.calls[1].tenant != "" {
			t.Errorf("key source saw %+v, want the tenant lookup then the empty-tenant fallback", fallbackKeys.calls)
		}

		platformKeys := &keySource{id: embedKeyID, token: tenantToken("platform")}
		pe := buildEmbedder(t, embedProfile(), platformKeys, server.Client(), server.URL, nil)
		resp, err = pe.Embed(types.WithPrincipal(context.Background(), types.Principal{Subject: "u1", Tenant: "tenant-b"}), types.EmbedRequest{Texts: []string{"alpha"}})
		if err != nil {
			t.Fatalf("embed under the platform key mode: %v", err)
		}
		if len(platformKeys.calls) != 1 || platformKeys.calls[0].tenant != "" {
			t.Errorf("key source saw %+v, want exactly the empty-tenant platform lookup", platformKeys.calls)
		}
	})

	t.Run("model.embed-partial-batch-usage", func(t *testing.T) {
		profile := embedProfile()
		splitTexts := make([]string, 4097)
		for i := range splitTexts {
			splitTexts[i] = "x"
		}
		splitReq := types.EmbedRequest{Texts: splitTexts}

		spanLog := &embedSpanLog{}
		st := chains.NewLimitsState()
		ledger := &embedLedgerLog{}
		cap, server := serveEmbed(t, func(n int, body []byte) (int, http.Header, any) {
			input, _ := parseEmbedBody(body)
			if n == 1 {
				vecs := make([][]float32, len(input))
				for i := range vecs {
					vecs[i] = []float32{float32(n)}
				}
				return http.StatusOK, nil, embedSuccess(embedServedModel, vecs, 42, false)
			}
			if n == 2 {
				return http.StatusTooManyRequests, http.Header{"Retry-After": []string{"7"}},
					map[string]any{"error": map[string]any{"message": "rate limited"}}
			}
			return http.StatusInternalServerError, nil, map[string]any{"error": map[string]any{"message": "third sub-batch must never be sent"}}
		})
		profile.Endpoint = server.URL
		emb := buildEmbedder(t, profile, simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)
		wrapped := std.EmbedTelemetry(profile)(std.EmbedCost(profile)(std.EmbedRetry()(emb.Embed)))

		resp, err := wrapped(embedRunContext(spanLog, st, ledger), splitReq)
		me := embedClassErr(t, err)
		if me.Class != types.ClassRateLimited {
			t.Errorf("class %d, want %d", me.Class, types.ClassRateLimited)
		}
		if me.RetryAfter != 7*time.Second {
			t.Errorf("RetryAfter %s, want 7s", me.RetryAfter)
		}
		if resp.Vectors != nil {
			t.Errorf("vectors %+v on a failed call, want nil", resp.Vectors)
		}
		if resp.Usage.InputTokens != 42 || resp.Usage.Estimated {
			t.Errorf("usage %+v, want the 42 completed tokens, not estimated", resp.Usage)
		}
		if n := cap.count(); n != 2 {
			t.Errorf("%d wire requests, want 2: the third sub-batch is never sent and nonzero usage blocks a retry", n)
		}
		spans := spanLog.snapshot()
		if len(spans) != 1 {
			t.Fatalf("%d spans for one wrapped call, want exactly one embeddings span", len(spans))
		}
		span := spans[0]
		if span.name != gohan.SpanEmbeddings {
			t.Errorf("span %q, want %q", span.name, gohan.SpanEmbeddings)
		}
		if span.ended != 1 {
			t.Errorf("span ended %d times, want exactly one end call", span.ended)
		}
		wantCost := chains.UsageCost(types.Usage{InputTokens: 42}, profile.Pricing)
		for _, check := range []struct {
			key  string
			want types.Attr
		}{
			{types.KeyModelEndpoint, types.String(types.KeyModelEndpoint, profile.Endpoint)},
			{types.KeyModelVersion, types.String(types.KeyModelVersion, embedServedModel)},
			{types.KeyModelKeyID, types.String(types.KeyModelKeyID, embedKeyID)},
			{types.KeyUsageInput, types.Int(types.KeyUsageInput, 42)},
			{types.KeyCost, types.Float(types.KeyCost, wantCost)},
		} {
			got, ok := embedSpanAttr(span.end, check.key)
			if !ok {
				t.Errorf("span end misses %s", check.key)
				continue
			}
			if got != check.want {
				t.Errorf("span attr %s = %+v, want %+v", check.key, got, check.want)
			}
		}
		if cost := st.Cost(); cost != wantCost {
			t.Errorf("ledger cost %v, want %v", cost, wantCost)
		}
		if n := st.Tokens(); n != 42 {
			t.Errorf("ledger tokens %d, want 42", n)
		}
		if n := st.InputTokens(); n != 42 {
			t.Errorf("ledger input tokens %d, want 42", n)
		}
		records := ledger.snapshot()
		if len(records) != 1 {
			t.Fatalf("%d ledger records, want exactly one settlement", len(records))
		}
		if !records[0].Reported || records[0].Usage.InputTokens != 42 {
			t.Errorf("record %+v, want the reported 42-token usage", records[0])
		}

		t.Run("first sub-batch fails", func(t *testing.T) {
			spanLog := &embedSpanLog{}
			st := chains.NewLimitsState()
			ledger := &embedLedgerLog{}
			cap, server := serveEmbed(t, func(_ int, _ []byte) (int, http.Header, any) {
				return http.StatusTooManyRequests, http.Header{"Retry-After": []string{"7"}},
					map[string]any{"error": map[string]any{"message": "rate limited"}}
			})
			profile := embedProfile()
			profile.Endpoint = server.URL
			emb := buildEmbedder(t, profile, simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)
			wrapped := std.EmbedTelemetry(profile)(std.EmbedCost(profile)(std.EmbedRetry()(emb.Embed)))

			resp, err := wrapped(embedRunContext(spanLog, st, ledger), splitReq)
			me := embedClassErr(t, err)
			if me.Class != types.ClassRateLimited {
				t.Errorf("class %d, want %d", me.Class, types.ClassRateLimited)
			}
			if resp.Usage.InputTokens != 0 || resp.Usage.Estimated || resp.Usage.ModelVersion != "" {
				t.Errorf("usage %+v on a first-batch failure, want zero tokens, not estimated", resp.Usage)
			}
			if n := cap.count(); n != 1 {
				t.Errorf("%d wire requests, want 1: a rate-limited class is never retried", n)
			}
			if cost := st.Cost(); cost != 0 {
				t.Errorf("ledger cost %v on a zero-usage failure, want no charge", cost)
			}
			if st.Tokens() != 0 || st.InputTokens() != 0 {
				t.Errorf("ledger tokens %d input %d, want no charge", st.Tokens(), st.InputTokens())
			}
			records := ledger.snapshot()
			if len(records) != 1 || records[0].Reported {
				t.Errorf("records %+v, want exactly one unreported settlement", records)
			}
			spans := spanLog.snapshot()
			if len(spans) != 1 || spans[0].ended != 1 {
				t.Fatalf("spans %+v, want exactly one ended embeddings span", spans)
			}
			if _, ok := embedSpanAttr(spans[0].end, types.KeyUsageInput); ok {
				t.Errorf("span end carries usage attrs on a zero-usage failure, want profile and endpoint only")
			}
		})

		t.Run("adapter deadline is transient", func(t *testing.T) {
			cap, server := serveEmbed(t, func(_ int, _ []byte) (int, http.Header, any) {
				time.Sleep(150 * time.Millisecond)
				return http.StatusOK, nil, embedSuccess(embedServedModel, [][]float32{{1}, {2}, {3}}, 5, false)
			})
			profile := embedProfile()
			profile.Timeout.FirstChunk = 30 * time.Millisecond
			e := buildEmbedder(t, profile, simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)

			resp, err := e.Embed(t.Context(), types.EmbedRequest{Texts: []string{"a", "b", "c"}})
			me := embedClassErr(t, err)
			if me.Class != types.ClassTransient {
				t.Errorf("class %d after the adapter deadline, want %d", me.Class, types.ClassTransient)
			}
			if resp.Vectors != nil {
				t.Errorf("vectors %+v on a timed-out call, want nil", resp.Vectors)
			}
			if n := cap.count(); n != 1 {
				t.Errorf("%d wire requests, want 1", n)
			}
		})

		t.Run("caller deadline is unclassified", func(t *testing.T) {
			cap, server := serveEmbed(t, func(_ int, _ []byte) (int, http.Header, any) {
				time.Sleep(150 * time.Millisecond)
				return http.StatusOK, nil, embedSuccess(embedServedModel, [][]float32{{1}, {2}, {3}}, 5, false)
			})
			profile := embedProfile()
			profile.Timeout.FirstChunk = 30 * time.Millisecond
			e := buildEmbedder(t, profile, simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)

			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
			defer cancel()
			_, err := e.Embed(ctx, types.EmbedRequest{Texts: []string{"a", "b", "c"}})
			if me, typed := errors.AsType[*types.ModelError](err); typed {
				t.Fatalf("caller deadline yielded a *ModelError %v, want the bare cause", me)
			}
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("error %v, want the caller's deadline cause", err)
			}
			if n := cap.count(); n != 1 {
				t.Errorf("%d wire requests, want 1", n)
			}
		})

		t.Run("cancelled before the call", func(t *testing.T) {
			cap, server := serveEmbed(t, func(_ int, _ []byte) (int, http.Header, any) {
				return http.StatusOK, nil, embedSuccess(embedServedModel, [][]float32{{1}, {2}, {3}}, 5, false)
			})
			e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)

			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, err := e.Embed(ctx, types.EmbedRequest{Texts: []string{"a", "b", "c"}})
			if me, typed := errors.AsType[*types.ModelError](err); typed {
				t.Fatalf("cancelled call yielded a *ModelError %v, want the bare cause", me)
			}
			if !errors.Is(err, context.Canceled) {
				t.Errorf("error %v, want the caller's cancel cause", err)
			}
			if n := cap.count(); n != 0 {
				t.Errorf("%d wire requests after cancellation, want 0", n)
			}
		})
	})

	t.Run("model.embed-metadata-unsent", func(t *testing.T) {
		cap, server := serveEmbed(t, func(n int, body []byte) (int, http.Header, any) {
			input, _ := parseEmbedBody(body)
			vecs := make([][]float32, len(input))
			for i := range vecs {
				vecs[i] = []float32{float32(n)}
			}
			return http.StatusOK, nil, embedSuccess(embedServedModel, vecs, 5, false)
		})
		e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)

		req := types.EmbedRequest{
			Texts: []string{"alpha", "beta"},
			Metadata: types.RequestMetadata{CostTags: types.CostTags{
				Feature:     "embed-tag-feature",
				Environment: "embed-tag-env",
				CostCenter:  "embed-tag-cc",
			}},
		}
		resp, err := e.Embed(t.Context(), req)
		if err != nil {
			t.Fatalf("embed with cost tags: %v", err)
		}
		if len(resp.Vectors) != 2 {
			t.Fatalf("%d vectors, want 2", len(resp.Vectors))
		}
		if n := cap.count(); n != 1 {
			t.Fatalf("%d wire requests, want 1", n)
		}
		body, _ := cap.request(0)
		var wire map[string]any
		if err := json.Unmarshal(body, &wire); err != nil {
			t.Fatalf("decode sent body: %v", err)
		}
		if _, ok := wire["metadata"]; ok {
			t.Errorf("sent body carries a metadata key: %s", body)
		}
		if sent := string(body); strings.Contains(sent, "embed-tag-") {
			t.Errorf("sent body carries cost tag values: %s", sent)
		}
	})

	t.Run("model.embed-openai-dimensions-default", func(t *testing.T) {
		cap, server := serveEmbed(t, func(_ int, body []byte) (int, http.Header, any) {
			input, dims := parseEmbedBody(body)
			if dims != 0 {
				t.Errorf("body carries dimensions %d, want none", dims)
			}
			vecs := make([][]float32, len(input))
			for i := range vecs {
				vecs[i] = []float32{1, 2, 3, 4, 5, 6, 7, 8}
			}
			return http.StatusOK, nil, embedSuccess(embedServedModel, vecs, 5, false)
		})
		e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)

		resp, err := e.Embed(t.Context(), types.EmbedRequest{Texts: []string{"alpha"}})
		if err != nil {
			t.Fatalf("embed at the provider default width: %v", err)
		}
		if len(resp.Vectors) != 1 || len(resp.Vectors[0].Vector) != 8 {
			t.Fatalf("vectors %+v, want one 8-wide vector", resp.Vectors)
		}
		if resp.Vectors[0].Dimensions != 8 {
			t.Errorf("vector reports %d dimensions, want 8", resp.Vectors[0].Dimensions)
		}
		body, _ := cap.request(0)
		var wire map[string]any
		if err := json.Unmarshal(body, &wire); err != nil {
			t.Fatalf("decode sent body: %v", err)
		}
		if _, ok := wire["dimensions"]; ok {
			t.Errorf("sent body carries dimensions at the provider default: %s", body)
		}
	})

	t.Run("model.embed-openai-dimensions-sent", func(t *testing.T) {
		cap, server := serveEmbed(t, func(_ int, body []byte) (int, http.Header, any) {
			input, dims := parseEmbedBody(body)
			if dims != 256 {
				t.Errorf("body carries dimensions %d, want 256", dims)
			}
			vecs := make([][]float32, len(input))
			for i := range vecs {
				vecs[i] = make([]float32, 256)
				vecs[i][0] = 7
			}
			return http.StatusOK, nil, embedSuccess(embedServedModel, vecs, 5, false)
		})
		e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)

		resp, err := e.Embed(t.Context(), types.EmbedRequest{Texts: []string{"alpha", "beta"}, Dimensions: 256})
		if err != nil {
			t.Fatalf("embed at a listed width: %v", err)
		}
		if len(resp.Vectors) != 2 {
			t.Fatalf("%d vectors, want 2", len(resp.Vectors))
		}
		for i, v := range resp.Vectors {
			if v.Dimensions != 256 || len(v.Vector) != 256 {
				t.Errorf("vector %d reports %d dimensions over %d values, want 256", i, v.Dimensions, len(v.Vector))
			}
		}
		body, _ := cap.request(0)
		var wire struct {
			Dimensions int `json:"dimensions"`
		}
		if err := json.Unmarshal(body, &wire); err != nil {
			t.Fatalf("decode sent body: %v", err)
		}
		if wire.Dimensions != 256 {
			t.Errorf("sent dimensions %d, want 256", wire.Dimensions)
		}
	})

	t.Run("model.embed-openai-response-identity", func(t *testing.T) {
		t.Run("model missing", func(t *testing.T) {
			cap, server := serveEmbed(t, func(_ int, _ []byte) (int, http.Header, any) {
				return http.StatusOK, nil, map[string]any{
					"data":  []any{map[string]any{"index": 0, "embedding": []float32{1}}},
					"usage": map[string]any{"prompt_tokens": 1},
				}
			})
			e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)
			resp, err := e.Embed(t.Context(), types.EmbedRequest{Texts: []string{"alpha"}})
			me := embedClassErr(t, err)
			if me.Class != types.ClassPermanent || me.Code != "gohan.embed_model_missing" {
				t.Errorf("class %d code %q, want permanent model-missing", me.Class, me.Code)
			}
			if resp.Vectors != nil {
				t.Errorf("vectors %+v, want nil", resp.Vectors)
			}
			if n := cap.count(); n != 1 {
				t.Errorf("%d wire requests, want 1", n)
			}
		})

		t.Run("model changed across sub-batches", func(t *testing.T) {
			texts := make([]string, 2049)
			for i := range texts {
				texts[i] = "x"
			}
			cap, server := serveEmbed(t, func(n int, body []byte) (int, http.Header, any) {
				input, _ := parseEmbedBody(body)
				model := embedServedModel
				if n == 2 {
					model = "other-model"
				}
				vecs := make([][]float32, len(input))
				for i := range vecs {
					vecs[i] = []float32{float32(n)}
				}
				return http.StatusOK, nil, embedSuccess(model, vecs, 5, false)
			})
			e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, flatEstimator{n: 1})
			resp, err := e.Embed(t.Context(), types.EmbedRequest{Texts: texts})
			me := embedClassErr(t, err)
			if me.Class != types.ClassPermanent || me.Code != "gohan.embed_model_changed" {
				t.Errorf("class %d code %q, want permanent model-changed", me.Class, me.Code)
			}
			if resp.Vectors != nil {
				t.Errorf("vectors %+v, want nil", resp.Vectors)
			}
			if resp.Usage.InputTokens != 5 || resp.Usage.ModelVersion != embedServedModel {
				t.Errorf("usage %+v, want the first sub-batch's completed usage", resp.Usage)
			}
			if n := cap.count(); n != 2 {
				t.Errorf("%d wire requests, want 2", n)
			}
		})

		t.Run("vector count mismatch", func(t *testing.T) {
			cap, server := serveEmbed(t, func(_ int, _ []byte) (int, http.Header, any) {
				return http.StatusOK, nil, embedSuccess(embedServedModel, [][]float32{{1}}, 1, false)
			})
			e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)
			resp, err := e.Embed(t.Context(), types.EmbedRequest{Texts: []string{"alpha", "beta"}})
			me := embedClassErr(t, err)
			if me.Class != types.ClassPermanent || me.Code != "gohan.embed_response_shape" {
				t.Errorf("class %d code %q, want permanent shape refusal", me.Class, me.Code)
			}
			if resp.Vectors != nil {
				t.Errorf("vectors %+v, want nil", resp.Vectors)
			}
			if n := cap.count(); n != 1 {
				t.Errorf("%d wire requests, want 1", n)
			}
		})

		for _, tc := range []struct {
			name string
			data []map[string]any
			dims int
			code string
		}{
			{
				name: "index out of range",
				data: []map[string]any{
					{"index": 0, "embedding": []float32{1}},
					{"index": 5, "embedding": []float32{2}},
				},
				code: "gohan.embed_response_shape",
			},
			{
				name: "index repeated",
				data: []map[string]any{
					{"index": 0, "embedding": []float32{1}},
					{"index": 0, "embedding": []float32{2}},
				},
				code: "gohan.embed_response_shape",
			},
			{
				name: "vector length drifts",
				data: []map[string]any{
					{"index": 0, "embedding": []float32{1, 2, 3, 4, 5, 6, 7, 8}},
					{"index": 1, "embedding": []float32{1, 2, 3, 4, 5, 6, 7, 8, 9}},
				},
				code: "gohan.embed_vector_length",
			},
			{
				name: "pinned width mismatch",
				data: []map[string]any{
					{"index": 0, "embedding": []float32{1, 2, 3, 4, 5, 6, 7, 8}},
					{"index": 1, "embedding": []float32{1, 2, 3, 4, 5, 6, 7, 8}},
				},
				dims: 256,
				code: "gohan.embed_vector_length",
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				cap, server := serveEmbed(t, func(_ int, _ []byte) (int, http.Header, any) {
					return http.StatusOK, nil, map[string]any{
						"model": embedServedModel,
						"data":  tc.data,
					}
				})
				e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)
				req := types.EmbedRequest{Texts: []string{"alpha", "beta"}, Dimensions: tc.dims}
				resp, err := e.Embed(t.Context(), req)
				me := embedClassErr(t, err)
				if me.Class != types.ClassPermanent || me.Code != tc.code {
					t.Errorf("class %d code %q, want permanent %s", me.Class, me.Code, tc.code)
				}
				if resp.Vectors != nil {
					t.Errorf("vectors %+v, want nil", resp.Vectors)
				}
				if n := cap.count(); n != 1 {
					t.Errorf("%d wire requests, want 1", n)
				}
			})
		}
	})

	t.Run("model.embed-usage-estimated", func(t *testing.T) {
		t.Run("absent block estimated", func(t *testing.T) {
			_, server := serveEmbed(t, func(_ int, _ []byte) (int, http.Header, any) {
				return http.StatusOK, nil, embedSuccess(embedServedModel, [][]float32{{1}}, -1, false)
			})
			e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)
			text := "hello world"
			resp, err := e.Embed(t.Context(), types.EmbedRequest{Texts: []string{text}})
			if err != nil {
				t.Fatalf("embed without a usage block: %v", err)
			}
			want := tokens.Heuristic.Estimate(types.ModelRequest{
				Messages: []types.Message{{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: text}}}},
			}, embedProfile().Caps)
			if resp.Usage.InputTokens != want || !resp.Usage.Estimated {
				t.Errorf("usage %+v, want the %d-token estimate marked estimated", resp.Usage, want)
			}
			if resp.Usage.KeyID != embedKeyID || resp.Usage.ModelVersion != embedServedModel {
				t.Errorf("usage provenance %+v, want key %s model %s", resp.Usage, embedKeyID, embedServedModel)
			}
		})

		t.Run("mixed sub-batches sum estimate", func(t *testing.T) {
			texts := make([]string, 2049)
			for i := range texts {
				texts[i] = "x"
			}
			cap, server := serveEmbed(t, func(n int, body []byte) (int, http.Header, any) {
				input, _ := parseEmbedBody(body)
				vecs := make([][]float32, len(input))
				for i := range vecs {
					vecs[i] = []float32{float32(n)}
				}
				reported := -1
				if n == 1 {
					reported = 100
				}
				return http.StatusOK, nil, embedSuccess(embedServedModel, vecs, reported, false)
			})
			e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, flatEstimator{n: 1})
			resp, err := e.Embed(t.Context(), types.EmbedRequest{Texts: texts})
			if err != nil {
				t.Fatalf("embed across a mixed usage split: %v", err)
			}
			if resp.Usage.InputTokens != 101 || !resp.Usage.Estimated {
				t.Errorf("usage %+v, want 100 reported plus the 1-token estimate, marked estimated", resp.Usage)
			}
			if n := cap.count(); n != 2 {
				t.Errorf("%d wire requests, want 2", n)
			}
		})

		t.Run("failure keeps the estimate", func(t *testing.T) {
			texts := make([]string, 2049)
			for i := range texts {
				texts[i] = "x"
			}
			cap, server := serveEmbed(t, func(n int, body []byte) (int, http.Header, any) {
				input, _ := parseEmbedBody(body)
				if n == 1 {
					vecs := make([][]float32, len(input))
					for i := range vecs {
						vecs[i] = []float32{float32(n)}
					}
					return http.StatusOK, nil, embedSuccess(embedServedModel, vecs, -1, false)
				}
				return http.StatusInternalServerError, nil, map[string]any{"error": map[string]any{"message": "boom"}}
			})
			e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, flatEstimator{n: 1})
			resp, err := e.Embed(t.Context(), types.EmbedRequest{Texts: texts})
			me := embedClassErr(t, err)
			if me.Class != types.ClassTransient {
				t.Errorf("class %d, want %d", me.Class, types.ClassTransient)
			}
			if resp.Vectors != nil {
				t.Errorf("vectors %+v, want nil", resp.Vectors)
			}
			if resp.Usage.InputTokens != 2048 || !resp.Usage.Estimated {
				t.Errorf("usage %+v, want the first sub-batch's 2048-token estimate kept marked estimated", resp.Usage)
			}
			if n := cap.count(); n != 2 {
				t.Errorf("%d wire requests, want 2", n)
			}
		})
	})

	t.Run("model.embed-openai-redirect-redaction", func(t *testing.T) {
		var targetHits sync.Mutex
		targetCount := 0
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			targetHits.Lock()
			targetCount++
			targetHits.Unlock()
			w.WriteHeader(http.StatusOK)
		}))
		defer target.Close()

		token := tenantToken("redir")
		source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", target.URL+"/collect?t="+token)
			w.WriteHeader(http.StatusFound)
			// The redirect target was never chosen by the configuration;
			// the body echoes the credential it received.
			_, _ = io.WriteString(w, "moved: "+token)
		}))
		defer source.Close()

		var logs captureHandler
		withSlog(t, &logs)
		e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, token), source.Client(), source.URL, nil)

		resp, err := e.Embed(t.Context(), types.EmbedRequest{Texts: []string{"alpha"}})
		me := embedClassErr(t, err)
		if me.Status != http.StatusFound || me.Class != types.ClassPermanent {
			t.Errorf("status %d class %d, want the 302 verdict reported as permanent", me.Status, me.Class)
		}
		if resp.Vectors != nil {
			t.Errorf("vectors %+v on a refused redirect, want nil", resp.Vectors)
		}
		targetHits.Lock()
		hits := targetCount
		targetHits.Unlock()
		if hits != 0 {
			t.Errorf("redirect target received %d requests, want 0", hits)
		}
		if strings.Contains(err.Error(), token) {
			t.Errorf("error carries the credential: %v", err)
		}
		for _, value := range logs.attrValues() {
			if strings.Contains(value, token) {
				t.Errorf("captured log attribute carries the credential: %q", value)
			}
		}
		for _, rec := range logs.records {
			if strings.Contains(rec.Message, token) {
				t.Errorf("captured log message carries the credential: %q", rec.Message)
			}
		}
	})

	t.Run("model.embed-openai-batch-split", func(t *testing.T) {
		spanLog := &embedSpanLog{}
		texts := make([]string, 2049)
		for i := range texts {
			texts[i] = fmt.Sprintf("idx-%06d", i)
		}
		cap, server := serveEmbed(t, func(_ int, body []byte) (int, http.Header, any) {
			input, dims := parseEmbedBody(body)
			if dims != 0 {
				t.Errorf("body carries dimensions %d, want none", dims)
			}
			vecs := make([][]float32, len(input))
			for i := range vecs {
				vecs[i] = []float32{float32(embedFixtureIndex(input[i]))}
			}
			return http.StatusOK, nil, embedSuccess(embedServedModel, vecs, 5, true)
		})
		profile := embedProfile()
		e := buildEmbedder(t, profile, simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)
		wrapped := std.EmbedTelemetry(profile)(e.Embed)

		resp, err := wrapped(embedRunContext(spanLog, nil, nil), types.EmbedRequest{Texts: texts})
		if err != nil {
			t.Fatalf("split embed: %v", err)
		}
		if n := cap.count(); n != 2 {
			t.Fatalf("%d wire requests for %d inputs, want the 2048-item split into 2", n, len(texts))
		}
		if len(resp.Vectors) != len(texts) {
			t.Fatalf("%d vectors, want %d", len(resp.Vectors), len(texts))
		}
		for i, v := range resp.Vectors {
			if len(v.Vector) != 1 || v.Vector[0] != float32(i) {
				t.Errorf("vector %d carries %v, want [%d]: order must follow request order", i, v.Vector, i)
				break
			}
			if v.ModelVersion != embedServedModel || v.Dimensions != 1 {
				t.Errorf("vector %d provenance %+v, want %s at 1 dimension", i, v, embedServedModel)
				break
			}
		}
		spans := spanLog.snapshot()
		if len(spans) != 1 || spans[0].name != gohan.SpanEmbeddings || spans[0].ended != 1 {
			t.Errorf("spans %+v, want exactly one ended %q span for the split call", spans, gohan.SpanEmbeddings)
		}
		first, _ := cap.request(0)
		input, _ := parseEmbedBody(first)
		if len(input) != 2048 {
			t.Errorf("first request carried %d inputs, want 2048", len(input))
		}
		second, _ := cap.request(1)
		input, _ = parseEmbedBody(second)
		if len(input) != 1 {
			t.Errorf("second request carried %d inputs, want 1", len(input))
		}

		t.Run("wide success body over one mebibyte", func(t *testing.T) {
			const dim = 1536
			texts := make([]string, 64)
			for i := range texts {
				texts[i] = fmt.Sprintf("idx-%06d", i)
			}
			vecs := make([][]float32, len(texts))
			for i := range vecs {
				vecs[i] = make([]float32, dim)
				for j := range vecs[i] {
					vecs[i][j] = 1.2345679e10
				}
			}
			payload, err := json.Marshal(embedSuccess(embedServedModel, vecs, 7, false))
			if err != nil {
				t.Fatalf("encode replay body: %v", err)
			}
			if len(payload) <= 1<<20 {
				t.Fatalf("replay body is %d bytes, want a body over the old 1 MiB read cap", len(payload))
			}
			cap, server := serveEmbed(t, func(_ int, _ []byte) (int, http.Header, any) {
				return http.StatusOK, nil, payload
			})
			e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)

			resp, err := e.Embed(t.Context(), types.EmbedRequest{Texts: texts})
			if err != nil {
				t.Fatalf("embed of a %d-value success body: %v", len(texts)*dim, err)
			}
			if len(resp.Vectors) != len(texts) {
				t.Fatalf("%d vectors, want %d", len(resp.Vectors), len(texts))
			}
			for i, v := range resp.Vectors {
				if len(v.Vector) != dim || v.Vector[0] != 1.2345679e10 {
					t.Errorf("vector %d carries %d values with head %v, want %d wide", i, len(v.Vector), v.Vector[0], dim)
					break
				}
			}
			if resp.Usage.InputTokens != 7 || resp.Usage.Estimated {
				t.Errorf("usage %+v, want the 7 reported tokens", resp.Usage)
			}
			if n := cap.count(); n != 1 {
				t.Errorf("%d wire requests, want 1: the batch fits every declared limit", n)
			}
		})
	})

	t.Run("model.embed-openai-token-split", func(t *testing.T) {
		texts := make([]string, 37)
		for i := range texts {
			texts[i] = fmt.Sprintf("idx-%06d", i) + strings.Repeat("a", 32726)
		}
		cap, server := serveEmbed(t, func(_ int, body []byte) (int, http.Header, any) {
			input, _ := parseEmbedBody(body)
			vecs := make([][]float32, len(input))
			for i := range vecs {
				vecs[i] = []float32{float32(embedFixtureIndex(input[i]))}
			}
			return http.StatusOK, nil, embedSuccess(embedServedModel, vecs, 5, true)
		})
		e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)

		resp, err := e.Embed(t.Context(), types.EmbedRequest{Texts: texts})
		if err != nil {
			t.Fatalf("token split embed: %v", err)
		}
		if n := cap.count(); n != 2 {
			t.Fatalf("%d wire requests, want the 300000-token aggregate split into 2", n)
		}
		if len(resp.Vectors) != len(texts) {
			t.Fatalf("%d vectors, want %d", len(resp.Vectors), len(texts))
		}
		for i, v := range resp.Vectors {
			if len(v.Vector) != 1 || v.Vector[0] != float32(i) {
				t.Errorf("vector %d carries %v, want [%d]: order must follow request order", i, v.Vector, i)
				break
			}
		}
		first, _ := cap.request(0)
		input, _ := parseEmbedBody(first)
		if len(input) != 36 {
			t.Errorf("first request carried %d inputs, want 36", len(input))
		}
		second, _ := cap.request(1)
		input, _ = parseEmbedBody(second)
		if len(input) != 1 {
			t.Errorf("second request carried %d inputs, want 1", len(input))
		}
		if resp.Usage.InputTokens != 10 || resp.Usage.Estimated {
			t.Errorf("usage %+v, want the 10 reported provider tokens", resp.Usage)
		}
	})

	t.Run("model.embed-unsplittable-input", func(t *testing.T) {
		cap, server := serveEmbed(t, func(_ int, _ []byte) (int, http.Header, any) {
			return http.StatusOK, nil, embedSuccess(embedServedModel, [][]float32{{1}}, 5, false)
		})
		e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)

		resp, err := e.Embed(t.Context(), types.EmbedRequest{Texts: []string{strings.Repeat("a", 40000)}})
		me := embedClassErr(t, err)
		if me.Class != types.ClassPermanent || me.Code != "gohan.embed_input_too_large" {
			t.Errorf("class %d code %q, want permanent input-too-large", me.Class, me.Code)
		}
		if resp.Vectors != nil {
			t.Errorf("vectors %+v, want nil", resp.Vectors)
		}
		if n := cap.count(); n != 0 {
			t.Errorf("%d wire requests for a refusal before transport, want 0", n)
		}
	})

	t.Run("model.embed-openai-construction", func(t *testing.T) {
		profile := embedProfile()
		_, server := serveEmbed(t, func(_ int, body []byte) (int, http.Header, any) {
			input, _ := parseEmbedBody(body)
			vecs := make([][]float32, len(input))
			for i := range vecs {
				vecs[i] = []float32{1}
			}
			return http.StatusOK, nil, embedSuccess(embedServedModel, vecs, 5, false)
		})
		e := buildEmbedder(t, profile, simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)
		resp, err := e.Embed(t.Context(), types.EmbedRequest{Texts: []string{"alpha"}})
		if err != nil {
			t.Fatalf("embed on a profile without streaming or fidelity: %v", err)
		}
		if len(resp.Vectors) != 1 {
			t.Fatalf("%d vectors, want 1", len(resp.Vectors))
		}

		_, err = openai.New(openai.Config{
			Profile:   profile,
			Endpoint:  server.URL,
			Transport: server.Client(),
			Keys:      simpleKeys(embedKeyID, tenantToken("embed")),
		})
		if err == nil || !strings.Contains(err.Error(), "does not declare streaming") {
			t.Errorf("chat construction error %v, want the streaming refusal unchanged", err)
		}
	})
}

// embedFailingTransport reports a transport failure whose message echoes
// the credential.
type embedFailingTransport struct{ err error }

func (t embedFailingTransport) Do(*http.Request) (*http.Response, error) { return nil, t.err }

func TestEmbedderStrictnessWitnesses(t *testing.T) {
	t.Run("redacts-json-error-body-credential", func(t *testing.T) {
		token := tenantToken("embed-echo")
		_, server := serveEmbed(t, func(_ int, _ []byte) (int, http.Header, any) {
			return http.StatusUnauthorized, nil, map[string]any{
				"error": map[string]any{"message": "bad key " + token, "type": "invalid_api_key", "code": token},
			}
		})
		e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, token), server.Client(), server.URL, nil)
		_, err := e.Embed(t.Context(), types.EmbedRequest{Texts: []string{"alpha"}})
		me := embedClassErr(t, err)
		if me.Class != types.ClassAuth {
			t.Errorf("class %d, want auth", me.Class)
		}
		if strings.Contains(err.Error(), token) || strings.Contains(me.Code, token) {
			t.Errorf("error %v code %q carry the credential", err, me.Code)
		}
	})

	t.Run("redacts-transport-error-credential", func(t *testing.T) {
		token := tenantToken("embed-send")
		e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, token),
			embedFailingTransport{err: errors.New("dial failed with " + token)}, "https://api.test/v1", nil)
		_, err := e.Embed(t.Context(), types.EmbedRequest{Texts: []string{"alpha"}})
		if me := embedClassErr(t, err); me.Class != types.ClassTransient {
			t.Errorf("class %d, want transient", me.Class)
		}
		if strings.Contains(err.Error(), token) {
			t.Errorf("error %v carries the credential", err)
		}
	})

	t.Run("rejects-oversized-response-body", func(t *testing.T) {
		_, server := serveEmbed(t, func(_ int, _ []byte) (int, http.Header, any) {
			return http.StatusOK, nil, strings.Repeat("x", 9<<20)
		})
		e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)
		_, err := e.Embed(t.Context(), types.EmbedRequest{Texts: []string{"alpha"}})
		me := embedClassErr(t, err)
		if me.Class != types.ClassPermanent || me.Code != "gohan.embed_response_cap" {
			t.Errorf("class %d code %q, want permanent response cap refusal", me.Class, me.Code)
		}
	})

	t.Run("requires-present-index-and-positive-width", func(t *testing.T) {
		cases := []struct {
			name string
			data []map[string]any
			code string
		}{
			{"absent index", []map[string]any{{"embedding": []float32{1}}}, "gohan.embed_response_shape"},
			{"zero width", []map[string]any{{"index": 0, "embedding": []float32{}}}, "gohan.embed_vector_length"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				_, server := serveEmbed(t, func(_ int, _ []byte) (int, http.Header, any) {
					return http.StatusOK, nil, map[string]any{"model": embedServedModel, "data": tc.data}
				})
				e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, nil)
				_, err := e.Embed(t.Context(), types.EmbedRequest{Texts: []string{"alpha"}})
				me := embedClassErr(t, err)
				if me.Class != types.ClassPermanent || me.Code != tc.code {
					t.Errorf("class %d code %q, want permanent %s", me.Class, me.Code, tc.code)
				}
			})
		}
	})

	t.Run("cancellation-keeps-completed-batch-usage", func(t *testing.T) {
		texts := make([]string, 2049)
		for i := range texts {
			texts[i] = "x"
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		_, server := serveEmbed(t, func(n int, body []byte) (int, http.Header, any) {
			input, _ := parseEmbedBody(body)
			if n == 1 {
				vecs := make([][]float32, len(input))
				for i := range vecs {
					vecs[i] = []float32{1}
				}
				return http.StatusOK, nil, embedSuccess(embedServedModel, vecs, 42, false)
			}
			cancel()
			time.Sleep(20 * time.Millisecond)
			return http.StatusInternalServerError, nil, map[string]any{"error": map[string]any{"message": "late"}}
		})
		e := buildEmbedder(t, embedProfile(), simpleKeys(embedKeyID, tenantToken("embed")), server.Client(), server.URL, flatEstimator{n: 1})
		resp, err := e.Embed(ctx, types.EmbedRequest{Texts: texts})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error %v, want context.Canceled", err)
		}
		if resp.Usage.InputTokens != 42 || resp.Usage.Estimated {
			t.Errorf("usage %+v, want the completed batch's 42 reported tokens", resp.Usage)
		}
	})
}
