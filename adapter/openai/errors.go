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

type wireError struct {
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
		Code    any    `json:"code"`
	} `json:"error"`
}

// mapResponseError runs the provider failure through the single classifier:
// the status and the error code decide the class, the retry headers decide
// the delay. The response body is the only content read and never carries
// the credential.
func (p *Provider) mapResponseError(resp *http.Response) *types.ModelError {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var wire wireError
	var code, message string
	if json.Unmarshal(body, &wire) == nil {
		message = wire.Error.Message
		switch typed := wire.Error.Code.(type) {
		case string:
			code = typed
		case float64:
			code = strconv.Itoa(int(typed))
		}
		if code == "" {
			code = wire.Error.Type
		}
	}
	retry, ok := retryAfter(resp.Header, p.now())
	if !ok {
		retry = 0
	}
	return &types.ModelError{
		Class:      classifyProviderError(resp.StatusCode, code),
		Provider:   p.profile.Name,
		Status:     resp.StatusCode,
		Code:       code,
		RetryAfter: retry,
		Err:        fmt.Errorf("provider error: %s", message),
	}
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
