package openai

import (
	"errors"
	"net/http"
	"strings"

	"github.com/victorzhuk/gohan/core/types"
)

// redactToken replaces every occurrence of the resolved credential in a
// provider-controlled string. An empty token never matches.
func redactToken(token, s string) string {
	if token == "" {
		return s
	}
	return strings.ReplaceAll(s, token, "[REDACTED]")
}

// bearerToken reads the credential a transport attached to the request.
func bearerToken(resp *http.Response) string {
	if resp == nil || resp.Request == nil {
		return ""
	}
	scheme, token, ok := strings.Cut(resp.Request.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return token
}

// redactModelError removes the credential from every provider-controlled
// field of a classified error.
func redactModelError(err *types.ModelError, token string) *types.ModelError {
	if err == nil || token == "" {
		return err
	}
	err.Code = redactToken(token, err.Code)
	if err.Err != nil {
		err.Err = errors.New(redactToken(token, err.Err.Error()))
	}
	return err
}
