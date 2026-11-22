package gohan

import (
	"context"
	"fmt"
	"strings"

	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// modelStepKey pins a model call's journal entry to the run's session and
// the call's turn.
func modelStepKey(ctx context.Context, turn int) (types.CallKey, bool) {
	info, ok := types.RunInfoFrom(ctx)
	if !ok || info.SessionID == "" {
		return types.CallKey{}, false
	}
	return types.CallKey{SessionID: info.SessionID, CallID: fmt.Sprintf("model/%d", turn)}, true
}

func modelFingerprint(turn int) stores.Fingerprint {
	return stores.Fingerprint(fmt.Sprintf("model:%d", turn))
}

// completeModelStep records the streamed response once the winner's stream
// ends. Attempts and the winner's endpoint come from the hedge sink on the
// call's context: 1 when the timer never fired, 2 when a second attempt
// started. The hedged pair journals as one step; the loser has no entry.
func completeModelStep(ctx context.Context, j stores.Journal, k types.CallKey, sink *types.HedgeSink, reply, reasoning string, calls []types.ToolUse, finish types.FinishReason) error {
	res := types.ToolResult{ID: k.CallID, Outcome: types.Succeeded}
	if reply != "" {
		res.Content = append(res.Content, types.Text{Text: reply})
	}
	if reasoning != "" {
		res.Content = append(res.Content, types.Reasoning{Text: reasoning})
	}
	for _, call := range calls {
		res.Content = append(res.Content, call)
	}
	mc := stores.ModelCompletion{Attempts: 1, Finish: finish}
	if sink != nil {
		mc.Attempts, mc.Endpoint = sink.Outcome()
	}
	if cmpl, ok := j.(stores.ModelCompleter); ok {
		return cmpl.CompleteModel(ctx, k, res, mc)
	}
	return j.Complete(ctx, k, res)
}

// replayModelStep restores the recorded model response instead of
// re-issuing the call. Tool calls parked in the entry re-enter the batch;
// a final answer re-enters history and the terminal event. An entry that
// carries its finish reason re-applies the truncation and repair
// decisions, so a stale entry completed before its retry turn was
// appended never executes the truncated calls.
func replayModelStep(ctx context.Context, st runtime.State, env *turnEnv, entry stores.Entry) (runtime.State, []types.Event, runtime.Status, error) {
	var (
		reply     strings.Builder
		reasoning strings.Builder
		calls     []types.ToolUse
	)
	for _, b := range entry.Result.Content {
		switch t := b.(type) {
		case types.Text:
			reply.WriteString(t.Text)
		case types.Reasoning:
			reasoning.WriteString(t.Text)
		case types.ToolUse:
			calls = append(calls, t)
		}
	}
	if entry.Finish != "" {
		if _, dup := persistedRetryFor(env.msgs, runIDFrom(ctx), env.turn); dup {
			// The retry turn for this entry's decision is already
			// durable: the replayed response is discarded and the drive
			// continues from the persisted turn.
			env.flushDeltas(ctx)
			return st, nil, runtime.Continue, nil
		}
		if entry.Finish == types.FinishMaxTokens && env.c.onTruncated != nil {
			tu := types.ToolUse{}
			if len(calls) > 0 {
				tu = calls[len(calls)-1]
			}
			attempt := env.truncated + 1
			retry, result, err := env.c.onTruncated(tu, entry.Finish, attempt)
			if err != nil {
				return st, nil, runtime.Continue, err
			}
			if retry > 0 {
				st, err = persistTruncatedTurn(ctx, st, env, tu, *result, attempt, retry)
				if err != nil {
					return st, nil, runtime.Continue, err
				}
				env.flushDeltas(ctx)
				return st, nil, runtime.Continue, nil
			}
		}
		if len(calls) == 0 && env.c.repair != nil {
			attempt := env.repaired + 1
			prompt, ok, err := env.c.repair(reply.String(), attempt)
			if err != nil {
				env.flushDeltas(ctx)
				return st, nil, runtime.Continue, err
			}
			if ok {
				st, err = persistRepairedTurn(ctx, st, env, reply.String(), reasoning.String(), prompt, attempt)
				if err != nil {
					env.flushDeltas(ctx)
					return st, nil, runtime.Continue, err
				}
				env.flushDeltas(ctx)
				return st, nil, runtime.Continue, nil
			}
		}
	}
	if len(calls) > 0 {
		env.flushDeltas(ctx)
		env.reasoning = reasoning.String()
		env.calls = calls
		return st, nil, runtime.Continue, nil
	}
	asst := types.Message{ID: assistantID(env.turn), Role: types.RoleAssistant, Blocks: []types.Block{types.Text{Text: reply.String()}}}
	retainReasoning(&asst, reasoning.String())
	env.msgs = append(env.msgs, asst)
	if h, ok := historyAppenderFrom(ctx); ok {
		appended := []types.Message{asst}
		v, err := h.Append(ctx, st.HistoryVersion, appended...)
		if err != nil {
			return st, nil, runtime.Continue, err
		}
		st.HistoryVersion = v
		asst = appended[0]
		env.msgs[len(env.msgs)-1] = asst
	}
	env.flushDeltas(ctx)
	return st, []types.Event{types.AssistantMessage{Turn: env.turn, Message: asst, MessageID: asst.ID}}, runtime.DoneStatus, nil
}

// persistTruncatedTurn appends the truncation result turn a granted
// decision produced: the history append, the retry meta, the durable
// driver record and the working state move together, so a replay never
// decides or appends the turn twice.
func persistTruncatedTurn(ctx context.Context, st runtime.State, env *turnEnv, tu types.ToolUse, result types.ToolResult, attempt, retry int) (runtime.State, error) {
	msg := truncatedTurn(tu, result, env.turn)
	msg.Meta = map[string]any{metaRetry: retryRecord{
		Version:   retryRecordVersion,
		RunID:     runIDFrom(ctx),
		Turn:      env.turn,
		Truncated: attempt,
		Repaired:  env.repaired,
		MaxTokens: retry,
	}}
	if h, ok := historyAppenderFrom(ctx); ok {
		appended := []types.Message{msg}
		v, aerr := h.Append(ctx, st.HistoryVersion, appended...)
		if aerr != nil {
			return st, aerr
		}
		st.HistoryVersion = v
		msg = appended[0]
	}
	env.truncated = attempt
	env.maxTokens = retry
	env.msgs = append(env.msgs, msg)
	if err := writeRetryProgress(&st, nativeRetry{Truncated: attempt, Repaired: env.repaired, MaxTokens: retry}); err != nil {
		return st, err
	}
	return st, nil
}

// persistRepairedTurn appends the assistant reply with the repair prompt a
// granted repair decision produced, carrying the same durable record set
// as the truncation turn.
func persistRepairedTurn(ctx context.Context, st runtime.State, env *turnEnv, reply, reasoning string, prompt types.Message, attempt int) (runtime.State, error) {
	asst := types.Message{ID: assistantID(env.turn), Role: types.RoleAssistant, Blocks: []types.Block{modelText(reply)}}
	retainReasoning(&asst, reasoning)
	if prompt.Meta == nil {
		prompt.Meta = map[string]any{}
	}
	prompt.Meta[metaRetry] = retryRecord{
		Version:   retryRecordVersion,
		RunID:     runIDFrom(ctx),
		Turn:      env.turn,
		Truncated: env.truncated,
		Repaired:  attempt,
		MaxTokens: env.maxTokens,
	}
	if h, ok := historyAppenderFrom(ctx); ok {
		appended := []types.Message{asst, prompt}
		v, aerr := h.Append(ctx, st.HistoryVersion, appended...)
		if aerr != nil {
			return st, aerr
		}
		st.HistoryVersion = v
		asst, prompt = appended[0], appended[1]
	}
	env.repaired = attempt
	env.msgs = append(env.msgs, asst, prompt)
	if err := writeRetryProgress(&st, nativeRetry{Truncated: env.truncated, Repaired: attempt, MaxTokens: env.maxTokens}); err != nil {
		return st, err
	}
	return st, nil
}
