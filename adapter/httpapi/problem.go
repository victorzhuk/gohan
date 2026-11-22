package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"

	"github.com/ogen-go/ogen/ogenerrors"
	"github.com/victorzhuk/gohan/core/types"
)

// problemError carries an already-resolved Problem to the transport error
// handler, so overrides such as a computed Retry-After survive the hop.
type problemError struct {
	problem types.Problem
}

func (e problemError) Error() string { return e.problem.Title }

func errorHandler(_ context.Context, w http.ResponseWriter, _ *http.Request, err error) {
	var pe problemError
	if errors.As(err, &pe) {
		writeProblem(w, pe.problem)
		return
	}
	var maxBytes *http.MaxBytesError
	if errors.As(err, &maxBytes) {
		writeProblem(w, types.ProblemOf(types.ErrBlobTooLarge))
		return
	}
	var reqErr *ogenerrors.DecodeRequestError
	if errors.As(err, &reqErr) {
		writeProblem(w, types.ProblemOf(types.ErrInputInvalid))
		return
	}
	var paramsErr *ogenerrors.DecodeParamsError
	if errors.As(err, &paramsErr) {
		writeProblem(w, types.ProblemOf(types.ErrInputInvalid))
		return
	}
	var bodyErr *ogenerrors.DecodeBodyError
	if errors.As(err, &bodyErr) {
		writeProblem(w, types.ProblemOf(types.ErrInputInvalid))
		return
	}
	writeProblem(w, types.ProblemOf(err))
}

// notFoundProblem and methodNotAllowedProblem answer routing misses that sit
// outside the error catalog; their codes and statuses are fixed transport
// contract, not catalog rows.
func notFoundProblem(w http.ResponseWriter, r *http.Request) {
	writeProblem(w, types.Problem{
		Code:     "gohan.not_found",
		Title:    "Not Found",
		Status:   http.StatusNotFound,
		Detail:   "no operation matches the requested path",
		Instance: r.URL.Path,
	})
}

func methodNotAllowedProblem(w http.ResponseWriter, r *http.Request, allowed string) {
	if allowed != "" {
		w.Header().Set("Allow", allowed)
	}
	writeProblem(w, types.Problem{
		Code:     "gohan.method_not_allowed",
		Title:    "Method Not Allowed",
		Status:   http.StatusMethodNotAllowed,
		Detail:   "the request method is not supported on this path",
		Instance: r.URL.Path,
	})
}

// authenticatorUnavailableProblem answers an authenticator infrastructure
// failure. Its code and status are fixed transport contract, not a catalog
// row; the failure cause never reaches the body.
func authenticatorUnavailableProblem(w http.ResponseWriter) {
	writeProblem(w, types.Problem{
		Code:   "gohan.authenticator_unavailable",
		Kind:   types.Retryable,
		Status: http.StatusServiceUnavailable,
		Title:  "Authenticator unavailable",
		Detail: "authentication is temporarily unavailable",
	})
}

func writeProblem(w http.ResponseWriter, p types.Problem) {
	status := p.Status
	if status == 0 {
		status = http.StatusInternalServerError
	}
	body := struct {
		Type     string `json:"type"`
		Title    string `json:"title"`
		Status   int    `json:"status"`
		Detail   string `json:"detail,omitempty"`
		Instance string `json:"instance,omitempty"`
		Code     string `json:"code"`
	}{
		Type:     "https://gohan.dev/problems/" + string(p.Code),
		Title:    p.Title,
		Status:   status,
		Detail:   p.Detail,
		Instance: p.Instance,
		Code:     string(p.Code),
	}
	buf, err := json.Marshal(body)
	if err != nil {
		http.Error(w, http.StatusText(status), status)
		return
	}
	h := w.Header()
	h.Set("Content-Type", "application/problem+json")
	if p.RetryAfter > 0 {
		h.Set("Retry-After", strconv.FormatInt(int64(math.Ceil(p.RetryAfter.Seconds())), 10))
	}
	w.WriteHeader(status)
	_, _ = w.Write(buf)
}
