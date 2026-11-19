package flow

import (
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/flowdef"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/types"
)

// executor runs one compiled definition over a data map. A nil run marks
// the in-process flow path, where tool and model calls refuse: host calls
// need a governed run to carry the call identity and the approval gate.
type executor struct {
	def         flowdef.Definition
	stack       *gohan.Stack
	lang        flowdef.ExprLang
	env         flowdef.ExprEnv
	budget      flowdef.ExprBudget
	registry    *executorRegistry
	recipes     map[string]gohan.RecipeCall
	exprs       map[string]flowdef.Program
	resultExprs map[string]flowdef.Program
}

// executorRegistry owns the executors one Compiler invocation compiled,
// so a nested call flow resolves its child within the same build's
// versions and no other build's executor leaks in.
type executorRegistry struct {
	mu  sync.Mutex
	exs map[string]*executor
}

func (r *executorRegistry) store(name string, ex *executor) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.exs == nil {
		r.exs = make(map[string]*executor)
	}
	r.exs[name] = ex
}

func (r *executorRegistry) load(name string) (*executor, bool) {
	if r == nil {
		return nil, false
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	ex, ok := r.exs[name]
	return ex, ok
}

// invoke is the in-process flow body.
func (e *executor) invoke(ctx context.Context, in flowdef.Data) (flowdef.Data, error) {
	if _, _, err := e.exec(ctx, nil, in, ""); err != nil {
		return in, err
	}
	return in, nil
}

// exec runs the whole definition over data. Every body writes into data,
// so the map the caller passed holds the run's final state. resume names
// the wait or listen step a previous suspension recorded; reaching it
// exactly satisfies the step. The returned path names the wait or listen
// step that suspended this run, empty for any other end.
func (e *executor) exec(ctx context.Context, run *runtime.AgentRun, data flowdef.Data, resume string) (flowdef.Data, string, error) {
	spath, err := e.runBody(ctx, run, data, data, nil, e.def.Steps, resume)
	if err != nil {
		return data, spath, err
	}
	return data, "", nil
}

// runBody runs steps sequentially over data. cur is the value a step with
// an empty Input receives; path carries the ancestor step ids and the loop
// and fork indices that keep call ids and resume paths unique.
func (e *executor) runBody(ctx context.Context, run *runtime.AgentRun, data flowdef.Data, cur flowdef.Value, path []string, steps []flowdef.Step, resume string) (string, error) {
	for i := range steps {
		spath, err := e.runStep(ctx, run, data, cur, appendPath(path, steps[i].ID), steps[i], resume)
		if err != nil {
			return spath, err
		}
	}
	return "", nil
}

func (e *executor) runStep(ctx context.Context, run *runtime.AgentRun, data flowdef.Data, cur flowdef.Value, path []string, s flowdef.Step, resume string) (string, error) {
	// A resumed run reaching the recorded path satisfies the wait or
	// listen: its result is the text the resume delivered.
	if resume != "" && pathKey(path) == resume {
		var res flowdef.Value
		if run != nil {
			if text, ok := deliveredText(run.Input); ok {
				res = text
			}
		}
		return "", e.applyResult(ctx, data, res, s)
	}
	in := cur
	if s.Input != "" {
		v, err := e.evalInput(ctx, s.Input, data, s.ID, "input")
		if err != nil {
			return "", err
		}
		in = v
	}
	res, spath, err := e.runKind(ctx, run, data, in, path, s)
	if err != nil {
		return spath, err
	}
	return "", e.applyResult(ctx, data, res, s)
}

// applyResult applies the output rule to a step result.
func (e *executor) applyResult(ctx context.Context, data flowdef.Data, res flowdef.Value, s flowdef.Step) error {
	if res == nil {
		return nil
	}
	if s.Output != "" {
		v, err := e.evalOutput(ctx, s.Output, data, res, s.ID)
		if err != nil {
			return err
		}
		res = v
	}
	mergeResult(data, res, s.ID)
	return nil
}

func (e *executor) runKind(ctx context.Context, run *runtime.AgentRun, data flowdef.Data, in flowdef.Value, path []string, s flowdef.Step) (flowdef.Value, string, error) {
	switch s.Kind {
	case flowdef.StepDo:
		spath, err := e.runBody(ctx, run, data, in, path, s.Do, "")
		return nil, spath, err
	case flowdef.StepFor:
		for i := range s.For.Max {
			spath, err := e.runBody(ctx, run, data, in, appendPath(path, strconv.Itoa(i)), s.For.Body, "")
			if err != nil {
				return nil, spath, err
			}
		}
		return nil, "", nil
	case flowdef.StepFork:
		return e.runFork(ctx, run, data, in, path, s)
	case flowdef.StepSwitch:
		return e.runSwitch(ctx, run, data, in, path, s)
	case flowdef.StepTry:
		spath, err := e.runBody(ctx, run, data, in, path, s.Try.Body, "")
		if err == nil {
			return nil, "", nil
		}
		// A suspension is control flow and a cancelled context ends the
		// run; neither falls back to the catch body.
		if isControl(err) {
			return nil, spath, err
		}
		cspath, cerr := e.runBody(ctx, run, data, in, path, s.Try.Catch, "")
		return nil, cspath, cerr
	case flowdef.StepWait:
		return nil, pathKey(path), &suspendPathError{
			path: pathKey(path),
			err:  &types.SuspendError{Reason: types.Scheduled, WakeAt: time.Now().Add(s.Wait.Duration)},
		}
	case flowdef.StepListen:
		spath := pathKey(path)
		return nil, spath, &suspendPathError{
			path: spath,
			err: &types.SuspendError{
				Reason:  types.AwaitingExternal,
				Payload: struct{ Event, Key string }{Event: s.Listen.Event, Key: s.Listen.Key},
			},
		}
	case flowdef.StepSet:
		v, err := e.evalInput(ctx, s.Set.Expr, data, s.ID, "set")
		if err != nil {
			return nil, "", err
		}
		if _, ok := asMap(v); !ok {
			return nil, "", fmt.Errorf("flowdef: step %q: set result is not a map", s.ID)
		}
		return v, "", nil
	case flowdef.StepRaise:
		return nil, "", fmt.Errorf("flowdef: step %q raised: %s", s.ID, s.Raise.Message)
	case flowdef.StepCall:
		return e.runCall(ctx, run, data, in, path, s)
	}
	return nil, "", fmt.Errorf("flowdef: step %q: unknown kind %q", s.ID, s.Kind)
}

// runFork runs the body once per input element. Each child works on a copy
// of the current data, so concurrent children never race the parent map,
// and the element rides at the fork step's own id. The collected child
// states land at the fork step's id on the parent data.
func (e *executor) runFork(ctx context.Context, run *runtime.AgentRun, data flowdef.Data, in flowdef.Value, path []string, s flowdef.Step) (flowdef.Value, string, error) {
	items, ok := in.([]any)
	if !ok {
		return nil, "", fmt.Errorf("flowdef: step %q: fork input is not a list", s.ID)
	}
	onError := types.FailFast
	if s.Fork.OnError == flowdef.Collect {
		onError = types.Collect
	}
	child := gohan.FlowFunc("flowdef."+e.def.Name+"."+pathKey(path)+".fork",
		func(ctx context.Context, it forkItem) (flowdef.Value, error) {
			cd := cloneData(data)
			cd[s.ID] = it.value
			if _, err := e.runBody(ctx, run, cd, it.value, appendPath(path, strconv.Itoa(it.index)), s.Fork.Body, ""); err != nil {
				return nil, err
			}
			return cd, nil
		},
		gohan.AllowAnonymousFlow(),
	)
	elems := make([]forkItem, len(items))
	for i, v := range items {
		elems[i] = forkItem{index: i, value: v}
	}
	got, err := Fork(child, WithParallelism(s.Fork.Parallelism), WithOnError(onError)).Invoke(ctx, elems)
	if err != nil {
		return nil, "", fmt.Errorf("flowdef: step %q: fork: %w", s.ID, err)
	}
	results := make([]any, len(got))
	for i, v := range got {
		results[i] = v
	}
	return results, "", nil
}

// forkItem carries a fork element with its input position, so tool call
// ids stay deterministic under concurrency.
type forkItem struct {
	index int
	value flowdef.Value
}

func (e *executor) runSwitch(ctx context.Context, run *runtime.AgentRun, data flowdef.Data, in flowdef.Value, path []string, s flowdef.Step) (flowdef.Value, string, error) {
	label, err := e.switchLabel(ctx, data, in, s.Switch, s.ID)
	if err != nil {
		return nil, "", err
	}
	for _, c := range s.Switch.Cases {
		if c.Match == label {
			spath, berr := e.runBody(ctx, run, data, in, path, c.Body, "")
			return nil, spath, berr
		}
	}
	return nil, "", nil
}

// switchLabel resolves the label a switch matches on: the expression's
// string, or the classifier's label over the current value.
func (e *executor) switchLabel(ctx context.Context, data flowdef.Data, in flowdef.Value, sw *flowdef.SwitchStep, stepID string) (string, error) {
	if sw.Expr != "" {
		v, err := e.evalInput(ctx, sw.Expr, data, stepID, "switch")
		if err != nil {
			return "", err
		}
		str, ok := v.(string)
		if !ok {
			return "", fmt.Errorf("flowdef: step %q: switch result is not a string", stepID)
		}
		return str, nil
	}
	text, err := inputText(in)
	if err != nil {
		return "", fmt.Errorf("flowdef: step %q: encode classify input: %w", stepID, err)
	}
	cl := sw.Classify
	label, err := Classify(e.stack, cl.Profile, cl.Labels).Invoke(ctx, []types.Block{types.Text{Text: text}})
	if err != nil {
		return "", fmt.Errorf("flowdef: step %q: classify: %w", stepID, err)
	}
	return string(label), nil
}

func (e *executor) runCall(ctx context.Context, run *runtime.AgentRun, data flowdef.Data, in flowdef.Value, path []string, s flowdef.Step) (flowdef.Value, string, error) {
	switch s.Call.Kind {
	case flowdef.CallFlow:
		d, ok := in.(flowdef.Data)
		if !ok {
			return nil, "", fmt.Errorf("flowdef: step %q: flow input is not a map", s.ID)
		}
		// A governed parent threads its run into the child executor, so
		// the child's tool and model calls stay governed; a bare flow
		// falls back to the registered flow, whose host calls refuse.
		if child, ok := e.childExecutor(s.Call.Name); ok {
			out, _, err := child.exec(ctx, run, cloneData(d), "")
			if err != nil {
				return nil, "", fmt.Errorf("flowdef: step %q: call flow %q: %w", s.ID, s.Call.Name, err)
			}
			return out, "", nil
		}
		f, ok := e.stack.DefinitionFlow(s.Call.Name)
		if !ok {
			return nil, "", fmt.Errorf("flowdef: step %q: flow %q is not admitted", s.ID, s.Call.Name)
		}
		out, err := f.Invoke(ctx, d)
		if err != nil {
			return nil, "", fmt.Errorf("flowdef: step %q: call flow %q: %w", s.ID, s.Call.Name, err)
		}
		return out, "", nil
	case flowdef.CallModel:
		return e.runModelCall(ctx, run, in, s)
	case flowdef.CallTool:
		return e.runToolCall(ctx, run, in, path, s)
	}
	return nil, "", fmt.Errorf("flowdef: step %q: unknown call kind %q", s.ID, s.Call.Kind)
}

// childExecutor resolves the executor another definition compiled to
// within this build's registry.
func (e *executor) childExecutor(name string) (*executor, bool) {
	return e.registry.load(name)
}

// runModelCall sends one user message whose text is the canonical JSON of
// the input value, and collects the text deltas into the step result.
func (e *executor) runModelCall(ctx context.Context, run *runtime.AgentRun, in flowdef.Value, s flowdef.Step) (flowdef.Value, string, error) {
	if run == nil {
		return nil, "", fmt.Errorf("flowdef: step %q: model call needs a governed run", s.ID)
	}
	rc, ok := e.recipes[s.Call.Name]
	if !ok {
		return nil, "", fmt.Errorf("flowdef: step %q: model %q is not configured", s.ID, s.Call.Name)
	}
	text, err := inputText(in)
	if err != nil {
		return nil, "", fmt.Errorf("flowdef: step %q: encode model input: %w", s.ID, err)
	}
	req := types.ModelRequest{
		Messages: []types.Message{{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: text}}}},
	}
	var sb strings.Builder
	for chunk, cerr := range rc.Call(ctx, req) {
		if cerr != nil {
			return nil, "", fmt.Errorf("flowdef: step %q: model %q: %w", s.ID, s.Call.Name, cerr)
		}
		if chunk.Kind == types.DeltaText {
			sb.WriteString(chunk.Delta)
		}
	}
	return sb.String(), "", nil
}

// runToolCall invokes one governed tool call. The call id is deterministic
// over the definition and the step path, so a resumed run replays with the
// same identity.
func (e *executor) runToolCall(ctx context.Context, run *runtime.AgentRun, in flowdef.Value, path []string, s flowdef.Step) (flowdef.Value, string, error) {
	if run == nil {
		return nil, "", fmt.Errorf("flowdef: step %q: tool call needs a governed run", s.ID)
	}
	args, err := json.Marshal(in)
	if err != nil {
		return nil, "", fmt.Errorf("flowdef: step %q: encode tool args: %w", s.ID, err)
	}
	cctx := types.WithToolUse(ctx, types.ToolUse{
		ID:   e.toolID(path),
		Name: s.Call.Name,
		Args: jsontext.Value(args),
	})
	if s.Call.Approval {
		cctx = types.WithStepApproval(cctx, types.StepApproval{
			Definition: e.def.Name,
			Step:       s.ID,
			Required:   true,
		})
	}
	var tool types.Tool
	for _, t := range run.Tools {
		if t.Spec().Name == s.Call.Name {
			tool = t
			break
		}
	}
	if tool == nil {
		return nil, "", fmt.Errorf("flowdef: step %q: tool %q is not in the run", s.ID, s.Call.Name)
	}
	res, err := tool.Call(cctx, args)
	if err != nil {
		return nil, "", err
	}
	return res, "", nil
}

// toolID builds the deterministic call id: the definition followed by the
// step path — ancestor step ids and loop/fork indices — so sibling bodies
// and iterations journal distinct identities.
func (e *executor) toolID(path []string) string {
	return "flowdef." + e.def.Name + "." + pathKey(path)
}

func (e *executor) evalInput(ctx context.Context, src string, data flowdef.Data, stepID, role string) (flowdef.Value, error) {
	prog, ok := e.exprs[src]
	if !ok {
		return nil, fmt.Errorf("flowdef: step %q: %s expression is not compiled", stepID, role)
	}
	v, err := prog.Eval(ctx, data, e.budget)
	if err != nil {
		return nil, fmt.Errorf("flowdef: step %q: %s: %w", stepID, role, err)
	}
	return v, nil
}

// evalOutput evaluates an output expression over a copy of data with the
// step result bound under "result".
func (e *executor) evalOutput(ctx context.Context, src string, data flowdef.Data, res flowdef.Value, stepID string) (flowdef.Value, error) {
	prog, ok := e.resultExprs[src]
	if !ok {
		return nil, fmt.Errorf("flowdef: step %q: output expression is not compiled", stepID)
	}
	plus := make(flowdef.Data, len(data)+1)
	for k, v := range data {
		plus[k] = v
	}
	plus["result"] = res
	v, err := prog.Eval(ctx, plus, e.budget)
	if err != nil {
		return nil, fmt.Errorf("flowdef: step %q: output: %w", stepID, err)
	}
	return v, nil
}

// suspendPathError names the wait or listen step a suspension came from;
// it unwraps to the signal the runtime and the gate already handle.
type suspendPathError struct {
	path string
	err  *types.SuspendError
}

func (e *suspendPathError) Error() string { return e.err.Error() }

func (e *suspendPathError) Unwrap() error { return e.err }

// isControl reports errors a catch body must never absorb: a suspension is
// control flow, and a cancelled context ends the run.
func isControl(err error) bool {
	var se *types.SuspendError
	if errors.As(err, &se) {
		return true
	}
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
}

// pathKey renders a step path as the resume marker stores it.
func pathKey(path []string) string {
	return strings.Join(path, ".")
}

// deliveredText returns the last Text block the resume delivered.
func deliveredText(in []types.Message) (string, bool) {
	for i := len(in) - 1; i >= 0; i-- {
		for j := len(in[i].Blocks) - 1; j >= 0; j-- {
			if b, ok := in[i].Blocks[j].(types.Text); ok {
				return b.Text, true
			}
		}
	}
	return "", false
}

// inputText renders a step input as model text: empty for no value,
// canonical JSON otherwise.
func inputText(v flowdef.Value) (string, error) {
	if v == nil {
		return "", nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// asMap reports whether a result is a map the output rule merges.
func asMap(v flowdef.Value) (flowdef.Data, bool) {
	switch m := v.(type) {
	case flowdef.Data:
		return m, true
	case map[string]any:
		return m, true
	}
	return nil, false
}

// mergeResult applies the output rule: a map merges its keys into data,
// any other value lands at the step's id.
func mergeResult(data flowdef.Data, res flowdef.Value, stepID string) {
	switch m := res.(type) {
	case flowdef.Data:
		for k, v := range m {
			data[k] = v
		}
	case map[string]any:
		for k, v := range m {
			data[k] = v
		}
	default:
		data[stepID] = res
	}
}

// cloneData shallow-copies a data map for a fork child.
func cloneData(data flowdef.Data) flowdef.Data {
	cd := make(flowdef.Data, len(data))
	for k, v := range data {
		cd[k] = v
	}
	return cd
}

// appendPath extends a step path without aliasing the caller's slice:
// sibling branches must never share backing storage.
func appendPath(path []string, part string) []string {
	next := make([]string, len(path)+1)
	copy(next, path)
	next[len(path)] = part
	return next
}

// resumeMarker is the durable wait or listen satisfaction a suspension
// records for the resumed run.
type resumeMarker struct {
	Resume string `json:"resume"`
}

// defRuntime drives one governed run of a compiled definition. One Step is
// one whole execution: a resumed run re-executes from the top and relies
// on the journaled call ids to replay, so a wait or listen records its
// satisfaction on the state and a tool call relies on the receipts.
type defRuntime struct {
	exec *executor
	run  runtime.AgentRun
}

func (d *defRuntime) Name() string { return "flowdef" }

// Granularity reports that one Step is one whole turn.
func (d *defRuntime) Granularity() runtime.StepGranularity { return runtime.GranularityTurn }

// Start binds the run and freezes the flag snapshot the replay must see.
func (d *defRuntime) Start(ctx context.Context, r runtime.AgentRun) (runtime.State, error) {
	d.run = r
	var flags runtime.FlagSnapshot
	if info, ok := types.RunInfoFrom(ctx); ok && len(info.Flags) > 0 {
		flags = make(runtime.FlagSnapshot, len(info.Flags))
		for k, v := range info.Flags {
			flags[k] = v
		}
	}
	return runtime.State{Flags: flags}, nil
}

func (d *defRuntime) Step(ctx context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
	var resume string
	if len(st.Backend) > 0 {
		var m resumeMarker
		if err := json.Unmarshal(st.Backend, &m); err != nil {
			return st, nil, runtime.Continue, fmt.Errorf("flowdef: decode resume marker: %w", err)
		}
		resume = m.Resume
	}
	// The replay recomputes the asks this run records; the checkpoint
	// state may still hold the previous, already approved one.
	st.Pending = nil
	_, spath, err := d.exec.exec(ctx, &d.run, flowdef.Data{}, resume)
	if err == nil {
		// The run completed: the consumed marker leaves no residue on
		// the terminal state.
		st.Backend = nil
		return st, nil, runtime.DoneStatus, nil
	}
	var se *types.SuspendError
	if !errors.As(err, &se) {
		return st, nil, runtime.Continue, err
	}
	// The gate reports our own ask with no child token; a suspension a
	// nested flow raised carries its own token and records nothing here.
	if se.Token == "" && se.Payload != nil {
		pending, ok := se.Payload.([]types.ToolUse)
		if !ok {
			return st, nil, runtime.Continue, fmt.Errorf("flowdef: suspend payload %T is not a pending call list", se.Payload)
		}
		st.Pending = pending
	}
	// A wait or listen suspension records the path that satisfies it on
	// the next run; any other suspension leaves no marker behind.
	if spath != "" {
		if enc, merr := json.Marshal(resumeMarker{Resume: spath}); merr == nil {
			st.Backend = enc
		}
	} else {
		st.Backend = nil
	}
	return st, nil, runtime.SuspendedStatus, err
}
