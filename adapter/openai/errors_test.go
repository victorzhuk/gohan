package openai

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// TestClassifyProviderErrorParity pins the classification table recorded
// from the shared helper before the mapping moved into this adapter: a
// response that was already recognized must not change class.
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
		{"429 unknown code", 429, "rate_limit_error", types.ClassRateLimited},
		{"5xx", 503, "api_error", types.ClassTransient},
		{"5xx bare", 500, "", types.ClassTransient},
		{"context length", 400, "context_length_exceeded", types.ClassContextOverflow},
		{"content policy", 400, "content_policy_violation", types.ClassContentPolicy},
		{"content filter", 400, "content_filter", types.ClassContentPolicy},
		{"model not found", 404, "model_not_found", types.ClassDeprecated},
		{"model deprecated", 410, "model_deprecated", types.ClassDeprecated},
		{"model retired", 410, "model_retired", types.ClassDeprecated},
		{"401", 401, "invalid_api_key", types.ClassAuth},
		{"403", 403, "", types.ClassAuth},
		{"400 permanent", 400, "invalid_request_error", types.ClassPermanent},
		{"400 unknown code", 400, "invalid_parameter", types.ClassPermanent},
		{"404 unknown code", 404, "", types.ClassPermanent},
		{"recognized code beats 5xx", 500, "insufficient_quota", types.ClassRateLimited},
		{"recognized code beats 429", 429, "model_not_found", types.ClassDeprecated},
		{"context length beats 429", 429, "context_length_exceeded", types.ClassContextOverflow},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyProviderError(tc.status, tc.code); got != tc.want {
				t.Errorf("classifyProviderError(%d, %q) = %v, want %v", tc.status, tc.code, got, tc.want)
			}
		})
	}
}

// TestMapResponseErrorEnvelope pins the recorded provider envelopes: the
// extraction of code from the body, the class mapping and the retry delay
// must survive the classifier move unchanged.
func TestMapResponseErrorEnvelope(t *testing.T) {
	p := &Provider{
		profile: types.ModelProfile{Name: "openai-test"},
		now:     func() time.Time { return time.Unix(0, 0) },
	}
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
			name:      "quota code",
			status:    400,
			body:      `{"error":{"message":"Quota exhausted.","type":"insufficient_quota","code":"insufficient_quota"}}`,
			wantClass: types.ClassRateLimited,
			wantCode:  "insufficient_quota",
		},
		{
			name:      "rate limited with retry after",
			status:    429,
			body:      `{"error":{"message":"Slow down.","type":"rate_limit_error"}}`,
			header:    http.Header{"Retry-After": []string{"7"}},
			wantClass: types.ClassRateLimited,
			wantCode:  "rate_limit_error",
			wantRetry: 7 * time.Second,
		},
		{
			name:      "retry after http date",
			status:    429,
			body:      `{"error":{"message":"Slow down.","type":"rate_limit_error"}}`,
			header:    http.Header{"Retry-After": []string{time.Unix(90, 0).UTC().Format(http.TimeFormat)}},
			wantClass: types.ClassRateLimited,
			wantCode:  "rate_limit_error",
			wantRetry: 90 * time.Second,
		},
		{
			name:      "expired retry after falls back to reset header",
			status:    429,
			body:      `{"error":{"message":"Slow down.","type":"rate_limit_error"}}`,
			header:    http.Header{"Retry-After": []string{"Thu, 01 Jan 1970 00:00:00 GMT"}, "X-Ratelimit-Reset-Requests": []string{"2.5"}},
			wantClass: types.ClassRateLimited,
			wantCode:  "rate_limit_error",
			wantRetry: 2500 * time.Millisecond,
		},
		{
			name:      "zero retry after falls back to reset header",
			status:    429,
			body:      `{"error":{"message":"Slow down.","type":"rate_limit_error"}}`,
			header:    http.Header{"Retry-After": []string{"0"}, "X-Ratelimit-Reset-Tokens": []string{"1ms"}},
			wantClass: types.ClassRateLimited,
			wantCode:  "rate_limit_error",
			wantRetry: time.Millisecond,
		},
		{
			name:      "malformed retry after falls back to reset header",
			status:    429,
			body:      `{"error":{"message":"Slow down.","type":"rate_limit_error"}}`,
			header:    http.Header{"Retry-After": []string{"soon"}, "X-Ratelimit-Reset": []string{"3"}},
			wantClass: types.ClassRateLimited,
			wantCode:  "rate_limit_error",
			wantRetry: 3 * time.Second,
		},
		{
			name:      "invalid retry after without reset header",
			status:    429,
			body:      `{"error":{"message":"Slow down.","type":"rate_limit_error"}}`,
			header:    http.Header{"Retry-After": []string{"0"}},
			wantClass: types.ClassRateLimited,
			wantCode:  "rate_limit_error",
		},
		{
			name:      "negative reset header yields no delay",
			status:    429,
			body:      `{"error":{"message":"Slow down.","type":"rate_limit_error"}}`,
			header:    http.Header{"X-Ratelimit-Reset-Requests": []string{"-3"}},
			wantClass: types.ClassRateLimited,
			wantCode:  "rate_limit_error",
		},
		{
			name:      "zero reset header yields no delay",
			status:    429,
			body:      `{"error":{"message":"Slow down.","type":"rate_limit_error"}}`,
			header:    http.Header{"X-Ratelimit-Reset-Tokens": []string{"0"}},
			wantClass: types.ClassRateLimited,
			wantCode:  "rate_limit_error",
		},
		{
			name:      "overflowing reset header yields no delay",
			status:    429,
			body:      `{"error":{"message":"Slow down.","type":"rate_limit_error"}}`,
			header:    http.Header{"X-Ratelimit-Reset": []string{"1e30"}},
			wantClass: types.ClassRateLimited,
			wantCode:  "rate_limit_error",
		},
		{
			name:      "numeric code stays permanent at 400",
			status:    400,
			body:      `{"error":{"message":"No access.","type":"insufficient_quota","code":429}}`,
			wantClass: types.ClassPermanent,
			wantCode:  "429",
		},
		{
			name:      "type becomes code when code absent",
			status:    500,
			body:      `{"error":{"message":"Internal error.","type":"api_error"}}`,
			wantClass: types.ClassTransient,
			wantCode:  "api_error",
		},
		{
			name:      "auth",
			status:    401,
			body:      `{"error":{"message":"Bad key.","type":"invalid_api_key"}}`,
			wantClass: types.ClassAuth,
			wantCode:  "invalid_api_key",
		},
		{
			name:      "context overflow",
			status:    400,
			body:      `{"error":{"message":"Too long.","type":"invalid_request_error","code":"context_length_exceeded"}}`,
			wantClass: types.ClassContextOverflow,
			wantCode:  "context_length_exceeded",
		},
		{
			name:      "deprecated",
			status:    404,
			body:      `{"error":{"message":"No such model.","type":"invalid_request_error","code":"model_not_found"}}`,
			wantClass: types.ClassDeprecated,
			wantCode:  "model_not_found",
		},
		{
			name:      "permanent",
			status:    400,
			body:      `{"error":{"message":"Bad request.","type":"invalid_request_error"}}`,
			wantClass: types.ClassPermanent,
			wantCode:  "invalid_request_error",
		},
		{
			name:      "undecodable body stays permanent",
			status:    502,
			body:      `<html>bad gateway</html>`,
			wantClass: types.ClassTransient,
			wantCode:  "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{
				StatusCode: tc.status,
				Header:     tc.header,
				Body:       io.NopCloser(strings.NewReader(tc.body)),
			}
			me := p.mapResponseError(resp, "")
			if me.Class != tc.wantClass {
				t.Errorf("Class = %v, want %v", me.Class, tc.wantClass)
			}
			if me.Code != tc.wantCode {
				t.Errorf("Code = %q, want %q", me.Code, tc.wantCode)
			}
			if me.Status != tc.status {
				t.Errorf("Status = %d, want %d", me.Status, tc.status)
			}
			if me.Provider != "openai-test" {
				t.Errorf("Provider = %q, want %q", me.Provider, "openai-test")
			}
			if me.RetryAfter != tc.wantRetry {
				t.Errorf("RetryAfter = %v, want %v", me.RetryAfter, tc.wantRetry)
			}
		})
	}
}

// TestResponseErrorRedactionWitness checks that a JSON error body echoing
// the resolved credential has every provider-controlled field redacted.
func TestResponseErrorRedactionWitness(t *testing.T) {
	const token = "sentinel-response-token"
	resp := &http.Response{
		StatusCode: 401,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader(`{"error":{"message":"invalid api key ` + token + `","type":"invalid_api_key","code":"` + token + `"}}`)),
	}
	me := classifyResponseError("openai-test", token, func() time.Time { return time.Unix(0, 0) }, resp)
	if strings.Contains(me.Error(), token) {
		t.Fatalf("error %v carries the credential", me)
	}
	if strings.Contains(me.Code, token) {
		t.Fatalf("code %q carries the credential", me.Code)
	}
	if me.Class != types.ClassAuth {
		t.Errorf("class %v, want auth", me.Class)
	}
}

// TestRetryResetRejectsInvalidDelays pins that a reset header only yields a
// positive delay that fits in a time.Duration; zero, negative, non-finite
// and overflowing values are invalid.
func TestRetryResetRejectsInvalidDelays(t *testing.T) {
	now := time.Unix(0, 0)
	cases := []struct {
		name   string
		header string
		value  string
		want   time.Duration
	}{
		{"negative seconds", "X-Ratelimit-Reset-Requests", "-3", 0},
		{"zero seconds", "X-Ratelimit-Reset-Tokens", "0", 0},
		{"zero duration", "X-Ratelimit-Reset", "0s", 0},
		{"not a number", "X-Ratelimit-Reset", "NaN", 0},
		{"positive infinity", "X-Ratelimit-Reset", "Inf", 0},
		{"overflowing seconds", "X-Ratelimit-Reset", "1e30", 0},
		{"fractional seconds", "X-Ratelimit-Reset", "2.5", 2500 * time.Millisecond},
		{"duration", "X-Ratelimit-Reset", "1ms", time.Millisecond},
		{"near-bound fractional seconds", "X-Ratelimit-Reset", "9223372036.8547754", time.Duration(9223372036)*time.Second + 854774784},
		{"sub-nanosecond seconds", "X-Ratelimit-Reset", "1e-12", 0},
		{"overflow-boundary seconds", "X-Ratelimit-Reset", "9223372036.8547763824", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := retryAfter(http.Header{tc.header: []string{tc.value}}, now)
			if tc.want == 0 {
				if ok {
					t.Errorf("retryAfter(%q) accepted %v, want no delay", tc.value, got)
				}
				return
			}
			if !ok || got != tc.want {
				t.Errorf("retryAfter(%q) = (%v, %v), want (%v, true)", tc.value, got, ok, tc.want)
			}
		})
	}
}
