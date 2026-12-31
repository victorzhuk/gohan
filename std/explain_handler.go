package std

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
)

// ExplainHandler serves the resolved configuration of one native flow as
// JSON. It answers from Stack.Explain alone: no provider call runs and no
// run budget is spent. The response carries the assembled sample request,
// including the system instruction and the prompt set. The handler performs
// no authentication or authorization: mount it behind the service's own
// access control.
func ExplainHandler(stack *gohan.Stack) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		head := r.Method == http.MethodHead
		if r.Method != http.MethodGet && !head {
			w.Header().Set("Allow", "GET, HEAD")
			writeProblem(w, head, types.Problem{
				Code:   "method_not_allowed",
				Status: http.StatusMethodNotAllowed,
				Title:  "Method not allowed",
				Detail: "method " + r.Method + " is not allowed",
			})
			return
		}
		if stack == nil {
			slog.ErrorContext(r.Context(), "explain handler: stack is nil")
			writeProblem(w, head, types.ProblemOf(nil))
			return
		}
		flow := r.URL.Query().Get("flow")
		if flow == "" {
			p := types.ProblemOf(types.ErrInputInvalid)
			p.Detail = "the flow query parameter is required"
			writeProblem(w, head, p)
			return
		}
		ex := stack.Explain(flow)
		if ex.Flow == "" {
			p := types.ProblemOf(types.ErrInputInvalid)
			p.Detail = "no registered flow named " + strconv.Quote(flow)
			writeProblem(w, head, p)
			return
		}
		sample, err := json.Marshal(ex.Sample) //nolint:staticcheck // MarshalJSONTo strips Verify, which has no wire form
		if err != nil {
			slog.ErrorContext(r.Context(), "explain handler: sample encode failed", "err", err)
			writeProblem(w, head, types.ProblemOf(nil))
			return
		}
		body, err := json.Marshal(struct {
			Flow              string
			Profile           string
			Steps             []chains.StepInfo
			ToolSteps         []chains.StepInfo
			Tools             []chains.ToolInfo
			Strategies        chains.StrategyInfo
			Fallback          string
			Limits            types.RunLimits
			Granularity       string
			Sample            json.RawMessage
			SampleUnavailable string `json:"sample_unavailable,omitempty"`
			Prompts           map[string]string
			Skills            map[string]string
			Release           string
			Definition        json.RawMessage `json:"definition,omitempty"`
			DefinitionVersion string          `json:"definition_version,omitempty"`
			Warnings          []string
		}{
			Flow:              ex.Flow,
			Profile:           ex.Profile,
			Steps:             ex.Steps,
			ToolSteps:         ex.ToolSteps,
			Tools:             ex.Tools,
			Strategies:        ex.Strategies,
			Fallback:          ex.Fallback,
			Limits:            ex.Limits,
			Granularity:       ex.Granularity,
			Sample:            sample,
			SampleUnavailable: ex.SampleUnavailable,
			Prompts:           ex.Prompts,
			Skills:            ex.Skills,
			Release:           ex.Release,
			Definition:        ex.Definition,
			DefinitionVersion: ex.DefinitionVersion,
			Warnings:          ex.Warnings,
		})
		if err != nil {
			slog.ErrorContext(r.Context(), "explain handler: response encode failed", "err", err)
			writeProblem(w, head, types.ProblemOf(nil))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		if head {
			return
		}
		_, _ = w.Write(body)
	})
}

func writeProblem(w http.ResponseWriter, head bool, p types.Problem) {
	status := p.Status
	if status == 0 {
		status = http.StatusInternalServerError
	}
	body, err := json.Marshal(struct {
		Type   string `json:"type"`
		Code   string `json:"code"`
		Title  string `json:"title"`
		Status int    `json:"status"`
		Detail string `json:"detail"`
	}{
		Type:   "https://gohan.dev/problems/" + string(p.Code),
		Code:   string(p.Code),
		Title:  p.Title,
		Status: status,
		Detail: p.Detail,
	})
	if err != nil {
		if !head {
			http.Error(w, http.StatusText(status), status)
		}
		return
	}
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	if head {
		return
	}
	_, _ = w.Write(body)
}
