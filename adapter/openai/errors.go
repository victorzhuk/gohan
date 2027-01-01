package openai

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// wireErrorDetail is the inner error object the OpenAI wire carries both
// on the HTTP envelope and inside a stream frame.
type wireErrorDetail struct {
	Message string `json:"message"`
	Type    string `json:"type"`
	Code    any    `json:"code"`
}

// code returns the wire code as its string spelling: the decoder reads
// numeric codes as JSON numbers.
func (e wireErrorDetail) code() string {
	switch typed := e.Code.(type) {
	case string:
		return typed
	case float64:
		return strconv.Itoa(int(typed))
	}
	return ""
}

type wireError struct {
	Error wireErrorDetail `json:"error"`
}

// mapResponseError runs the provider failure through the single classifier:
// the status and the error code decide the class, the retry headers decide
// the delay. The response body is the only content read and never carries
// the credential.
func (p *Provider) mapResponseError(resp *http.Response, token string) *types.ModelError {
	return classifyResponseError(p.profile.Name, token, p.now, resp)
}

// classifyResponseError is the classifier body the chat, embeddings and
// transcription paths share. The resolved credential is redacted from every
// provider-controlled field.
func classifyResponseError(provider, token string, now func() time.Time, resp *http.Response) *types.ModelError {
	if token == "" {
		token = bearerToken(resp)
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var wire wireError
	var code, message string
	if json.Unmarshal(body, &wire) == nil {
		message = wire.Error.Message
		code = wire.Error.code()
		if code == "" {
			code = wire.Error.Type
		}
	}
	retry, ok := retryAfter(resp.Header, now())
	if !ok {
		retry = 0
	}
	return redactModelError(&types.ModelError{
		Class:      classifyProviderError(resp.StatusCode, code),
		Provider:   provider,
		Status:     resp.StatusCode,
		Code:       code,
		RetryAfter: retry,
		Err:        fmt.Errorf("provider error: %s", message),
	}, token)
}

// classifyProviderError maps an OpenAI failure onto the adapter's error
// classes locally: quota codes and 429 to ClassRateLimited, 5xx to
// ClassTransient, context length to ClassContextOverflow, safety refusals to
// ClassContentPolicy, retired or unknown models to ClassDeprecated, 401/403
// to ClassAuth, and 400 or anything unrecognised to ClassPermanent. The
// mapping lives in the adapter so OpenAI wire-code drift cannot reclassify
// other providers, and vice versa; a code recognized here always wins over
// the status mapping.
func classifyProviderError(status int, code string) types.ErrorClass {
	if class := codeClass(code); class != 0 {
		return class
	}
	switch {
	case status == 429:
		return types.ClassRateLimited
	case status >= 500:
		return types.ClassTransient
	case status == 401 || status == 403:
		return types.ClassAuth
	default:
		return types.ClassPermanent
	}
}

// codeClass resolves a wire code against the adapter's code tables and
// returns the zero class when no table matches, leaving the fallback to
// the caller. The match is a substring of the lower-cased code, mirroring
// the table the shared helper shipped.
func codeClass(code string) types.ErrorClass {
	code = strings.ToLower(code)
	switch {
	case containsAny(quotaCodes, code):
		return types.ClassRateLimited
	case containsAny(contextOverflowCodes, code):
		return types.ClassContextOverflow
	case containsAny(contentPolicyCodes, code):
		return types.ClassContentPolicy
	case containsAny(retiredModelCodes, code):
		return types.ClassDeprecated
	default:
		return 0
	}
}

// frameErrorClass classifies an in-stream error frame, which carries no
// HTTP status. The code, when present, decides alone; the type is consulted
// only for a frame without a code, because a present-but-unrecognized code
// says more about the provider than a recognized type can. Anything the
// table does not recognize stays transient: no status exists to judge
// permanence from.
func frameErrorClass(detail wireErrorDetail) types.ErrorClass {
	value := detail.code()
	if value == "" {
		value = detail.Type
	}
	if class := codeClass(value); class != 0 {
		return class
	}
	return types.ClassTransient
}

// Code fragments this adapter's wire can carry; matched as substrings of the
// lower-cased code, mirroring the table the shared helper shipped.
var (
	quotaCodes           = []string{"insufficient_quota", "quota_exceeded", "rate_limit_exceeded"}
	contextOverflowCodes = []string{"context_length"}
	contentPolicyCodes   = []string{"content_policy", "content_filter"}
	retiredModelCodes    = []string{"model_not_found", "model_deprecated", "model_retired"}
)

func containsAny(list []string, code string) bool {
	for _, want := range list {
		if strings.Contains(code, want) {
			return true
		}
	}
	return false
}

// retryAfter accepts a positive or future Retry-After value, then falls
// back to the rate-limit reset headers.
func retryAfter(header http.Header, now time.Time) (time.Duration, bool) {
	if d, ok := types.ParseRetryAfter(header, now); ok {
		return d, true
	}
	for _, name := range []string{
		"X-Ratelimit-Reset-Tokens",
		"X-Ratelimit-Reset-Requests",
		"X-Ratelimit-Reset",
	} {
		v := strings.TrimSpace(header.Get(name))
		if v == "" {
			continue
		}
		if d, ok := parseReset(v); ok {
			return d, true
		}
	}
	return 0, false
}

// parseReset accepts a positive duration or seconds value that fits in a
// time.Duration. Zero, negative, non-finite, sub-nanosecond and overflowing
// values are invalid and yield no delay.
func parseReset(v string) (time.Duration, bool) {
	if d, err := time.ParseDuration(v); err == nil {
		if d <= 0 {
			return 0, false
		}
		return d, true
	}
	secs, err := strconv.ParseFloat(v, 64)
	if err != nil {
		return 0, false
	}
	ns := secs * float64(time.Second)
	if !(ns >= 1 && ns < float64(math.MaxInt64)) {
		return 0, false
	}
	return time.Duration(ns), true
}
