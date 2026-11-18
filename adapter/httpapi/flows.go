package httpapi

import (
	"context"
	"errors"
	"strconv"

	"github.com/victorzhuk/gohan/adapter/httpapi/gen"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
)

func (a *api) InvokeFlow(ctx context.Context, req *gen.InvokeFlowReq, params gen.InvokeFlowParams) (gen.InvokeFlowRes, error) {
	conv, err := a.stack.Conversation(params.Name)
	if err != nil {
		return nil, err
	}
	msg, err := decodeMessage(req.Message)
	if err != nil {
		return nil, err
	}
	sessionID := req.SessionID.Or("")
	if sessionID == "" {
		suffix := randHex(8)
		if suffix == "" {
			return nil, errors.New("httpapi: session id entropy unavailable")
		}
		sessionID = "invoke-" + suffix
	}
	res := gen.RunResult{SessionID: sessionID, Result: rawJSON(nil)}
	for ev, err := range conv.Send(ctx, sessionID, msg) {
		if err != nil {
			return nil, err
		}
		switch v := ev.(type) {
		case types.Done:
			res.Reason = string(v.Reason)
			res.Result = rawJSON(v.Result)
		case types.Suspended:
			res.Reason = string(types.StopSuspended)
			res.Token = string(v.Token)
			res.SuspendReason = string(v.Reason)
		case types.TerminalError:
			return nil, problemError{v.Problem}
		}
	}
	if p, ok := gohan.PrincipalFrom(ctx); ok {
		if key, ok := gohan.IdempotencyKey(ctx); ok {
			if run, err := a.stack.Stores().Runs.ByOperation(ctx, p.Tenant, key); err == nil {
				res.RunID = run.RunID
				res.SessionID = run.SessionID
			}
		}
	}
	return &res, nil
}

func (a *api) ExplainFlow(ctx context.Context, params gen.ExplainFlowParams) (gen.ExplainFlowRes, error) {
	ex := a.stack.Explain(params.Name)
	if ex.Flow == "" {
		return nil, types.ErrInputInvalid
	}
	out := gen.Explanation{
		Flow:        ex.Flow,
		Profile:     ex.Profile,
		Fallback:    ex.Fallback,
		Granularity: ex.Granularity,
		Release:     ex.Release,
		Warnings:    ex.Warnings,
		Strategies: gen.ExplanationStrategies{
			Structured:       ex.Strategies.Structured,
			ParallelTools:    ex.Strategies.ParallelTools,
			MaxParallelTools: ex.Strategies.MaxParallelTools,
		},
	}
	out.Steps = stepsToGen(ex.Steps)
	out.ToolSteps = stepsToGen(ex.ToolSteps)
	out.Tools = make([]gen.ExplanationToolsItem, 0, len(ex.Tools))
	for _, t := range ex.Tools {
		item := gen.ExplanationToolsItem{Name: t.Name, Executor: executorName(t.Executor)}
		if t.Egress != nil {
			item.Egress.SetTo(gen.ExplanationToolsItemEgress{
				Allow:   t.Egress.Allow,
				Schemes: t.Egress.Schemes,
			})
		}
		out.Tools = append(out.Tools, item)
	}
	return &out, nil
}

func stepsToGen(in []chains.StepInfo) []gen.ExplanationStep {
	out := make([]gen.ExplanationStep, 0, len(in))
	for _, s := range in {
		out = append(out, gen.ExplanationStep{Name: s.Name, Kind: strconv.Itoa(int(s.Kind)), Applies: s.Applies})
	}
	return out
}

func executorName(e types.Executor) string {
	if e == types.ByProvider {
		return "provider"
	}
	return "harness"
}
