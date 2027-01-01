package gohan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/guards"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// turnConfig wires one per-turn Drive loop. Turn counting and cancellation
// live here; limits over tool calls stay in the chains and the batch
// protocol stays in the runtime, so the loop never counts a tool call.
// Every std-provided decision arrives as a function value, because the
// driver may not import std.
type turnConfig struct {
	model     types.ModelFunc
	assemble  func(context.Context, types.AssembleInput) (types.ModelRequest, error)
	tools     ToolSet
	maxTurns  int
	maxTokens int
	gate      runtime.BatchGate
	limits    types.RunLimits
	// nativeCfg is the resolved configuration this wiring serves; recipe
	// tool calls reuse the ambient gate and history only for the same
	// configuration.
	nativeCfg *resolvedNativeConfig
	clients   map[string]*http.Client
	scheduler runtime.SchedulerConfig
	exec      func(context.Context, types.ToolUse) (types.ToolResult, error)
	reserve   func(ctx context.Context, n int) (context.Context, func(), error)
	verifier  types.Verifier
	journal   stores.Journal

	// modelJournal records whether the registered tools can take the
	// before-batch write path; a read-only-only toolset never journals a
	// model step, per chains.read-only-tools-pay-nothing.
	modelJournal bool

	// providerGate runs the pre-call permission gate on registered
	// provider-executed specs before the request is sent and drops the
	// declarations the verdict refuses; nil leaves the request untouched.
	providerGate func(ctx context.Context, req types.ModelRequest) (types.ModelRequest, error)
	// compactionFallback is the injected fallback the compaction stage
	// applies when a guard rejects a composed summary; a flow without an
	// active compactor carries nil.
	compactionFallback stores.CompactionFallback
	// compactionCount resolves the full-request token count the compaction
	// trigger measures with; nil when the flow has no active compactor.
	compactionCount func(ctx context.Context, req types.ModelRequest) (int, error)
	// estimator is the declared token estimator, bound for every resolved
	// flow independently of the compactor; calibration reads it and a flow
	// with no declared estimator carries nil.
	estimator types.TokenEstimator
	// compactor is the policy's compaction hook; nil keeps the plain path.
	compactor stores.Compactor
	// contextGuard is the guard the compaction stage consults at
	// StageContext before a summary is persisted; nil refuses the stage.
	contextGuard guards.Guard
	// compactionAppend is the session compaction append seam bound at
	// build; nil when the session log implements no
	// stores.SessionCompactionAppender.
	compactionAppend func(ctx context.Context, sessionID string, expectedVersion int64, msg types.Message) (int64, error)
	// compactionAudit and compactionEvents are the publication sinks; a
	// nil sink is skipped by the publication and reconciliation paths.
	compactionAudit  stores.CompactionAuditAppender
	compactionEvents stores.CompactionEventAppender
	// compactionLoad reloads the durable history after the compaction
	// append commit; nil when the session log exposes no load seam.
	compactionLoad func(ctx context.Context, sessionID string) ([]types.Message, int64, error)
	// onTruncated decides the retry turn a truncated tool call earns. It
	// returns the larger output allowance for the retry and the truncation
	// result handed back to the model; an error ends the run when the
	// allowance is spent. A nil result with a nil error means the finish was
	// not a truncation.
	onTruncated func(tu types.ToolUse, finish types.FinishReason, attempt int) (maxTokens int, result *types.ToolResult, err error)
	// repair decides a repair turn for a structured reply. A prompt with ok
	// true is appended and one more model call runs; the allowance is the
	// caller's attempt accounting, not MaxTurns.
	repair func(text string, attempt int) (prompt types.Message, ok bool, err error)
	// poll runs at the safe point after the batch results are appended and
	// before Finish. A stop reason other than completed ends the loop there,
	// which is how Runs.SignalCancel lands at the next safe point.
	poll func() types.StopReason
	// coalesce merges consecutive preview deltas into one record before the
	// sink forwards them to the EventLog in a detached run; nil streams
	// every fragment as it arrives.
	coalesce *DeltaCoalescer
	// resultPreview renders the run's typed result as the ResultDelta
	// preview fragments the client sees before Done. The preview is never
	// journaled, gated or passed to a tool; nil emits none.
	resultPreview func(msg types.Message) []string
	// reasoningVisible gates whether provider reasoning streams to the
	// consumer as ReasoningDelta; opaque reasoning is retained on the
	// assistant message at completion either way.
	reasoningVisible bool
	// profile, specs and instruction carry the resolved configuration the
	// assembler reads: the selected model profile, the registered tool
	// specs and the instruction blocks. The native wiring binds all three;
	// a run without a resolution leaves them unset.
	profile         types.ModelProfile
	specs           []types.ToolSpec
	taintPolicy     types.TaintHook
	redactor        types.Redactor
	redactionPolicy types.RedactionPolicy
	instruction     []types.Block
	secrets         types.SecretResolver

	// encodeBackend encodes the driver record batchEffect persists. nil
	// encodes natively. A stack substitutes one per instance.
	encodeBackend func(nativeBackend) (json.RawMessage, error)
	// compactionMemo records the publications this run's sinks accepted.
	compactionMemo *compactionMemo
}

// turnEnv carries the per-run state the two effects share across their
// boundaries: the loop position, the working history and the pending batch
// the model effect hands to the batch effect. The runtime State only
// carries what resume needs; this scope lives for one run and travels in
// the context.
type turnEnv struct {
	c          turnConfig
	sink       types.Sink
	msgs       []types.Message
	turn       int
	turnSeeded bool
	maxTokens  int
	truncated  int
	repaired   int
	used       int
	calls      []types.ToolUse
	// reasoning is the provider reasoning the model effect streamed for the
	// current turn; the batch effect retains it on the assistant message.
	reasoning string
	// replayed records the call ids a shadow run answered from the primary
	// journal, so their ToolFinished carries Replayed.
	replayed map[string]bool
}

type turnEnvKey struct{}

// shadowRun reports whether the run in ctx executes in shadow mode.
func shadowRun(ctx context.Context) bool {
	info, ok := types.RunInfoFrom(ctx)
	return ok && info.Mode == types.Shadow
}

// shadowCall settles one batch call under shadow enforcement: a
// read-only call executes through the governed path, a side-effect call
// replays the primary journal's completed result or is suppressed.
func (env *turnEnv) shadowCall(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
	if env.callEffect(call) == types.ReadOnly {
		c := env.c
		exec := c.exec
		if exec == nil {
			exec = func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
				return CallTool(ctx, c.tools, call.Name, call.Args)
			}
		}
		return governedAskExec(ctx, env, exec, call)
	}
	return env.settleShadow(ctx, call), nil
}

func (env *turnEnv) callEffect(call types.ToolUse) types.Effect {
	if env.c.scheduler.EffectOf != nil {
		return env.c.scheduler.EffectOf(call)
	}
	return types.SideEffect
}

// settleShadow answers a side-effect shadow call from the primary
// journal or with the frozen suppression sentinel, and records the
// replay bookkeeping or the suppression count.
func (env *turnEnv) settleShadow(ctx context.Context, call types.ToolUse) types.ToolResult {
	res, replayed := shadowReplayOrSuppress(ctx, env.c, call)
	if replayed {
		if env.replayed == nil {
			env.replayed = map[string]bool{}
		}
		env.replayed[call.ID] = true
	} else if tel := telemetryFrom(ctx); tel != nil {
		tel.Count(ctx, MetricShadowSuppressed, 1, types.String(types.KeyToolName, call.Name))
	}
	return res
}

// shadowReplayOrSuppress answers a side-effect shadow call from the
// primary journal's completed entry for the same fingerprint, or with the
// frozen suppression sentinel. It only reads the journal.
func shadowReplayOrSuppress(ctx context.Context, c turnConfig, call types.ToolUse) (types.ToolResult, bool) {
	info, ok := types.RunInfoFrom(ctx)
	if ok && c.journal != nil {
		spec, found := specLookup(c.specs)(call.Name)
		if !found {
			spec = types.ToolSpec{Name: call.Name}
		}
		entries, err := c.journal.ByFingerprint(ctx, info.SessionID, ToolFingerprint(spec, json.RawMessage(call.Args)))
		if err == nil {
			for _, e := range entries {
				if e.Key == call.ID && e.State == stores.Completed {
					res := e.Result
					res.ID = call.ID
					return res, true
				}
			}
		}
	}
	return types.ToolResult{ID: call.ID, Outcome: types.Failed, Error: types.ShadowSuppressed}, false
}

// emitToolFinished emits one settled tool result; a result a shadow run
// replayed from the primary journal carries Replayed.
func (env *turnEnv) emitToolFinished(ctx context.Context, res types.ToolResult) {
	if env.sink == nil {
		return
	}
	env.sink.Emit(ctx, types.ToolFinished{Turn: env.turn, Result: res, Replayed: env.replayed[res.ID]})
}

func withTurnEnv(ctx context.Context, env *turnEnv) context.Context {
	return context.WithValue(ctx, turnEnvKey{}, env)
}

func turnEnvFrom(ctx context.Context) *turnEnv {
	env, _ := ctx.Value(turnEnvKey{}).(*turnEnv)
	return env
}

// emitDelta streams one preview delta; with a coalescer the fragment
// feeds the open record and the closed records come back out.
func (env *turnEnv) emitDelta(ctx context.Context, ev types.Event) {
	if env.sink == nil {
		return
	}
	if env.c.coalesce == nil {
		env.sink.Emit(ctx, ev)
		return
	}
	for _, e := range env.c.coalesce.Add(ev) {
		env.sink.Emit(ctx, e)
	}
}

// flushDeltas closes the open coalesced record before a non-delta event
// or a terminal tuple, so the log never holds a partial call's fragments
// behind the record that completes the call.
func (env *turnEnv) flushDeltas(ctx context.Context) {
	if env.sink == nil || env.c.coalesce == nil {
		return
	}
	for _, e := range env.c.coalesce.Flush() {
		env.sink.Emit(ctx, e)
	}
}

// modelEffect performs exactly one governed model invocation: assembly,
// request preparation, streaming through the sink, parsing, truncated-call
// repair and truncation handling. It advances the turn counter once and,
// when the reply carries tool calls, parks them on the per-run scope for
// the batch effect. A final answer returns the assistant message as the
// event a terminal status carries; the driver owns the terminal Done.
// appendFailedPartial records an ordinary mid-stream provider failure: the
// assistant content streamed so far appends to history carrying
// FinishError, so a resumed session continues from the partial turn. A
// controlled stop (cancellation, preemption) never reaches this; a failure
// before any content streamed appends nothing.
func appendFailedPartial(ctx context.Context, st runtime.State, env *turnEnv, reply, reasoning string, calls []types.ToolUse) error {
	if reply == "" && reasoning == "" && len(calls) == 0 {
		return nil
	}
	asst := types.Message{ID: assistantID(env.turn), Role: types.RoleAssistant, Meta: map[string]any{metaFinish: types.FinishError}}
	if reply != "" {
		asst.Blocks = append(asst.Blocks, modelText(reply))
	}
	for _, call := range calls {
		asst.Blocks = append(asst.Blocks, call)
	}
	retainReasoning(&asst, reasoning)
	appended := []types.Message{asst}
	if err := appendHistory(ctx, historyAppenderFrom(ctx), &st, appended...); err != nil {
		return err
	}
	asst = appended[0]
	env.msgs = append(env.msgs, asst)
	return nil
}

// assembleTurnRequest assembles the request one model invocation sends:
// the resolved assembler over the working history, then the same options
// and provider declaration transformations the actual invocation applies.
// The compaction stage uses it for the prospective and the same-turn
// measurements, so every assembled request carries them.
func assembleTurnRequest(ctx context.Context, env *turnEnv, version int64) (types.ModelRequest, error) {
	req, err := env.c.assemble(withHistoryVersion(ctx, version), env.assemblyInput(ctx, env.msgs))
	if err != nil {
		return req, err
	}
	if env.maxTokens > 0 {
		req.Options.MaxTokens = env.maxTokens
	}
	if env.c.providerGate != nil {
		return env.c.providerGate(ctx, req)
	}
	return req, nil
}

// modelOverflow reports whether err is a provider ModelError classified as
// a context overflow.
func modelOverflow(err error) (*types.ModelError, bool) {
	var me *types.ModelError
	if errors.As(err, &me) && me.Class == types.ClassContextOverflow {
		return me, true
	}
	return nil, false
}

// setCalibration allocates the calibration map on the first write.
func setCalibration(calib map[string]float64, profile string, v float64) map[string]float64 {
	if calib == nil {
		calib = map[string]float64{}
	}
	calib[profile] = v
	return calib
}

// raiseCalibration raises an uncalibrated profile from 1.
func raiseCalibration(calib map[string]float64, profile string) float64 {
	v := calib[profile]
	if v <= 0 {
		v = 1
	}
	return clampCalibration(v * 1.25)
}

// calibrateFromUsage records the estimator calibration from the last
// provider-reported usage: only a non-estimated usage with a positive
// input count and a positive declared estimate for the request that was
// sent calibrates. The factor is clamp(InputTokens/estimate, 0.5, 2.0)
// and the observed deviation is recorded as an estimate-error sample.
func calibrateFromUsage(ctx context.Context, st *runtime.State, c turnConfig, req types.ModelRequest, usage *types.Usage) {
	if usage == nil || usage.Estimated || usage.InputTokens <= 0 || c.estimator == nil {
		return
	}
	estimate := c.estimator.Estimate(req, c.profile.Caps)
	if estimate <= 0 {
		return
	}
	st.Calibration = setCalibration(st.Calibration, c.profile.Name, clampCalibration(float64(usage.InputTokens)/float64(estimate)))
	if tel := telemetryFrom(ctx); tel != nil {
		deviation := st.Calibration[c.profile.Name] - 1
		if deviation < 0 {
			deviation = -deviation
		}
		tel.Record(ctx, "gohan.context.estimate_error", deviation, types.String(types.KeyModelProfile, c.profile.Name))
	}
}

func modelEffect(ctx context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
	env := turnEnvFrom(ctx)
	c := env.c
	if !env.turnSeeded {
		env.turn = st.Turn
		if err := env.restoreRetry(ctx, st); err != nil {
			return st, nil, runtime.Continue, err
		}
		env.turnSeeded = true
	}
	if c.maxTurns > 0 && env.turn >= c.maxTurns {
		env.flushDeltas(ctx)
		if tel := telemetryFrom(ctx); tel != nil {
			tel.Count(ctx, "gohan.max_turns.reached", 1)
		}
		return st, []types.Event{types.Done{Reason: types.StopLimit}}, runtime.DoneStatus, nil
	}
	if c.limits.MaxToolCalls > 0 {
		used := env.used
		if len(st.Backend) > 0 {
			if b, derr := decodeNativeBackend(st); derr == nil && b.Driver != nil && b.Driver.ToolCalls > used {
				used = b.Driver.ToolCalls
			}
		}
		if used >= c.limits.MaxToolCalls {
			env.flushDeltas(ctx)
			return st, []types.Event{types.Done{Reason: types.StopLimit}}, runtime.DoneStatus, nil
		}
	}
	if notes := steerNotesFrom(ctx); notes != nil {
		// The steers the lifecycle drained at its safe point enter the
		// working history here, so the next request carries them.
		env.msgs = append(env.msgs, notes.take()...)
	}
	req, err := assembleTurnRequest(ctx, env, st.HistoryVersion)
	if err != nil {
		return st, nil, runtime.Continue, err
	}
	req, stageEvents, err := runCompactionStage(ctx, &st, env, req)
	if err != nil {
		return st, nil, runtime.Continue, err
	}
	if len(stageEvents) > 0 {
		for _, ev := range stageEvents {
			env.emitDelta(ctx, ev)
		}
	}
	env.turn++
	n := 0
	for _, msg := range env.msgs {
		for _, b := range msg.Blocks {
			if _, ok := b.(types.ToolResult); ok {
				n++
			}
		}
	}
	st.Turn = env.turn

	// One model call journals one entry. A re-drive that finds the entry
	// completed replays the recorded response instead of re-issuing the
	// call, so a hedged pair is never sent twice.
	k, journalling := modelStepKey(ctx, env.turn)
	if c.journal == nil || !c.modelJournal || shadowRun(ctx) {
		journalling = false
	}
	if journalling && (c.onTruncated != nil || c.repair != nil) {
		if _, completer := c.journal.(stores.ModelCompleter); !completer {
			// A base-only journal records no finish reason, so a replay
			// cannot re-apply the truncation or repair decision and would
			// re-enter the batch with the truncated response.
			journalling = false
		}
	}

	var sb strings.Builder
	var reasoning strings.Builder
	var calls []types.ToolUse
	finish := types.FinishStop
	var usage *types.Usage
	hsink := &types.HedgeSink{}

	// The provider call is bounded at two attempts: a ClassContextOverflow
	// for a request the budget accepted raises the calibration ratio,
	// re-runs the compaction stage with the raised ratio and retries once;
	// a second overflow ends the turn Permanent.
	for attempt := 0; ; attempt++ {
		hsink = &types.HedgeSink{}
		mctx, endChat := startSpan(ctx, telemetryFrom(ctx), SpanChat)
		mctx = types.WithHedgeSink(mctx, hsink)
		if journalling {
			entry, created, rerr := c.journal.Reserve(ctx, k, "model", modelFingerprint(env.turn), nil)
			if rerr != nil {
				endChat(types.String(types.KeySuspendReason, "error"))
				return st, nil, runtime.Continue, fmt.Errorf("reserve model step %s: %w", k.CallID, rerr)
			}
			if !created && entry.State == stores.Completed {
				endChat()
				return replayModelStep(ctx, st, env, entry)
			}
		}

		// Every actual provider invocation reconciles the durable compaction
		// publications the loaded history carries, whatever the flow's policy;
		// a validation or sink failure refuses the provider call.
		if err := reconcileCompactionPublications(ctx, c, env.msgs); err != nil {
			endChat(types.String(types.KeySuspendReason, "error"))
			return st, nil, runtime.Continue, err
		}

		retry := false
		for chunk, err := range c.model(mctx, req) {
			if err != nil {
				endChat(types.String(types.KeySuspendReason, "error"))
				env.flushDeltas(ctx)
				if ctx.Err() != nil {
					// The run context was cancelled or preempted: this is a
					// controlled stop, not an ordinary provider failure, so
					// the partial turn appends nothing.
					return st, nil, runtime.Continue, ctx.Err()
				}
				if me, ok := modelOverflow(err); ok {
					calibrateFromUsage(ctx, &st, c, req, usage)
					if attempt >= 1 {
						return st, nil, runtime.Continue, &types.ModelError{
							Class:    types.ClassPermanent,
							Provider: me.Provider,
							Err:      fmt.Errorf("context overflow after one compaction retry: %w", err),
						}
					}
					if tel := telemetryFrom(ctx); tel != nil {
						tel.Count(ctx, "gohan.context.overflow_retry", 1, types.String(types.KeyModelProfile, c.profile.Name))
					}
					st.Calibration = setCalibration(st.Calibration, c.profile.Name, raiseCalibration(st.Calibration, c.profile.Name))
					env.turn++
					st.Turn = env.turn
					k, _ = modelStepKey(ctx, env.turn)
					req, err = assembleTurnRequest(ctx, env, st.HistoryVersion)
					if err != nil {
						return st, nil, runtime.Continue, err
					}
					var stageEvents []types.Event
					req, stageEvents, err = runCompactionStage(ctx, &st, env, req)
					if err != nil {
						return st, nil, runtime.Continue, err
					}
					for _, ev := range stageEvents {
						env.emitDelta(ctx, ev)
					}
					sb.Reset()
					reasoning.Reset()
					calls = nil
					finish = types.FinishStop
					retry = true
					break
				}
				if aerr := appendFailedPartial(ctx, st, env, sb.String(), reasoning.String(), calls); aerr != nil {
					err = errors.Join(err, fmt.Errorf("append failed partial turn: %w", aerr))
				}
				return st, nil, runtime.Continue, err
			}
			if chunk.Usage != nil {
				usage = chunk.Usage
			}
			switch chunk.Kind {
			case types.DeltaText:
				sb.WriteString(chunk.Delta)
				env.emitDelta(ctx, types.TextDelta{Turn: env.turn, Delta: chunk.Delta})
			case types.DeltaReasoning:
				reasoning.WriteString(chunk.Delta)
				if c.reasoningVisible {
					env.emitDelta(ctx, types.ReasoningDelta{Turn: env.turn, Delta: chunk.Delta})
				}
			case types.DeltaToolArgs:
				if chunk.ToolUse != nil {
					// A fragment preview carries the call identity and the
					// fragment text; the complete block carries Args and
					// never streams a fragment of its own.
					if chunk.Delta != "" {
						env.emitDelta(ctx, types.ToolArgsDelta{Turn: env.turn, CallID: chunk.ToolUse.ID, Name: chunk.ToolUse.Name, Delta: chunk.Delta})
					}
					// Only the complete block enters the batch: a fragment
					// is a preview, never an argument set to execute.
					if len(chunk.ToolUse.Args) > 0 {
						calls = append(calls, *chunk.ToolUse)
					}
				}
			}
			if chunk.ToolUse != nil && chunk.Kind != types.DeltaToolArgs && len(chunk.ToolUse.Args) > 0 {
				calls = append(calls, *chunk.ToolUse)
			}
			if chunk.Finish != "" && chunk.Finish != types.FinishStop {
				finish = chunk.Finish
			}
		}
		if retry {
			continue
		}
		endChat()
		recordFinish(ctx, finish)
		break
	}
	// The profile pins the validated version, the provider reports the served
	// one on the final chunk, a strict profile refuses before anything commits.
	if usage != nil && c.profile.Version != "" && usage.ModelVersion != "" && usage.ModelVersion != c.profile.Version {
		if tel := telemetryFrom(ctx); tel != nil {
			tel.Count(ctx, "gohan.model.version_drift", 1,
				types.String(types.KeyModelProfile, c.profile.Name),
				types.String(types.KeyModelVersion, usage.ModelVersion))
		}
		if c.profile.Caps.StrictVersion {
			env.flushDeltas(ctx)
			return st, nil, runtime.Continue, &types.ModelError{
				Class:    types.ClassVersionDrift,
				Provider: c.profile.Name,
				Err: fmt.Errorf("served model version %q drifts from pinned profile version %q",
					usage.ModelVersion, c.profile.Version),
			}
		}
	}
	calibrateFromUsage(ctx, &st, c, req, usage)
	if journalling {
		if err := completeModelStep(ctx, c.journal, k, hsink, sb.String(), reasoning.String(), calls, finish); err != nil {
			env.flushDeltas(ctx)
			return st, nil, runtime.Continue, err
		}
	}

	// A durable retry turn for this decision makes any re-issued response
	// redundant whatever its shape: the fresh response appends nothing
	// and the drive continues from the persisted turn.
	if _, dup := persistedRetryFor(env.msgs, runIDFrom(ctx), env.turn); dup {
		env.flushDeltas(ctx)
		return st, nil, runtime.Continue, nil
	}

	// A truncated finish earns a retry turn before anything executes:
	// the pending calls are never run, the truncation result goes back
	// to the model and the retry carries the larger allowance.
	if finish == types.FinishMaxTokens && c.onTruncated != nil {
		tu := types.ToolUse{}
		if len(calls) > 0 {
			tu = calls[len(calls)-1]
		}
		attempt := env.truncated + 1
		retry, result, err := c.onTruncated(tu, finish, attempt)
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

	// The provider reported any provider-executed calls it ran inside the
	// response: their reported arguments are checked post hoc before any
	// result block is appended or the calls are parked.
	for _, call := range calls {
		if err := providerPostHoc(ctx, c.taintPolicy, c.specs, call); err != nil {
			env.flushDeltas(ctx)
			return st, nil, runtime.Continue, err
		}
	}
	if ledger, ok := chains.LimitsStateFrom(ctx); ok {
		var u types.Usage
		CountProviderCalls(c.specs, calls, &u)
		if len(u.ProviderToolCalls) > 0 {
			ledger.Charge(u, c.profile.Pricing)
		}
	}

	if len(calls) > 0 {
		env.flushDeltas(ctx)
		env.reasoning = reasoning.String()
		env.calls = calls
		st, err = stashPendingBatchCalls(st, calls)
		if err != nil {
			return st, nil, runtime.Continue, err
		}
		return st, nil, runtime.Continue, nil
	}

	reply := sb.String()
	if c.repair != nil {
		attempt := env.repaired + 1
		prompt, ok, err := c.repair(reply, attempt)
		if err != nil {
			env.flushDeltas(ctx)
			return st, nil, runtime.Continue, err
		}
		if ok {
			st, err = persistRepairedTurn(ctx, st, env, reply, reasoning.String(), prompt, attempt)
			if err != nil {
				env.flushDeltas(ctx)
				return st, nil, runtime.Continue, err
			}
			env.flushDeltas(ctx)
			return st, nil, runtime.Continue, nil
		}
	}
	asst := types.Message{ID: assistantID(env.turn), Role: types.RoleAssistant, Blocks: []types.Block{modelText(reply)}}
	retainReasoning(&asst, reasoning.String())
	env.msgs = append(env.msgs, asst)
	appended := []types.Message{asst}
	if aerr := appendHistory(ctx, historyAppenderFrom(ctx), &st, appended...); aerr != nil {
		env.flushDeltas(ctx)
		return st, nil, runtime.Continue, aerr
	}
	asst = appended[0]
	env.msgs[len(env.msgs)-1] = asst
	if c.resultPreview != nil {
		for _, d := range c.resultPreview(asst) {
			env.emitDelta(ctx, types.ResultDelta{Turn: env.turn, MessageID: asst.ID, Delta: d})
		}
	}
	env.flushDeltas(ctx)
	// The iterator carries the terminal assistant message; emitting it
	// through the sink too would deliver it twice wherever the driver
	// merges the sink into the same stream. The terminal transition
	// belongs to the driver: the model effect returns the assistant
	// message and its status only, so the run ends with one Done.
	ev := types.AssistantMessage{Turn: env.turn, Message: asst, MessageID: asst.ID}
	return st, []types.Event{ev}, runtime.DoneStatus, nil
}

// nativeProgressVersion is the driver record format the batch effect
// writes; a decode refusing unknown versions lets newer records fail
// closed instead of misreading older accounting. Version 2 adds the
// retry progress; version 1 records stay readable and never carry it.
const nativeProgressVersion = 2

// nativeProgress is the durable driver record. Calls holds the original
// batch in original order; Results is index-aligned with Calls, so an
// empty Results[i].ID means the call at that index is still unresolved.
// ToolCalls is the admitted total the reservations restore from. Retry
// carries the retry attempts the retry turns already spent.
type nativeProgress struct {
	Version            int                      `json:"version"`
	ToolCalls          int                      `json:"tool_calls"`
	AssistantPersisted bool                     `json:"assistant_persisted,omitempty"`
	Batch              *nativeBatchContinuation `json:"batch,omitempty"`
	Retry              *nativeRetry             `json:"retry,omitempty"`
}

// nativeRetry is the durable retry-progress accounting: the truncation
// and repair attempts the persisted retry turns consumed and the output
// allowance the next request runs with.
type nativeRetry struct {
	Truncated int `json:"truncated"`
	Repaired  int `json:"repaired"`
	MaxTokens int `json:"max_tokens"`
}

type nativeBatchContinuation struct {
	Calls         []types.ToolUse               `json:"calls"`
	Results       []types.ToolResult            `json:"results"`
	SuspendedCall string                        `json:"suspended_call,omitempty"`
	ChildTokens   map[string]types.ResumeToken  `json:"child_tokens,omitempty"`
	Ready         bool                          `json:"ready,omitempty"`
	Taints        []types.ArgTaint              `json:"taints,omitempty"`
	Pending       map[string]nativePendingEntry `json:"pending,omitempty"`
}

// nativePendingEntry is the gate decision a still-pending batch call
// carried when the batch gated it: an ask's taints or a control wait's
// deadline. Entries are keyed by call id and removed as each call settles,
// so a replay routes each queue head to its own checkpoint reason.
type nativePendingEntry struct {
	ControlWait bool             `json:"control_wait,omitempty"`
	Taints      []types.ArgTaint `json:"taints,omitempty"`
	WakeAt      time.Time        `json:"wake_at,omitempty"`
}

type nativeBackend struct {
	Phase  string          `json:"phase"`
	Driver *nativeProgress `json:"driver,omitempty"`
}

// decodeNativeBackend parses the durable native record. An empty backend
// yields a zero record, because a state from before any batch ran carries
// no driver evidence; malformed bytes and a driver record outside the
// known versions refuse rather than invent progress.
func decodeNativeBackend(st runtime.State) (nativeBackend, error) {
	if len(st.Backend) == 0 {
		return nativeBackend{}, nil
	}
	var b nativeBackend
	if err := json.Unmarshal(st.Backend, &b); err != nil {
		return nativeBackend{}, fmt.Errorf("%w: malformed native backend record: %s", types.ErrCheckpointIncompatible, err)
	}
	if d := b.Driver; d != nil {
		if d.Version < 1 || d.Version > nativeProgressVersion {
			return nativeBackend{}, fmt.Errorf("%w: unsupported native driver record version %d", types.ErrCheckpointIncompatible, d.Version)
		}
	}
	if err := validateRetryProgress(b.Driver); err != nil {
		return nativeBackend{}, err
	}
	return b, nil
}

// validateRetryProgress refuses a retry record the run cannot resume
// from: a version-1 record carrying retry progress, or a negative
// attempt counter or allowance.
func validateRetryProgress(p *nativeProgress) error {
	if p == nil || p.Retry == nil {
		return nil
	}
	if p.Version < nativeProgressVersion {
		return fmt.Errorf("%w: retry progress on driver record version %d", types.ErrCheckpointIncompatible, p.Version)
	}
	if p.Retry.Truncated < 0 || p.Retry.Repaired < 0 || p.Retry.MaxTokens < 0 {
		return fmt.Errorf("%w: negative native retry progress counter", types.ErrCheckpointIncompatible)
	}
	return nil
}

func encodeNativeBackend(b nativeBackend) (json.RawMessage, error) {
	enc, err := json.Marshal(b)
	if err != nil {
		return nil, fmt.Errorf("%w: encode native backend record: %s", types.ErrCheckpointIncompatible, err)
	}
	return enc, nil
}

// continuationEncodeError reports a suspended batch whose driver record
// failed to encode. The failure is terminal, never an actionable
// suspension: it wraps the encode cause alone and carries the suspension
// reason as text, so no dispatcher reads it as a SuspendError and no
// token or payload leaks into the error.
func continuationEncodeError(reason types.SuspendReason, err error) error {
	return fmt.Errorf("encode suspended batch continuation (suspension reason %s): %w", reason, err)
}

// selectPendingDecisions keeps only the decisions that belong to calls
// still waiting in the queue, keyed by call id.
func selectPendingDecisions(pending []types.ToolUse, decisions map[string]nativePendingEntry) map[string]nativePendingEntry {
	if len(pending) == 0 || len(decisions) == 0 {
		return nil
	}
	out := make(map[string]nativePendingEntry, len(pending))
	for _, call := range pending {
		if d, ok := decisions[call.ID]; ok {
			out[call.ID] = d
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// pendingDecisionFor reports the recorded gate decision of one queued
// call. Legacy continuations carry no decision metadata.
func pendingDecisionFor(batch *nativeBatchContinuation, callID string) (nativePendingEntry, bool) {
	if batch == nil || batch.Pending == nil {
		return nativePendingEntry{}, false
	}
	d, ok := batch.Pending[callID]
	return d, ok
}

// recordPendingDecision writes one queued call's gate decision into the
// continuation.
func recordPendingDecision(batch *nativeBatchContinuation, callID string, entry nativePendingEntry) {
	if batch.Pending == nil {
		batch.Pending = map[string]nativePendingEntry{}
	}
	batch.Pending[callID] = entry
}

// armPendingHead points the continuation at the current queue head: its
// saved taints and readiness, and the suspension reason the client sees.
// A legacy continuation without pending metadata keeps its old behavior.
func armPendingHead(ctx context.Context, st *runtime.State) (*types.SuspendError, error) {
	b, err := decodeNativeBackend(*st)
	if err != nil {
		return nil, err
	}
	if b.Driver == nil || b.Driver.Batch == nil || len(st.Pending) == 0 {
		return nil, fmt.Errorf("%w: pending calls without a batch continuation", types.ErrCheckpointIncompatible)
	}
	batch := b.Driver.Batch
	entry, ok := pendingDecisionFor(batch, st.Pending[0].ID)
	if ok {
		batch.Taints = slices.Clone(entry.Taints)
		batch.Ready = entry.ControlWait
	} else {
		batch.Ready = false
		if batch.Pending != nil {
			batch.Taints = nil
		}
	}
	enc, err := encodeNativeBackend(b)
	if err != nil {
		reason := types.HumanApproval
		if ok && entry.ControlWait {
			reason = types.AwaitingControl
		}
		return nil, continuationEncodeError(reason, err)
	}
	st.Backend = enc
	if ok && entry.ControlWait {
		return &types.SuspendError{Reason: types.AwaitingControl, WakeAt: entry.WakeAt}, nil
	}
	return &types.SuspendError{Reason: types.HumanApproval, Step: approvalStep(ctx)}, nil
}

// bindSuspendedChild names a parked child's batch slot as the active
// suspension and records the child token it resumes under, keeping the
// queue siblings, settled results and other parked children untouched for
// the resumed chain routing.
func bindSuspendedChild(st *runtime.State, callID string, token types.ResumeToken) error {
	b, err := decodeNativeBackend(*st)
	if err != nil {
		return err
	}
	if b.Driver == nil || b.Driver.Batch == nil {
		return fmt.Errorf("%w: suspended call %q without a batch continuation", types.ErrCheckpointIncompatible, callID)
	}
	batch := b.Driver.Batch
	batch.SuspendedCall = callID
	if token != "" {
		if batch.ChildTokens == nil {
			batch.ChildTokens = make(map[string]types.ResumeToken)
		}
		batch.ChildTokens[callID] = token
	}
	enc, err := encodeNativeBackend(b)
	if err != nil {
		return err
	}
	st.Backend = enc
	return nil
}

// validateNativeContinuation refuses a driver record a resume cannot
// honour: unknown versions, a batch whose settled slots contradict their
// calls, or a pending ask without its own unresolved slot. A populated
// result ID must name its own call, so a result can never be attached to
// a different call across a checkpoint.
func validateNativeContinuation(p *nativeProgress, pending []types.ToolUse) error {
	if p == nil {
		return nil
	}
	if p.Version < 1 || p.Version > nativeProgressVersion {
		return fmt.Errorf("%w: unsupported native driver record version %d", types.ErrCheckpointIncompatible, p.Version)
	}
	if err := validateRetryProgress(p); err != nil {
		return err
	}
	if p.ToolCalls < 0 {
		return fmt.Errorf("%w: negative native driver tool call total", types.ErrCheckpointIncompatible)
	}
	if p.Batch == nil {
		if len(pending) > 0 {
			return fmt.Errorf("%w: pending calls without a batch continuation", types.ErrCheckpointIncompatible)
		}
		return nil
	}
	if p.ToolCalls < len(p.Batch.Calls) {
		return fmt.Errorf("%w: native driver tool call total below the recorded batch", types.ErrCheckpointIncompatible)
	}
	if len(p.Batch.Calls) != len(p.Batch.Results) {
		return fmt.Errorf("%w: native batch calls and results lengths differ", types.ErrCheckpointIncompatible)
	}
	seen := map[string]bool{}
	for i, cu := range p.Batch.Calls {
		if cu.ID == "" {
			return fmt.Errorf("%w: native batch call %d missing id", types.ErrCheckpointIncompatible, i)
		}
		if seen[cu.ID] {
			return fmt.Errorf("%w: duplicate native batch call id %q", types.ErrCheckpointIncompatible, cu.ID)
		}
		seen[cu.ID] = true
		if id := p.Batch.Results[i].ID; id != "" && id != cu.ID {
			return fmt.Errorf("%w: native batch result %d names call %q, want %q", types.ErrCheckpointIncompatible, i, id, cu.ID)
		}
	}
	slot := map[string]int{}
	for i, cu := range p.Batch.Calls {
		slot[cu.ID] = i
	}
	for _, pu := range pending {
		i, ok := slot[pu.ID]
		if !ok || p.Batch.Results[i].ID != "" {
			return fmt.Errorf("%w: pending call %q has no unresolved batch slot", types.ErrCheckpointIncompatible, pu.ID)
		}
	}
	if id := p.Batch.SuspendedCall; id != "" {
		i, ok := slot[id]
		if !ok || p.Batch.Results[i].ID != "" {
			return fmt.Errorf("%w: suspended call %q has no unresolved batch slot", types.ErrCheckpointIncompatible, id)
		}
	}
	for id := range p.Batch.ChildTokens {
		i, ok := slot[id]
		if !ok || p.Batch.Results[i].ID != "" {
			return fmt.Errorf("%w: child token for %q has no unresolved batch slot", types.ErrCheckpointIncompatible, id)
		}
	}
	for id := range p.Batch.Pending {
		i, ok := slot[id]
		if !ok || p.Batch.Results[i].ID != "" {
			return fmt.Errorf("%w: pending decision for %q has no unresolved batch slot", types.ErrCheckpointIncompatible, id)
		}
	}
	return nil
}

type replayKey struct{}

// withPendingReplay marks a drive that re-enters the batch phase with a
// decision already applied to its state: its pending calls replay from the
// state instead of the per-run scope a model turn parks.
func withPendingReplay(ctx context.Context) context.Context {
	return context.WithValue(ctx, replayKey{}, true)
}

func pendingReplayFrom(ctx context.Context) bool {
	v, _ := ctx.Value(replayKey{}).(bool)
	return v
}

// stashPendingBatchCalls writes a model turn's pending calls into the
// durable driver record before the native runtime advances to the batch
// phase, so a preemption between the two preserves them for resume. The
// cumulative admitted total and retry progress carry through unchanged.
func stashPendingBatchCalls(st runtime.State, calls []types.ToolUse) (runtime.State, error) {
	rec, err := decodeNativeBackend(st)
	if err != nil {
		return st, err
	}
	admitted := 0
	var priorRetry *nativeRetry
	if rec.Driver != nil {
		admitted = rec.Driver.ToolCalls
		priorRetry = rec.Driver.Retry
	}
	b := nativeBackend{
		Phase: "batch",
		Driver: &nativeProgress{
			Version:   nativeProgressVersion,
			ToolCalls: admitted,
			Batch: &nativeBatchContinuation{
				Calls:   append([]types.ToolUse(nil), calls...),
				Results: make([]types.ToolResult, len(calls)),
			},
			Retry: priorRetry,
		},
	}
	enc, err := encodeNativeBackend(b)
	if err != nil {
		return st, err
	}
	st.Backend = enc
	return st, nil
}

// pendingBatchUnstarted reports whether a driver batch record holds calls
// that were never gated or executed: no pending ask names them and every
// result slot is still unresolved.
func pendingBatchUnstarted(b *nativeBatchContinuation) bool {
	if b == nil || len(b.Calls) == 0 || len(b.Results) != len(b.Calls) {
		return false
	}
	for _, res := range b.Results {
		if res.ID != "" {
			return false
		}
	}
	return true
}

type appenderKey struct{}

func withHistoryAppender(ctx context.Context, h HistoryAppender) context.Context {
	return context.WithValue(ctx, appenderKey{}, h)
}

func historyAppenderFrom(ctx context.Context) HistoryAppender {
	h, _ := ctx.Value(appenderKey{}).(HistoryAppender)
	return h
}

// admittedToolKey carries the tool-call total a run already admitted from
// its durable driver record to the reservation seam, so a re-entered drive
// re-admits that many slots before any new batch.
type admittedToolKey struct{}

func withAdmittedToolTotal(ctx context.Context, total int) context.Context {
	return context.WithValue(ctx, admittedToolKey{}, total)
}

func admittedToolTotalFrom(ctx context.Context) (int, bool) {
	v, ok := ctx.Value(admittedToolKey{}).(int)
	return v, ok
}

// countPrepaidCalls counts the batch calls whose ids a prior drive already
// admitted, so replaying them spends no new tool-call slot.
func countPrepaidCalls(calls []types.ToolUse, admitted []string) int {
	if len(admitted) == 0 {
		return 0
	}
	seen := make(map[string]struct{}, len(admitted))
	for _, id := range admitted {
		if id != "" {
			seen[id] = struct{}{}
		}
	}
	n := 0
	for _, call := range calls {
		if _, ok := seen[call.ID]; ok {
			n++
		}
	}
	return n
}

// batchEffect settles one turn's batch under the batch protocol: the gate
// decides every call before the first one executes, allowed calls run in
// call order through the scheduler, denials render as Failed(Permanent)
// results at their index, and the first ask suspends the batch as a
// SuspendError the caller persists — never an ordinary failed tool result.
// It appends the assistant message with its calls and the settled results
// in call order. A turn with any committed call appends before execution;
// a read-only turn joins the assistant message and its results into one
// append at settlement. It adds the batch's reservation spend to the
// per-run scope. The batch runs even when the context is already
// cancelled, so an
// in-flight side effect finishes under the injected shield; after it the
// run stops.
// approvalStep follows the governed call's step approval onto the
// suspension, so the checkpoint keeps naming the definition step across
// resume.
func approvalStep(ctx context.Context) *types.StepApproval {
	if a, ok := types.StepApprovalFrom(ctx); ok {
		return &a
	}
	return nil
}

func batchEffect(ctx context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
	env := turnEnvFrom(ctx)
	c := env.c
	calls := env.calls
	encode := c.encodeBackend
	if encode == nil {
		encode = encodeNativeBackend
	}
	if len(calls) == 0 && len(st.Pending) > 0 && pendingReplayFrom(ctx) {
		// A resumed or recovered drive re-enters the batch phase from the
		// checkpointed state alone. With a driver record only the active
		// ask replays; without one the pending calls replay as one gated
		// batch, because nothing names the queue head as decided.
		b, derr := decodeNativeBackend(st)
		if derr != nil {
			return st, nil, runtime.Continue, derr
		}
		if b.Driver != nil && b.Driver.Batch != nil {
			return replayAskEffect(ctx, st)
		}
		calls = st.Pending
		env.calls = calls
	} else if len(calls) == 0 && len(st.Pending) == 0 {
		// A preempted drive re-enters the batch phase with the pending
		// calls in the driver record and no approval queue; run the normal
		// gate and execution path over them.
		b, derr := decodeNativeBackend(st)
		if derr != nil {
			return st, nil, runtime.Continue, derr
		}
		if b.Driver != nil && b.Driver.Batch != nil && pendingBatchUnstarted(b.Driver.Batch) {
			calls = append([]types.ToolUse(nil), b.Driver.Batch.Calls...)
			env.calls = calls
			if env.turn == 0 && st.Turn > 0 {
				env.turn = st.Turn
			}
		}
	}
	if len(calls) == 0 {
		// The batch already settled before the suspension (delivered or
		// rejected pending calls): nothing to gate or execute.
		return st, nil, runtime.Continue, nil
	}
	turn := env.turn
	msgs := &env.msgs
	used := env.used
	limits := c.limits
	if limits.MaxToolCalls <= 0 {
		limits.MaxToolCalls = math.MaxInt
	}
	gate := c.gate
	if gate == nil {
		gate = func(context.Context, types.ToolUse) runtime.BatchDecision {
			return runtime.BatchDecision{Outcome: runtime.BatchAllow}
		}
	}
	pendingDecisions := map[string]nativePendingEntry{}
	baseGate := gate
	gate = func(ctx context.Context, call types.ToolUse) runtime.BatchDecision {
		decision := baseGate(ctx, call)
		switch decision.Outcome {
		case runtime.BatchAsk:
			pendingDecisions[call.ID] = nativePendingEntry{Taints: slices.Clone(decision.Taints)}
		case runtime.BatchControlWait:
			pendingDecisions[call.ID] = nativePendingEntry{ControlWait: true, WakeAt: decision.WakeAt}
		}
		return decision
	}
	rec, derr := decodeNativeBackend(st)
	if derr != nil {
		return st, nil, runtime.Continue, derr
	}
	assistantPersisted := rec.Driver != nil && rec.Driver.AssistantPersisted
	asst := types.Message{ID: assistantID(turn), Role: types.RoleAssistant}
	retainReasoning(&asst, env.reasoning)
	for _, cu := range calls {
		asst.Blocks = append(asst.Blocks, cu)
	}
	asst = stampRuntimeRun(ctx, asst)
	effects := make([]types.Effect, len(calls))
	for i, call := range calls {
		e := types.SideEffect
		if c.scheduler.EffectOf != nil {
			switch got := c.scheduler.EffectOf(call); got {
			case types.ReadOnly, types.Idempotent, types.SideEffect:
				e = got
			}
		}
		effects[i] = e
	}
	shape := ShapeFor(effects...)
	if assistantPersisted {
		// The recovered batch's assistant turn is already durable: append
		// results only and keep the loaded assistant in the working
		// history instead of adding it a second time.
		shape = ShapeBeforeBatch
	} else {
		*msgs = append(*msgs, asst)
		if shape == ShapeBeforeBatch {
			if err := appendHistory(ctx, historyAppenderFrom(ctx), &st, asst); err != nil {
				return st, nil, runtime.Continue, err
			}
		}
	}
	admitted := 0
	var priorRetry *nativeRetry
	if rec.Driver != nil {
		admitted = rec.Driver.ToolCalls
		priorRetry = rec.Driver.Retry
	}
	base := admitted
	prepaid := 0
	if p := progressStateOf(c); p != nil {
		p.ensure(ctx)
		if len(p.admitted) > base {
			base = len(p.admitted)
		}
		prepaid = countPrepaidCalls(calls, p.admitted)
	}
	if base > used {
		used = base
	}
	used -= prepaid
	if used < 0 {
		used = 0
	}
	refund := func() {}
	if c.reserve != nil {
		ctx = withAdmittedToolTotal(ctx, used)
		rctx, r, err := c.reserve(ctx, len(calls))
		if err != nil {
			return st, nil, runtime.Continue, err
		}
		ctx, refund = rctx, r
	}
	exec := c.exec
	if exec == nil {
		exec = func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			return CallTool(ctx, c.tools, call.Name, call.Args)
		}
	}

	var suspendMu sync.Mutex
	suspendedByCall := map[string]*types.SuspendError{}
	report, err := runtime.Batch{
		Calls:     calls,
		Limits:    limits,
		Used:      used,
		Gate:      gate,
		Scheduler: c.scheduler,
		Exec: func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			var res types.ToolResult
			var err error
			if shadowRun(ctx) {
				res, err = env.shadowCall(ctx, call)
			} else {
				res, err = governedAskExec(ctx, env, exec, call)
			}
			if err == nil {
				res.ID = call.ID
			}
			if susp, ok := errors.AsType[*types.SuspendError](err); ok {
				suspendMu.Lock()
				if _, seen := suspendedByCall[call.ID]; !seen {
					suspendedByCall[call.ID] = susp
				}
				suspendMu.Unlock()
			}
			return res, err
		},
	}.Run(ctx)
	if err != nil {
		refund()
		if errors.Is(err, types.ErrBatchOverrun) {
			return st, nil, runtime.Continue, &types.LimitExceededError{
				Limit: "MaxToolCalls",
				Value: float64(used + len(calls)),
			}
		}
		// Tools raised suspensions themselves, typically sub-flows whose
		// child levels already parked under their own tokens: persist the
		// settled siblings, bind every parked call as a pending queue
		// entry with its child token, and never record runtime.Batch's
		// synthesized not-executed placeholder for a parked child.
		parked := make([]types.ToolUse, 0, len(calls))
		childTokens := map[string]types.ResumeToken{}
		var headSusp *types.SuspendError
		for _, call := range calls {
			suspendMu.Lock()
			susp, ok := suspendedByCall[call.ID]
			suspendMu.Unlock()
			if !ok {
				continue
			}
			parked = append(parked, call)
			if susp.Token != "" {
				childTokens[call.ID] = susp.Token
			}
			if headSusp == nil {
				headSusp = susp
			}
		}
		if len(parked) > 0 {
			suspID := parked[0].ID
			index := make(map[string]int, len(calls))
			for i, call := range calls {
				index[call.ID] = i
			}
			parkedIDs := make(map[string]bool, len(parked))
			for _, call := range parked {
				parkedIDs[call.ID] = true
			}
			aligned := make([]types.ToolResult, len(calls))
			results := types.Message{ID: resultID(turn), Role: types.RoleUser}
			for _, br := range report.Results {
				if br.Call.ID == "" || parkedIDs[br.Call.ID] {
					continue
				}
				i, ok := index[br.Call.ID]
				if !ok {
					continue
				}
				res := br.Result
				res.ID = br.Call.ID
				aligned[i] = res
				results.Blocks = append(results.Blocks, res)
			}
			results = stampRuntimeRun(ctx, results)
			settled := make([]types.ToolResult, 0, len(results.Blocks))
			for _, b := range results.Blocks {
				if res, ok := b.(types.ToolResult); ok {
					settled = append(settled, res)
				}
			}
			if shape == ShapeBeforeBatch {
				if len(settled) > 0 {
					writeCtx, cancelWrite := completionContext(ctx)
					aerr := appendHistory(writeCtx, historyAppenderFrom(ctx), &st, results)
					cancelWrite()
					if aerr != nil {
						return st, nil, runtime.Continue, fmt.Errorf("append settled batch results: %w", aerr)
					}
				}
			} else {
				writeCtx, cancelWrite := completionContext(ctx)
				msgsToAppend := []types.Message{asst}
				if len(settled) > 0 {
					msgsToAppend = append(msgsToAppend, results)
				}
				aerr := appendHistory(writeCtx, historyAppenderFrom(ctx), &st, msgsToAppend...)
				cancelWrite()
				if aerr != nil {
					return st, nil, runtime.Continue, fmt.Errorf("append suspended batch: %w", aerr)
				}
				*msgs = append(*msgs, msgsToAppend...)
			}
			if env.sink != nil {
				for _, res := range settled {
					env.emitToolFinished(ctx, res)
				}
			}
			total := used + len(calls)
			pending := make([]types.ToolUse, 0, len(parked)+len(calls))
			seen := make(map[string]bool, len(calls))
			for _, call := range parked {
				pending = append(pending, call)
				seen[call.ID] = true
			}
			if report.Suspend != nil {
				for _, p := range report.Suspend.Pending {
					if seen[p.ID] {
						continue
					}
					if i, ok := index[p.ID]; ok && aligned[i].ID != "" {
						continue
					}
					pending = append(pending, p)
					seen[p.ID] = true
				}
			}
			b := nativeBackend{
				Phase: "batch",
				Driver: &nativeProgress{
					Version:            nativeProgressVersion,
					ToolCalls:          total,
					AssistantPersisted: assistantPersisted,
					Batch: &nativeBatchContinuation{
						Calls:         calls,
						Results:       aligned,
						SuspendedCall: suspID,
						ChildTokens:   childTokens,
						Pending:       selectPendingDecisions(pending, pendingDecisions),
					},
					Retry: priorRetry,
				},
			}
			enc, encErr := encode(b)
			if encErr != nil {
				return st, nil, runtime.Continue, continuationEncodeError(headSusp.Reason, encErr)
			}
			st.Pending = pending
			st.Backend = enc
			env.used = total
			return st, nil, runtime.Continue, headSusp
		}
		// The batch aborted mid-flight after the assistant message reached
		// history: close the record with the settled results plus a
		// not_executed result per call that never produced one, or the
		// session ends with dangling tool_use blocks no provider will
		// assemble.
		settledByID := make(map[string]types.ToolResult, len(report.Results))
		for _, br := range report.Results {
			if br.Result.ID != "" {
				settledByID[br.Call.ID] = br.Result
			}
		}
		aborted := types.Message{ID: resultID(turn), Role: types.RoleUser}
		for _, call := range calls {
			if res, ok := settledByID[call.ID]; ok {
				aborted.Blocks = append(aborted.Blocks, res)
				continue
			}
			aborted.Blocks = append(aborted.Blocks, types.ToolResult{
				ID:      call.ID,
				Outcome: types.Failed,
				Error:   &types.ToolError{Kind: types.Permanent, Message: runtime.NotExecutedPrefix + err.Error()},
			})
		}
		aborted = stampRuntimeRun(ctx, aborted)
		*msgs = append(*msgs, aborted)
		writeCtx, cancelWrite := completionContext(ctx)
		aerr := appendHistory(writeCtx, historyAppenderFrom(ctx), &st, batchAppendMessages(shape, asst, aborted)...)
		cancelWrite()
		if aerr != nil {
			return st, nil, runtime.Continue, errors.Join(err, fmt.Errorf("append aborted batch results: %w", aerr))
		}
		return st, nil, runtime.Continue, err
	}

	unsettled := map[string]bool{}
	if report.Suspend != nil {
		unsettled[report.Suspend.Call.ID] = true
		for _, p := range report.Suspend.Pending {
			unsettled[p.ID] = true
		}
	}
	index := make(map[string]int, len(calls))
	for i, cu := range calls {
		index[cu.ID] = i
	}
	// The continuation is index-aligned with the gated batch: an
	// unsettled ask keeps its empty-ID slot so the record can name it as
	// the one active ask on resume.
	aligned := make([]types.ToolResult, len(calls))
	settled := make([]types.ToolResult, 0, len(calls))
	for _, br := range report.Results {
		if unsettled[br.Call.ID] {
			continue
		}
		i, ok := index[br.Call.ID]
		if !ok {
			continue
		}
		res := br.Result
		res.ID = br.Call.ID
		aligned[i] = res
		settled = append(settled, res)
	}
	results := types.Message{ID: resultID(turn), Role: types.RoleUser}
	for _, res := range settled {
		results.Blocks = append(results.Blocks, res)
	}
	// Reconciliation belongs to the continuing path only. A batch that
	// suspends for approval has not settled its ask: the pending call
	// keeps its empty slot and the resume owns the outcome, so neither a
	// journal enumeration nor a verified rewrite may touch it here.
	if c.verifier != nil && c.journal != nil && report.Suspend == nil {
		info, ok := types.RunInfoFrom(ctx)
		if !ok || info.SessionID == "" {
			return st, nil, runtime.Continue, fmt.Errorf("verify unknown result: missing session identity")
		}
		entries, err := c.journal.Unknown(ctx, info.SessionID)
		if err != nil {
			return st, nil, runtime.Continue, fmt.Errorf("enumerate unknown journal entries: %w", err)
		}
		for i, res := range settled {
			if res.Outcome != types.Unknown {
				continue
			}
			for _, call := range calls {
				if call.ID != res.ID {
					continue
				}
				effect := types.SideEffect
				if c.scheduler.EffectOf != nil {
					effect = c.scheduler.EffectOf(call)
				}
				if effect != types.SideEffect {
					break
				}
				for _, entry := range entries {
					if entry.Key != call.ID {
						continue
					}
					verified, settledOK, verr := c.verifier.Reconcile(ctx, entry.Tool, entry.Args, types.CallKey{SessionID: info.SessionID, CallID: entry.Key + "/verify"}, entry.Result)
					if verr != nil {
						return st, nil, runtime.Continue, fmt.Errorf("reconcile unknown tool result: %w", verr)
					}
					if settledOK {
						verified.ID = call.ID
						settled[i] = verified
						aligned[index[call.ID]] = verified
					}
					break
				}
				break
			}
		}
		results.Blocks = results.Blocks[:0]
		for _, res := range settled {
			results.Blocks = append(results.Blocks, res)
		}
	}
	// A provider-executed call skips the tool chain's journal step when its
	// effect is read-only, so the settled result is journaled here: a
	// recovery re-drive replays it instead of re-billing the provider.
	if c.journal != nil && report.Suspend == nil && !shadowRun(ctx) {
		if info, ok := types.RunInfoFrom(ctx); ok && info.SessionID != "" {
			for i, res := range settled {
				call := calls[index[res.ID]]
				spec, isProvider := providerSpecOf(c.specs, call.Name)
				if !isProvider {
					continue
				}
				key := types.CallKey{SessionID: info.SessionID, CallID: res.ID}
				entry, created, err := c.journal.Reserve(ctx, key, call.Name, ToolFingerprint(spec, json.RawMessage(call.Args)), json.RawMessage(call.Args))
				if err != nil {
					return st, nil, runtime.Continue, fmt.Errorf("reserve provider call %s: %w", call.Name, err)
				}
				if !created {
					settled[i] = entry.Result
					aligned[index[res.ID]] = entry.Result
					continue
				}
				if err := c.journal.Complete(ctx, key, res); err != nil {
					return st, nil, runtime.Continue, fmt.Errorf("complete provider call %s: %w", call.Name, err)
				}
			}
			results.Blocks = results.Blocks[:0]
			for _, res := range settled {
				results.Blocks = append(results.Blocks, res)
			}
		}
	}
	results = stampRuntimeRun(ctx, results)
	*msgs = append(*msgs, results)
	// Results persist before any acknowledgement or suspension: a result
	// a resume cannot find in the session log was never settled. A
	// step-end turn joins the assistant message and the results into one
	// append.
	writeCtx, cancelWrite := completionContext(ctx)
	aerr := appendHistory(writeCtx, historyAppenderFrom(ctx), &st, batchAppendMessages(shape, asst, results)...)
	cancelWrite()
	if aerr != nil {
		return st, nil, runtime.Continue, aerr
	}
	if env.sink != nil {
		for _, res := range settled {
			env.emitToolFinished(ctx, res)
		}
	}
	// The batch phase marker is a string literal: the runtime's phase
	// constants are unexported there. ToolCalls carries the cumulative
	// admitted total, so a re-entered drive restores every earlier
	// admission instead of only this batch's slots.
	b := nativeBackend{
		Phase: "batch",
		Driver: &nativeProgress{
			Version:            nativeProgressVersion,
			ToolCalls:          used + len(calls),
			AssistantPersisted: assistantPersisted,
			Batch:              &nativeBatchContinuation{Calls: calls, Results: aligned},
			Retry:              priorRetry,
		},
	}
	if report.Suspend != nil {
		b.Driver.Batch.Taints = report.Suspend.Taints
		b.Driver.Batch.Pending = selectPendingDecisions(report.Suspend.Pending, pendingDecisions)
		if report.Suspend.ControlWait {
			b.Driver.Batch.Ready = true
		}
	}
	enc, err := encode(b)
	if err != nil {
		if report.Suspend != nil {
			reason := types.HumanApproval
			if report.Suspend.ControlWait {
				reason = types.AwaitingControl
			}
			return st, nil, runtime.Continue, continuationEncodeError(reason, err)
		}
		return st, nil, runtime.Continue, err
	}
	st.Backend = enc
	env.used = used + report.Spent
	if report.Suspend != nil {
		st.Pending = report.Suspend.Pending
		if report.Suspend.ControlWait {
			return st, nil, runtime.SuspendedStatus, &types.SuspendError{Reason: types.AwaitingControl, WakeAt: report.Suspend.WakeAt}
		}
		return st, nil, runtime.SuspendedStatus, &types.SuspendError{Reason: types.HumanApproval, Step: approvalStep(ctx)}
	}
	if c.limits.MaxToolCalls > 0 && used+len(calls) >= c.limits.MaxToolCalls {
		env.calls = nil
		return st, []types.Event{types.Done{Reason: types.StopLimit}}, runtime.DoneStatus, nil
	}
	env.calls = nil
	if c.poll == nil {
		return st, nil, runtime.Continue, nil
	}
	if stop := c.poll(); stop != "" && stop != types.StopCompleted {
		return st, []types.Event{types.Done{Reason: stop}}, runtime.DoneStatus, nil
	}
	return st, nil, runtime.Continue, nil
}

// replayAskEffect settles one active ask when a drive re-enters the batch
// phase from the checkpointed state. Only Pending[0] is active: the queue
// tail stays pending until it becomes the head, and no model call or new
// reservation runs between asks. An undecided ask suspends the head again;
// a decided ask re-consults the gate — a live Deny or taint denial still
// wins — executes the one allowed call through the governed path under a
// prepaid one-call batch, or settles the denial. The result persists
// before any acknowledgement, and a remaining queue suspends the next ask
// immediately.
func replayAskEffect(ctx context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
	env := turnEnvFrom(ctx)
	c := env.c
	b, err := decodeNativeBackend(st)
	if err != nil {
		return st, nil, runtime.Continue, err
	}
	if b.Driver == nil || b.Driver.Batch == nil {
		return st, nil, runtime.Continue, fmt.Errorf("%w: pending calls without a batch continuation", types.ErrCheckpointIncompatible)
	}
	head := st.Pending[0]
	slot := -1
	for i, cu := range b.Driver.Batch.Calls {
		if cu.ID == head.ID {
			slot = i
			break
		}
	}
	if slot < 0 {
		return st, nil, runtime.Continue, fmt.Errorf("%w: pending call %q has no batch slot", types.ErrCheckpointIncompatible, head.ID)
	}
	if providerSpec(env.c.specs, head.Name) {
		enc, cerr := replayProviderApproval(&st, b, slot)
		if cerr != nil {
			return st, nil, runtime.Continue, cerr
		}
		st.Backend = enc
		return st, nil, runtime.Continue, nil
	}
	batch := b.Driver.Batch
	entry, hasEntry := pendingDecisionFor(batch, head.ID)
	if !batch.Ready {
		if hasEntry && entry.ControlWait {
			// The queue head just became active with a recorded control
			// wait: arm its saved deadline for the client and mark it
			// ready for the wake resume that re-gates it.
			batch.Ready = true
			batch.Taints = nil
			enc, cerr := encodeNativeBackend(b)
			if cerr != nil {
				return st, nil, runtime.Continue, continuationEncodeError(types.AwaitingControl, cerr)
			}
			st.Backend = enc
			return st, nil, runtime.SuspendedStatus, &types.SuspendError{Reason: types.AwaitingControl, WakeAt: entry.WakeAt}
		}
		if hasEntry {
			batch.Taints = slices.Clone(entry.Taints)
			enc, cerr := encodeNativeBackend(b)
			if cerr != nil {
				return st, nil, runtime.Continue, continuationEncodeError(types.HumanApproval, cerr)
			}
			st.Backend = enc
		}
		// The client never decided, or decided without reaching quorum:
		// the same head asks again under a fresh token.
		return st, nil, runtime.SuspendedStatus, &types.SuspendError{Reason: types.HumanApproval, Step: approvalStep(ctx)}
	}
	gate := c.gate
	if gate == nil {
		gate = func(context.Context, types.ToolUse) runtime.BatchDecision {
			return runtime.BatchDecision{Outcome: runtime.BatchAllow}
		}
	}
	var res types.ToolResult
	switch d := gate(ctx, head); d.Outcome {
	case runtime.BatchAsk:
		batch.Ready = false
		recordPendingDecision(batch, head.ID, nativePendingEntry{Taints: slices.Clone(d.Taints)})
		batch.Taints = slices.Clone(d.Taints)
		enc, cerr := encodeNativeBackend(b)
		if cerr != nil {
			return st, nil, runtime.Continue, continuationEncodeError(types.HumanApproval, cerr)
		}
		st.Backend = enc
		return st, nil, runtime.SuspendedStatus, &types.SuspendError{Reason: types.HumanApproval, Step: approvalStep(ctx)}
	case runtime.BatchControlWait:
		batch.Ready = true
		recordPendingDecision(batch, head.ID, nativePendingEntry{ControlWait: true, WakeAt: d.WakeAt})
		batch.Taints = nil
		enc, cerr := encodeNativeBackend(b)
		if cerr != nil {
			return st, nil, runtime.Continue, continuationEncodeError(types.AwaitingControl, cerr)
		}
		st.Backend = enc
		return st, nil, runtime.SuspendedStatus, &types.SuspendError{Reason: types.AwaitingControl, WakeAt: d.WakeAt}
	case runtime.BatchDeny, runtime.BatchTaintDenied:
		res = types.ToolResult{
			ID:      head.ID,
			Outcome: types.Failed,
			Error:   &types.ToolError{Kind: types.Permanent, Message: runtime.NotExecutedPrefix + d.Reason},
		}
	default:
		if shadowRun(ctx) {
			// A resumed shadow run never executes a tool.
			res = env.settleShadow(ctx, head)
			break
		}
		res, err = runApprovedAsk(ctx, env, head)
		if err != nil {
			if se, ok := errors.AsType[*types.SuspendError](err); ok {
				if berr := bindSuspendedChild(&st, head.ID, se.Token); berr != nil {
					return st, nil, runtime.Continue, berr
				}
			}
			return st, nil, runtime.Continue, err
		}
	}
	if err := persistAskResult(ctx, &st, res); err != nil {
		return st, nil, runtime.Continue, err
	}
	if err := settleNativePending(&st, res); err != nil {
		return st, nil, runtime.Continue, err
	}
	if env.sink != nil {
		env.emitToolFinished(ctx, res)
	}
	if len(st.Pending) > 0 {
		susp, aerr := armPendingHead(ctx, &st)
		if aerr != nil {
			return st, nil, runtime.Continue, aerr
		}
		return st, nil, runtime.SuspendedStatus, susp
	}
	if c.limits.MaxToolCalls > 0 && b.Driver.ToolCalls >= c.limits.MaxToolCalls {
		env.calls = nil
		return st, []types.Event{types.Done{Reason: types.StopLimit}}, runtime.DoneStatus, nil
	}
	env.calls = nil
	if c.poll == nil {
		return st, nil, runtime.Continue, nil
	}
	if stop := c.poll(); stop != "" && stop != types.StopCompleted {
		return st, []types.Event{types.Done{Reason: stop}}, runtime.DoneStatus, nil
	}
	return st, nil, runtime.Continue, nil
}

// runApprovedAsk executes the one decided call through the governed call
// path under a prepaid one-call batch: the slot was authorized when the
// batch was first admitted, so the local bound caps the single execution
// and the report's spend never re-charges the run.
func runApprovedAsk(ctx context.Context, env *turnEnv, call types.ToolUse) (types.ToolResult, error) {
	exec := env.c.exec
	if exec == nil {
		exec = func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			return CallTool(ctx, env.c.tools, call.Name, call.Args)
		}
	}
	if s, ok := chains.LimitsStateFrom(ctx); ok {
		// The batch admitted this call when it first reserved its slots:
		// replaying it consumes a prepaid slot so the settled ask never
		// charges the tool total twice, mirroring the foreign admission
		// replay. Without a ledger in the context the batch runs as before.
		ctx = s.ReplayReservation(ctx, 1)
	}
	report, err := runtime.Batch{
		Calls:  []types.ToolUse{call},
		Limits: types.RunLimits{MaxToolCalls: 1},
		Gate: func(context.Context, types.ToolUse) runtime.BatchDecision {
			return runtime.BatchDecision{Outcome: runtime.BatchAllow}
		},
		Exec: func(ctx context.Context, call types.ToolUse) (types.ToolResult, error) {
			return governedAskExec(ctx, env, exec, call)
		},
	}.Run(ctx)
	if err != nil {
		return types.ToolResult{}, err
	}
	if len(report.Results) == 0 {
		return types.ToolResult{}, fmt.Errorf("%w: approved ask %q produced no result", types.ErrCheckpointIncompatible, call.ID)
	}
	res := report.Results[0].Result
	res.ID = call.ID
	return res, nil
}

// governedAskExec runs one call through the governed path with its
// original identity, streaming the start and outcome and rendering an
// ordinary failure as a permanent not-executed result.
func governedAskExec(ctx context.Context, env *turnEnv, exec func(context.Context, types.ToolUse) (types.ToolResult, error), call types.ToolUse) (types.ToolResult, error) {
	if res, ok := validateCompletion(call); !ok {
		return res, nil
	}
	if env.sink != nil {
		env.sink.Emit(ctx, types.ToolStarted{Turn: env.turn, Call: call})
	}
	tctx, endTool := startSpan(ctx, telemetryFrom(ctx), SpanTool,
		types.String(types.KeyToolName, call.Name),
	)
	res, err := exec(tctx, call)
	if err != nil {
		if ctx.Err() != nil {
			endTool(types.String(types.KeyToolOutcome, outcomeName(res)))
			return types.ToolResult{}, ctx.Err()
		}
		if isControlError(err) {
			endTool(types.String(types.KeyToolOutcome, outcomeName(res)))
			return types.ToolResult{}, err
		}
		res = types.ToolResult{
			ID:      call.ID,
			Outcome: types.Failed,
			Error:   &types.ToolError{Kind: types.Permanent, Message: runtime.NotExecutedPrefix + err.Error()},
		}
	}
	endTool(types.String(types.KeyToolOutcome, outcomeName(res)))
	res.ID = call.ID
	// A tool author does not set provenance: the call path does, or the
	// result reads as system content downstream and taint and fencing skip it.
	res.Origin = types.Origin{Kind: types.OriginTool, Name: call.Name}
	return res, nil
}

// persistAskResult appends the settled active ask's result in one append
// before any acknowledgement, so the record's populated slot and the
// session log agree on what is durable.
func persistAskResult(ctx context.Context, st *runtime.State, res types.ToolResult) error {
	msg := types.Message{ID: resultID(st.Turn) + "-" + res.ID, Role: types.RoleUser, Blocks: []types.Block{res}}
	msg = stampRuntimeRun(ctx, msg)
	msg = stampResumeSettlement(ctx, msg)
	if err := appendHistory(ctx, historyAppenderFrom(ctx), st, msg); err != nil {
		return fmt.Errorf("append ask result: %w", err)
	}
	if env := turnEnvFrom(ctx); env != nil {
		env.msgs = append(env.msgs, msg)
	}
	return nil
}

// settleNativePending fills the active ask's index-aligned slot with its
// result, removes only the head from the pending queue and clears Ready,
// then writes the updated driver record back into the state. It appends
// no history: the caller persists the result first.
func settleNativePending(st *runtime.State, res types.ToolResult) error {
	b, err := decodeNativeBackend(*st)
	if err != nil {
		return err
	}
	if b.Driver == nil || b.Driver.Batch == nil || len(st.Pending) == 0 {
		return fmt.Errorf("%w: settling without an active ask", types.ErrCheckpointIncompatible)
	}
	head := st.Pending[0]
	settled := false
	for i, cu := range b.Driver.Batch.Calls {
		if cu.ID != head.ID {
			continue
		}
		if b.Driver.Batch.Results[i].ID != "" {
			return fmt.Errorf("%w: batch slot for %q is already settled", types.ErrCheckpointIncompatible, head.ID)
		}
		b.Driver.Batch.Results[i] = res
		settled = true
		break
	}
	if !settled {
		return fmt.Errorf("%w: pending call %q has no batch slot", types.ErrCheckpointIncompatible, head.ID)
	}
	st.Pending = st.Pending[1:]
	delete(b.Driver.Batch.ChildTokens, head.ID)
	delete(b.Driver.Batch.Pending, head.ID)
	b.Driver.Batch.Ready = false
	if len(st.Pending) > 0 && b.Driver.Batch.Pending != nil {
		if entry, ok := b.Driver.Batch.Pending[st.Pending[0].ID]; ok {
			b.Driver.Batch.Taints = slices.Clone(entry.Taints)
		} else {
			b.Driver.Batch.Taints = nil
		}
	}
	enc, err := encodeNativeBackend(b)
	if err != nil {
		return err
	}
	st.Backend = enc
	return nil
}

// reconcileEntries reconciles each Unknown journal entry it is handed: one
// Reconcile call per entry, with the arguments and result the journal
// reserved. A settled entry's result is written into the state's durable
// batch record and its key reported in settled; an entry Verify cannot
// settle keeps its key in uncertain. An unbound audit log returns fatal
// with the entry left Unknown; every other Reconcile error leaves the
// entry Unknown and only its key uncertain.
func reconcileEntries(ctx context.Context, sessionID string, v types.Verifier, entries []stores.Entry, st *runtime.State) (settled, uncertain []types.CallKey, err error) {
	for _, e := range entries {
		key := types.CallKey{SessionID: sessionID, CallID: e.Key}
		res, ok, rerr := v.Reconcile(ctx, e.Tool, e.Args, types.CallKey{SessionID: sessionID, CallID: e.Key + "/verify"}, e.Result)
		if rerr != nil {
			if errors.Is(rerr, types.ErrVerifyAuditUnbound) {
				return settled, uncertain, fmt.Errorf("reconcile %s: %w", e.Key, rerr)
			}
			uncertain = append(uncertain, key)
			continue
		}
		if !ok {
			uncertain = append(uncertain, key)
			continue
		}
		if aerr := applySettledResult(st, res); aerr != nil {
			return settled, uncertain, aerr
		}
		settled = append(settled, key)
	}
	return settled, uncertain, nil
}

// applySettledResult writes a reconciled result into the durable batch
// record's slot for its call, so the settled outcome replays from the
// state instead of the Unknown the crash left there. A call the record
// does not name, or a slot another result already settles, is left alone.
func applySettledResult(st *runtime.State, res types.ToolResult) error {
	if res.ID == "" {
		return nil
	}
	b, err := decodeNativeBackend(*st)
	if err != nil {
		return err
	}
	if b.Driver == nil || b.Driver.Batch == nil {
		return nil
	}
	for i, cu := range b.Driver.Batch.Calls {
		if cu.ID != res.ID {
			continue
		}
		if cur := b.Driver.Batch.Results[i]; cur.ID != "" {
			if cur.ID != res.ID {
				return fmt.Errorf("%w: batch slot for %q names call %q", types.ErrCheckpointIncompatible, res.ID, cur.ID)
			}
			if cur.Outcome != types.Unknown {
				return nil
			}
		}
		b.Driver.Batch.Results[i] = res
		enc, err := encodeNativeBackend(b)
		if err != nil {
			return err
		}
		st.Backend = enc
		return nil
	}
	return nil
}

// markAskReady records in the restored state that the active ask was
// decided: the replayed batch phase may attempt the head. A backend
// without a driver record has nothing to mark.
func markAskReady(st *runtime.State) error {
	b, err := decodeNativeBackend(*st)
	if err != nil {
		return err
	}
	if b.Driver == nil || b.Driver.Batch == nil {
		return nil
	}
	b.Driver.Batch.Ready = true
	enc, err := encodeNativeBackend(b)
	if err != nil {
		return err
	}
	st.Backend = enc
	return nil
}

// isControlError reports the errors that steer the run — cancellation,
// suspension, abort and limit termination — which must never render as an
// ordinary tool failure.
func isControlError(err error) bool {
	if errors.Is(err, context.Canceled) {
		return true
	}
	var suspend *types.SuspendError
	var abort *types.AbortError
	var handoff *types.HandoffError
	var limit *types.LimitExceededError
	var blocked *types.GuardBlockedError
	return errors.As(err, &suspend) || errors.As(err, &abort) || errors.As(err, &handoff) || errors.As(err, &limit) || errors.As(err, &blocked)
}

func truncatedTurn(tu types.ToolUse, res types.ToolResult, turn int) types.Message {
	return types.Message{
		ID:   resultID(turn),
		Role: types.RoleUser,
		Blocks: []types.Block{
			tu,
			res,
		},
	}
}

func assistantID(turn int) string { return "assistant-" + strconv.Itoa(turn) }
func resultID(turn int) string    { return "tool-results-" + strconv.Itoa(turn) }

// modelText renders a model reply as a text block carrying the model
// origin, so an assembled reply is attributed to the model the way the
// legacy path stamps its own.
func modelText(text string) types.Text {
	return types.Text{
		BlockBase: types.BlockBase{Origin: types.Origin{Kind: types.OriginModel}},
		Text:      text,
	}
}

// metaRetry carries the run-scoped retry record on the message a retry
// turn appends, so recovery reads a durable attempt instead of guessing
// from arbitrary history text.
const metaRetry = "gohan.retry"

// retryRecord is the durable per-turn retry progress a retry turn carries
// in its metadata: the run and turn it belongs to, the attempts it
// consumed and the output allowance the next request runs with.
type retryRecord struct {
	Version   int    `json:"version"`
	RunID     string `json:"run_id"`
	Turn      int    `json:"turn"`
	Truncated int    `json:"truncated"`
	Repaired  int    `json:"repaired"`
	MaxTokens int    `json:"max_tokens"`
}

// retryRecordVersion gates the retry meta record shape; version 0 stays
// the legacy in-tree records that predate the field.
const retryRecordVersion = 1

// runIDFrom reports the run identity the retry records scope to; an
// unidentified run scopes to the empty run id.
func runIDFrom(ctx context.Context) string {
	info, _ := types.RunInfoFrom(ctx)
	return info.RunID
}

// restoreRetry lazily restores the durable retry progress at run seed:
// the backend record is decoded first, so a driver record the run cannot
// resume from fails the seed before any progress is trusted; the newest
// run-scoped retry meta in the loaded history then wins, because the
// retry turn appends its meta-bearing history message before the backend
// record lands and a crash between the two leaves the newest counters
// only in the meta; a run without an appender carries no meta and falls
// back to the validated backend record. The configured allowance is the
// baseline, and a positive allowance from the chosen record replaces it,
// so a zero-allowance record keeps the configured value. A meta record
// whose version the seed cannot honour fails closed instead of reading
// as no progress.
func (env *turnEnv) restoreRetry(ctx context.Context, st runtime.State) error {
	env.maxTokens = env.c.maxTokens
	apply := func(truncated, repaired, maxTokens int) {
		env.truncated, env.repaired = truncated, repaired
		if maxTokens > 0 {
			env.maxTokens = maxTokens
		}
	}
	b, err := decodeNativeBackend(st)
	if err != nil {
		return err
	}
	r, ok, err := newestRetryRecord(env.msgs, runIDFrom(ctx))
	if err != nil {
		return err
	}
	if ok {
		apply(r.Truncated, r.Repaired, r.MaxTokens)
		return nil
	}
	if r := b.Driver; r != nil && r.Retry != nil {
		apply(r.Retry.Truncated, r.Retry.Repaired, r.Retry.MaxTokens)
	}
	return nil
}

// newestRetryRecord returns the newest retry record of the run in the
// loaded history; ordinary history text never counts as an attempt. A
// run-scoped record whose version the seed cannot honour fails the seed
// with ErrCheckpointIncompatible instead of reading as no progress.
func newestRetryRecord(msgs []types.Message, runID string) (retryRecord, bool, error) {
	for i := len(msgs) - 1; i >= 0; i-- {
		raw, ok := msgs[i].Meta[metaRetry]
		if !ok {
			continue
		}
		r, ok := decodeRetryRecord(raw)
		if !ok {
			continue
		}
		if r.RunID != runID {
			continue
		}
		if r.Version != 0 && r.Version != retryRecordVersion {
			return retryRecord{}, false, fmt.Errorf("%w: unsupported retry meta version %d", types.ErrCheckpointIncompatible, r.Version)
		}
		return r, true, nil
	}
	return retryRecord{}, false, nil
}

// persistedRetryFor reports the durable retry record for the run and
// turn: a retry turn already in the working history is never decided or
// appended twice, and a re-issued response for its turn is discarded.
func persistedRetryFor(msgs []types.Message, runID string, turn int) (retryRecord, bool) {
	for i := len(msgs) - 1; i >= 0; i-- {
		if raw, ok := msgs[i].Meta[metaRetry]; ok {
			if r, ok := retryRecordFrom(raw); ok && r.RunID == runID && r.Turn == turn {
				return r, true
			}
		}
	}
	return retryRecord{}, false
}

// retryRecordFrom decodes a retry record from its in-memory value or its
// metadata round-trip shape, refusing a version the seed cannot honour.
func retryRecordFrom(v any) (retryRecord, bool) {
	r, ok := decodeRetryRecord(v)
	if !ok || (r.Version != 0 && r.Version != retryRecordVersion) {
		return retryRecord{}, false
	}
	return r, true
}

// decodeRetryRecord decodes the record shape; the version gate stays
// with each consumer, because the seed refuses an unsupported record
// while the turn lookup reads it as absent.
func decodeRetryRecord(v any) (retryRecord, bool) {
	raw, err := json.Marshal(v)
	if err != nil {
		return retryRecord{}, false
	}
	var r retryRecord
	if err := json.Unmarshal(raw, &r); err != nil {
		return retryRecord{}, false
	}
	return r, true
}

// writeRetryProgress records the retry accounting in the state's durable
// driver record; every later backend rewrite carries it through.
func writeRetryProgress(st *runtime.State, r nativeRetry) error {
	b, err := decodeNativeBackend(*st)
	if err != nil {
		return err
	}
	if b.Driver == nil {
		b.Driver = &nativeProgress{}
	}
	b.Driver.Version = nativeProgressVersion
	b.Driver.Retry = &r
	enc, err := encodeNativeBackend(b)
	if err != nil {
		return err
	}
	st.Backend = enc
	return nil
}
