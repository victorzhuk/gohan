package anthropic

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// redactToken replaces every occurrence of a resolved credential in a
// provider-controlled field. An empty token never matches.
func redactToken(token, s string) string {
	if token == "" {
		return s
	}
	return strings.ReplaceAll(s, token, "[REDACTED]")
}

// retryDelay reads Retry-After first, then the earliest x-ratelimit-reset-*
// value, against the wall clock.
func retryDelay(header http.Header) time.Duration {
	if d, ok := types.ParseRetryAfter(header, time.Now()); ok && d > 0 {
		return d
	}
	now := time.Now()
	var best time.Duration
	for key, values := range header {
		if !strings.HasPrefix(strings.ToLower(key), "x-ratelimit-reset-") {
			continue
		}
		for _, value := range values {
			d, ok := parseResetValue(value, now)
			if !ok {
				continue
			}
			if best == 0 || d < best {
				best = d
			}
		}
	}
	return best
}

func parseResetValue(value string, now time.Time) (time.Duration, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	if seconds, err := strconv.ParseFloat(value, 64); err == nil {
		if seconds <= 0 {
			return 0, false
		}
		return time.Duration(seconds * float64(time.Second)), true
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, http.TimeFormat} {
		if at, err := time.Parse(layout, value); err == nil {
			if d := at.Sub(now); d > 0 {
				return d, true
			}
			return 0, false
		}
	}
	return 0, false
}

// mapError normalizes a non-2xx body: the provider error type runs through
// the adapter's classifier, the Retry-After header becomes a duration. The
// body text never enters the error string, so a credential echoed by the
// provider stays out of logs.
func mapError(status int, header http.Header, body io.Reader) error {
	return mapErrorWithToken(status, header, body, "")
}

func mapErrorWithToken(status int, header http.Header, body io.Reader, token string) error {
	code, message := parseErrorBody(body)
	code = redactToken(token, code)
	message = redactToken(token, message)
	return &types.ModelError{
		Class:      classifyProviderError(status, code),
		Provider:   providerName,
		Status:     status,
		Code:       code,
		RetryAfter: retryDelay(header),
		Err:        ioLimit(message),
	}
}

func parseErrorBody(r io.Reader) (code, message string) {
	var payload struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	data, err := io.ReadAll(io.LimitReader(r, 64*1024))
	if err != nil {
		return "", ""
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return "", ""
	}
	return payload.Error.Type, payload.Error.Message
}

// classifyProviderError maps an Anthropic failure onto the adapter's error
// classes locally: quota codes and 429 to ClassRateLimited, 5xx to
// ClassTransient, context length to ClassContextOverflow, safety refusals to
// ClassContentPolicy, retired or unknown models to ClassDeprecated, 401/403
// to ClassAuth, and 400 or anything unrecognised to ClassPermanent. The
// mapping lives in the adapter so Anthropic wire-type drift cannot
// reclassify other providers, and vice versa; a type recognized here always
// wins over the status mapping. Statusless SSE frames classify with status 0
// and never fabricate an HTTP status: Anthropic's native capacity types
// resolve to their real classes instead of falling through to
// ClassPermanent, because a rate-limited failure must fail over without
// retry and an overload is transient capacity.
func classifyProviderError(status int, code string) types.ErrorClass {
	code = strings.ToLower(code)
	if status == 0 {
		switch {
		case containsAny(statuslessRateLimitCodes, code):
			return types.ClassRateLimited
		case containsAny(statuslessTransientCodes, code):
			return types.ClassTransient
		}
	}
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

// Wire types this adapter recognizes; matched as substrings of the
// lower-cased code, mirroring the table the shared helper shipped. The
// statusless lists cover Anthropic's native capacity types on SSE frames.
var (
	quotaCodes               = []string{"insufficient_quota", "quota_exceeded", "rate_limit_exceeded"}
	contextOverflowCodes     = []string{"context_length"}
	contentPolicyCodes       = []string{"content_policy", "content_filter"}
	retiredModelCodes        = []string{"model_not_found", "model_deprecated", "model_retired"}
	statuslessRateLimitCodes = []string{"rate_limit"}
	statuslessTransientCodes = []string{"overloaded"}
)

func containsAny(list []string, code string) bool {
	for _, want := range list {
		if strings.Contains(code, want) {
			return true
		}
	}
	return false
}

func ioLimit(message string) error {
	if message == "" {
		return nil
	}
	const cap = 256
	if len(message) > cap {
		message = message[:cap]
	}
	return errors.New(message)
}
