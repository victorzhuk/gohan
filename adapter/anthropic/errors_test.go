package anthropic

import (
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// TestClassifyProviderErrorParity pins the classification table: the shared
// helper's mapping for statusful responses, plus the intentional statusless
// corrections for Anthropic's native capacity types: a rate-limited SSE
// failure fails over without retry and an overload is transient capacity,
// so neither falls through to ClassPermanent.
func TestClassifyProviderErrorParity(t *testing.T) {
	cases := []struct {
		name   string
		status int
		code   string
		want   types.ErrorClass
	}{
		{"quota code", 400, "insufficient_quota", types.ClassRateLimited},
		{"quota code case-insensitive", 400, "Insufficient_Quota", types.ClassRateLimited},
		{"quota code embedded", 400, "err:insufficient_quota:tenant", types.ClassRateLimited},
		{"quota exceeded code", 400, "quota_exceeded", types.ClassRateLimited},
		{"rate limit exceeded code", 400, "rate_limit_exceeded", types.ClassRateLimited},
		{"429 bare", 429, "", types.ClassRateLimited},
		{"429 rate limit type", 429, "rate_limit_error", types.ClassRateLimited},
		{"429 unknown code", 429, "overloaded_error", types.ClassRateLimited},
		{"5xx", 503, "api_error", types.ClassTransient},
		{"5xx bare", 500, "", types.ClassTransient},
		{"529 overloaded", 529, "overloaded_error", types.ClassTransient},
		{"context length", 400, "context_length_exceeded", types.ClassContextOverflow},
		{"content policy", 400, "content_policy_violation", types.ClassContentPolicy},
		{"content filter", 400, "content_filter", types.ClassContentPolicy},
		{"model not found", 404, "model_not_found", types.ClassDeprecated},
		{"model deprecated", 410, "model_deprecated", types.ClassDeprecated},
		{"model retired", 410, "model_retired", types.ClassDeprecated},
		{"401", 401, "authentication_error", types.ClassAuth},
		{"403", 403, "permission_error", types.ClassAuth},
		{"400 permanent", 400, "invalid_request_error", types.ClassPermanent},
		{"400 unknown code", 400, "invalid_parameter", types.ClassPermanent},
		{"404 unknown code", 404, "not_found_error", types.ClassPermanent},
		{"413 request too large", 413, "request_too_large", types.ClassPermanent},
		{"recognized code beats 5xx", 500, "insufficient_quota", types.ClassRateLimited},
		{"recognized code beats 429", 429, "model_not_found", types.ClassDeprecated},
		{"context length beats 429", 429, "context_length_exceeded", types.ClassContextOverflow},
		{"statusless rate limit type", 0, "rate_limit_error", types.ClassRateLimited},
		{"statusless overloaded type", 0, "overloaded_error", types.ClassTransient},
		{"statusless unknown type stays permanent", 0, "invalid_request_error", types.ClassPermanent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyProviderError(tc.status, tc.code); got != tc.want {
				t.Errorf("classifyProviderError(%d, %q) = %v, want %v", tc.status, tc.code, got, tc.want)
			}
		})
	}
}

func errorBody(code, message string) string {
	return `{"type":"error","error":{"type":"` + code + `","message":"` + message + `"}}`
}

// TestMapErrorEnvelope pins the recorded non-2xx envelopes: class, code,
// status and retry delay must survive the classifier move unchanged.
func TestMapErrorEnvelope(t *testing.T) {
	cases := []struct {
		name      string
		status    int
		body      string
		header    http.Header
		wantClass types.ErrorClass
		wantCode  string
		wantRetry time.Duration
	}{
		{
			name:      "rate limited with retry after",
			status:    429,
			body:      errorBody("rate_limit_error", "Slow down."),
			header:    http.Header{"Retry-After": []string{"7"}},
			wantClass: types.ClassRateLimited,
			wantCode:  "rate_limit_error",
			wantRetry: 7 * time.Second,
		},
		{
			name:      "quota code",
			status:    400,
			body:      errorBody("insufficient_quota", "Quota exhausted."),
			wantClass: types.ClassRateLimited,
			wantCode:  "insufficient_quota",
		},
		{
			name:      "transient",
			status:    500,
			body:      errorBody("api_error", "Internal error."),
			wantClass: types.ClassTransient,
			wantCode:  "api_error",
		},
		{
			name:      "overloaded at 529",
			status:    529,
			body:      errorBody("overloaded_error", "Overloaded."),
			wantClass: types.ClassTransient,
			wantCode:  "overloaded_error",
		},
		{
			name:      "auth",
			status:    401,
			body:      errorBody("authentication_error", "Bad key."),
			wantClass: types.ClassAuth,
			wantCode:  "authentication_error",
		},
		{
			name:      "permission",
			status:    403,
			body:      errorBody("permission_error", "Not allowed."),
			wantClass: types.ClassAuth,
			wantCode:  "permission_error",
		},
		{
			name:      "permanent",
			status:    400,
			body:      errorBody("invalid_request_error", "Bad request."),
			wantClass: types.ClassPermanent,
			wantCode:  "invalid_request_error",
		},
		{
			name:      "context overflow",
			status:    400,
			body:      errorBody("context_length_exceeded", "Too long."),
			wantClass: types.ClassContextOverflow,
			wantCode:  "context_length_exceeded",
		},
		{
			name:      "deprecated",
			status:    404,
			body:      errorBody("model_not_found", "No such model."),
			wantClass: types.ClassDeprecated,
			wantCode:  "model_not_found",
		},
		{
			name:      "not found error stays permanent",
			status:    404,
			body:      errorBody("not_found_error", "Missing."),
			wantClass: types.ClassPermanent,
			wantCode:  "not_found_error",
		},
		{
			name:      "request too large stays permanent",
			status:    413,
			body:      errorBody("request_too_large", "Too big."),
			wantClass: types.ClassPermanent,
			wantCode:  "request_too_large",
		},
		{
			name:      "recognized code beats status",
			status:    500,
			body:      errorBody("insufficient_quota", "Quota exhausted."),
			wantClass: types.ClassRateLimited,
			wantCode:  "insufficient_quota",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := mapError(tc.status, tc.header, strings.NewReader(tc.body))
			var me *types.ModelError
			if !errors.As(err, &me) {
				t.Fatalf("error = %v (%T), want a *types.ModelError", err, err)
			}
			if me.Class != tc.wantClass {
				t.Errorf("Class = %v, want %v", me.Class, tc.wantClass)
			}
			if me.Code != tc.wantCode {
				t.Errorf("Code = %q, want %q", me.Code, tc.wantCode)
			}
			if me.Status != tc.status {
				t.Errorf("Status = %d, want %d", me.Status, tc.status)
			}
			if me.Provider != providerName {
				t.Errorf("Provider = %q, want %q", me.Provider, providerName)
			}
			if me.RetryAfter != tc.wantRetry {
				t.Errorf("RetryAfter = %v, want %v", me.RetryAfter, tc.wantRetry)
			}
		})
	}
}

// TestStreamErrorStatuslessClassification pins the SSE error path: frames
// carry no HTTP status, so classification runs from the type alone and the
// returned error never fabricates a status. Anthropic's native capacity
// types classify to their real classes: rate_limit_error fails over as
// rate-limited, overloaded_error stays transient.
func TestStreamErrorStatuslessClassification(t *testing.T) {
	cases := []struct {
		name      string
		typ       string
		wantClass types.ErrorClass
	}{
		{"insufficient quota", "insufficient_quota", types.ClassRateLimited},
		{"context length exceeded", "context_length_exceeded", types.ClassContextOverflow},
		{"model not found", "model_not_found", types.ClassDeprecated},
		{"rate limit error", "rate_limit_error", types.ClassRateLimited},
		{"overloaded error", "overloaded_error", types.ClassTransient},
		{"invalid request error", "invalid_request_error", types.ClassPermanent},
		{"unknown type", "weird_error", types.ClassPermanent},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := []byte(`{"type":"error","error":{"type":"` + tc.typ + `","message":"slow down"}}`)
			var gotErr error
			streamError(raw, func(_ types.ModelChunk, err error) bool {
				gotErr = err
				return false
			})
			var me *types.ModelError
			if !errors.As(gotErr, &me) {
				t.Fatalf("error = %v (%T), want a *types.ModelError", gotErr, gotErr)
			}
			if me.Class != tc.wantClass {
				t.Errorf("Class = %v, want %v", me.Class, tc.wantClass)
			}
			if me.Code != tc.typ {
				t.Errorf("Code = %q, want %q", me.Code, tc.typ)
			}
			if me.Status != 0 {
				t.Errorf("Status = %d, want 0: an SSE frame has no HTTP status", me.Status)
			}
			if me.Provider != providerName {
				t.Errorf("Provider = %q, want %q", me.Provider, providerName)
			}
		})
	}
}
