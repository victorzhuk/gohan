// Package flowdef holds the flow definition model: the step vocabulary,
// the canonical JSON encoding, and structural validation. Expression
// languages and the step registry are ports here; implementations wire in
// at compile time.
package flowdef

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"time"
)

type Capability uint

const (
	Deterministic Capability = 1 << iota
	StepLimit
	MemoryAccounting
	TypeCheck
	Hermetic
	Snapshot
	Continuations
)

type Lang interface {
	Name() string
	Capabilities() Capability
}

type ExprLang interface {
	Lang
	Compile(src string, env ExprEnv) (Program, error)
}

type Data map[string]any

type Value any

type ExprEnv struct {
	Vars  map[string]string
	Funcs []string
}

type CostEstimate struct {
	Steps int
	Bytes int
}

type ExprBudget struct {
	Steps    int
	Bytes    int
	Duration time.Duration
}

type Program interface {
	Eval(ctx context.Context, data Data, budget ExprBudget) (Value, error)
	Cost() CostEstimate
}

type DefinitionParser interface {
	Lang
	Parse(src []byte) (Definition, error)
}

type StepKind string

const (
	StepCall   StepKind = "call"
	StepDo     StepKind = "do"
	StepFor    StepKind = "for"
	StepFork   StepKind = "fork"
	StepSwitch StepKind = "switch"
	StepTry    StepKind = "try"
	StepWait   StepKind = "wait"
	StepListen StepKind = "listen"
	StepSet    StepKind = "set"
	StepRaise  StepKind = "raise"
)

type Definition struct {
	Name    string `json:"name"`
	Version string `json:"version,omitempty"`
	Steps   []Step `json:"steps"`
}

type Step struct {
	ID     string      `json:"id"`
	Kind   StepKind    `json:"kind"`
	Input  string      `json:"input,omitempty"`
	Output string      `json:"output,omitempty"`
	Call   *CallStep   `json:"call,omitempty"`
	Do     []Step      `json:"do,omitempty"`
	For    *ForStep    `json:"for,omitempty"`
	Fork   *ForkStep   `json:"fork,omitempty"`
	Switch *SwitchStep `json:"switch,omitempty"`
	Try    *TryStep    `json:"try,omitempty"`
	Wait   *WaitStep   `json:"wait,omitempty"`
	Listen *ListenStep `json:"listen,omitempty"`
	Set    *SetStep    `json:"set,omitempty"`
	Raise  *RaiseStep  `json:"raise,omitempty"`
}

type CallKind string

const (
	CallFlow  CallKind = "flow"
	CallTool  CallKind = "tool"
	CallModel CallKind = "model"
)

type Schema struct {
	Name string          `json:"name,omitempty"`
	Doc  json.RawMessage `json:"doc,omitempty"`
}

type CallStep struct {
	Kind     CallKind `json:"kind"`
	Name     string   `json:"name"`
	In       Schema   `json:"in,omitempty"`
	Out      Schema   `json:"out,omitempty"`
	Approval bool     `json:"approval,omitempty"`
}

type ForStep struct {
	Max  int    `json:"max"`
	Body []Step `json:"body"`
}

type OnError string

const (
	FailFast OnError = "failFast"
	Collect  OnError = "collect"
)

type ForkStep struct {
	Parallelism int     `json:"parallelism"`
	OnError     OnError `json:"onError,omitempty"`
	Body        []Step  `json:"body"`
}

type SwitchStep struct {
	Expr     string        `json:"expr,omitempty"`
	Classify *ClassifyStep `json:"classify,omitempty"`
	Cases    []Case        `json:"cases"`
}

type ClassifyStep struct {
	Profile string   `json:"profile"`
	Labels  []string `json:"labels"`
}

type Case struct {
	Match string `json:"match"`
	Body  []Step `json:"body"`
}

type TryStep struct {
	Body  []Step `json:"body"`
	Catch []Step `json:"catch"`
}

type WaitStep struct {
	Duration time.Duration `json:"duration"`
}

type ListenStep struct {
	Event string `json:"event"`
	Key   string `json:"key"`
}

type SetStep struct {
	Expr string `json:"expr"`
}

type RaiseStep struct {
	Message string `json:"message"`
}

// CanonicalJSON returns the deterministic encoding every front-end parses into,
// Explain prints and the manifest hashes.
func CanonicalJSON(def Definition) ([]byte, error) {
	canon, err := canonicalDef(def)
	if err != nil {
		return nil, err
	}
	return json.Marshal(canon)
}

// DecodeJSON parses canonical JSON and refuses unknown keys.
// DecodeJSON applies no size or step limit. Parse untrusted sources through
// `std/flowdef.Frontend`, which enforces both.
func DecodeJSON(src []byte) (Definition, error) {
	var def Definition
	dec := json.NewDecoder(bytes.NewReader(src))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&def); err != nil {
		return Definition{}, fmt.Errorf("flowdef: decode: %w", err)
	}
	if dec.More() {
		return Definition{}, errors.New("flowdef: trailing data after the definition")
	}
	return def, nil
}

func canonicalDef(def Definition) (Definition, error) {
	steps, err := canonicalBody(def.Steps)
	if err != nil {
		return Definition{}, err
	}
	def.Steps = steps
	return def, nil
}

func canonicalBody(steps []Step) ([]Step, error) {
	if steps == nil {
		return nil, nil
	}
	out := make([]Step, len(steps))
	for i := range steps {
		s, err := canonicalStep(steps[i])
		if err != nil {
			return nil, err
		}
		out[i] = s
	}
	return out, nil
}

func canonicalStep(s Step) (Step, error) {
	if s.Call != nil {
		call := *s.Call
		in, err := canonicalSchema(s.ID, "in", call.In)
		if err != nil {
			return Step{}, err
		}
		out, err := canonicalSchema(s.ID, "out", call.Out)
		if err != nil {
			return Step{}, err
		}
		call.In, call.Out = in, out
		s.Call = &call
	}
	var err error
	if s.Do, err = canonicalBody(s.Do); err != nil {
		return Step{}, err
	}
	if s.For != nil {
		forStep := *s.For
		if forStep.Body, err = canonicalBody(forStep.Body); err != nil {
			return Step{}, err
		}
		s.For = &forStep
	}
	if s.Fork != nil {
		fork := *s.Fork
		if fork.Body, err = canonicalBody(fork.Body); err != nil {
			return Step{}, err
		}
		s.Fork = &fork
	}
	if s.Switch != nil {
		sw := *s.Switch
		// nil Cases stay nil: canonicalization encodes, it does not validate.
		if sw.Cases != nil {
			cases := make([]Case, len(sw.Cases))
			for i := range sw.Cases {
				cases[i] = sw.Cases[i]
				if cases[i].Body, err = canonicalBody(cases[i].Body); err != nil {
					return Step{}, err
				}
			}
			sw.Cases = cases
		}
		if sw.Classify != nil {
			cls := *sw.Classify
			if cls.Labels != nil {
				labels := make([]string, len(cls.Labels))
				copy(labels, cls.Labels)
				cls.Labels = labels
			}
			sw.Classify = &cls
		}
		s.Switch = &sw
	}
	if s.Try != nil {
		try := *s.Try
		if try.Body, err = canonicalBody(try.Body); err != nil {
			return Step{}, err
		}
		if try.Catch, err = canonicalBody(try.Catch); err != nil {
			return Step{}, err
		}
		s.Try = &try
	}
	if s.Wait != nil {
		wait := *s.Wait
		s.Wait = &wait
	}
	if s.Listen != nil {
		listen := *s.Listen
		s.Listen = &listen
	}
	if s.Set != nil {
		set := *s.Set
		s.Set = &set
	}
	if s.Raise != nil {
		raise := *s.Raise
		s.Raise = &raise
	}
	return s, nil
}

func canonicalSchema(id, field string, sc Schema) (Schema, error) {
	if len(sc.Doc) == 0 {
		return sc, nil
	}
	dec := json.NewDecoder(bytes.NewReader(sc.Doc))
	dec.UseNumber()
	var body any
	if err := dec.Decode(&body); err != nil {
		return Schema{}, fmt.Errorf("flowdef: step %q: call %s doc: %w", id, field, err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Schema{}, fmt.Errorf("flowdef: step %q: call %s doc: trailing data after the document", id, field)
	}
	data, err := json.Marshal(body)
	if err != nil {
		return Schema{}, fmt.Errorf("flowdef: step %q: call %s doc: %w", id, field, err)
	}
	sc.Doc = json.RawMessage(data)
	return sc, nil
}

// Validate checks the structural rules that need neither the registry nor a
// language. Compile adds the registry and expression rules.
func Validate(def Definition) error {
	if def.Name == "" {
		return errors.New("flowdef: name is empty")
	}
	if len(def.Steps) == 0 {
		return errors.New("flowdef: steps are empty")
	}
	return validateBody(def.Steps)
}

func validateBody(steps []Step) error {
	seen := make(map[string]struct{}, len(steps))
	for i := range steps {
		s := steps[i]
		if s.ID == "" {
			return fmt.Errorf("flowdef: step %d: id is empty", i)
		}
		if _, dup := seen[s.ID]; dup {
			return fmt.Errorf("flowdef: step %q: id is not unique in its body", s.ID)
		}
		seen[s.ID] = struct{}{}
		if err := validateStep(s); err != nil {
			return err
		}
	}
	return nil
}

func validateStep(s Step) error {
	switch s.Kind {
	case StepCall, StepDo, StepFor, StepFork, StepSwitch, StepTry, StepWait, StepListen, StepSet, StepRaise:
	default:
		return fmt.Errorf("flowdef: step %q: unknown kind %q", s.ID, s.Kind)
	}
	if set, count := solePayload(s); count != 1 || set != s.Kind {
		return fmt.Errorf("flowdef: step %q: kind %q must carry exactly its own payload", s.ID, s.Kind)
	}
	switch s.Kind {
	case StepCall:
		return validateCall(s.ID, s.Call)
	case StepDo:
		return validateBody(s.Do)
	case StepFor:
		if s.For.Max <= 0 {
			return fmt.Errorf("flowdef: step %q: for.max must be positive", s.ID)
		}
		return validateBody(s.For.Body)
	case StepFork:
		if s.Fork.Parallelism <= 0 {
			return fmt.Errorf("flowdef: step %q: fork.parallelism must be positive", s.ID)
		}
		switch s.Fork.OnError {
		case "", FailFast, Collect:
		default:
			return fmt.Errorf("flowdef: step %q: fork.onError must be %q or %q", s.ID, FailFast, Collect)
		}
		return validateBody(s.Fork.Body)
	case StepSwitch:
		return validateSwitch(s.ID, s.Switch)
	case StepTry:
		if len(s.Try.Body) == 0 {
			return fmt.Errorf("flowdef: step %q: try.body is empty", s.ID)
		}
		if len(s.Try.Catch) == 0 {
			return fmt.Errorf("flowdef: step %q: try.catch is empty", s.ID)
		}
		if err := validateBody(s.Try.Body); err != nil {
			return err
		}
		return validateBody(s.Try.Catch)
	case StepWait:
		if s.Wait.Duration <= 0 {
			return fmt.Errorf("flowdef: step %q: wait.duration must be positive", s.ID)
		}
	case StepListen:
		if s.Listen.Event == "" {
			return fmt.Errorf("flowdef: step %q: listen.event is empty", s.ID)
		}
		if s.Listen.Key == "" {
			return fmt.Errorf("flowdef: step %q: listen.key is empty", s.ID)
		}
	case StepSet:
		if s.Set.Expr == "" {
			return fmt.Errorf("flowdef: step %q: set.expr is empty", s.ID)
		}
	case StepRaise:
		if s.Raise.Message == "" {
			return fmt.Errorf("flowdef: step %q: raise.message is empty", s.ID)
		}
	}
	return nil
}

// solePayload reports the single payload kind a step carries and how many
// payloads are set; count above one means the step mixes payloads.
func solePayload(s Step) (set StepKind, count int) {
	if s.Call != nil {
		set, count = StepCall, count+1
	}
	if len(s.Do) > 0 {
		set, count = StepDo, count+1
	}
	if s.For != nil {
		set, count = StepFor, count+1
	}
	if s.Fork != nil {
		set, count = StepFork, count+1
	}
	if s.Switch != nil {
		set, count = StepSwitch, count+1
	}
	if s.Try != nil {
		set, count = StepTry, count+1
	}
	if s.Wait != nil {
		set, count = StepWait, count+1
	}
	if s.Listen != nil {
		set, count = StepListen, count+1
	}
	if s.Set != nil {
		set, count = StepSet, count+1
	}
	if s.Raise != nil {
		set, count = StepRaise, count+1
	}
	return set, count
}

func validateCall(id string, call *CallStep) error {
	if call.Name == "" {
		return fmt.Errorf("flowdef: step %q: call.name is empty", id)
	}
	switch call.Kind {
	case CallFlow, CallTool, CallModel:
	default:
		return fmt.Errorf("flowdef: step %q: call.kind must be %q, %q or %q", id, CallFlow, CallTool, CallModel)
	}
	if err := validateSchema(id, "in", call.In); err != nil {
		return err
	}
	return validateSchema(id, "out", call.Out)
}

func validateSchema(id, field string, sc Schema) error {
	if len(sc.Doc) == 0 {
		return nil
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, sc.Doc); err != nil {
		return fmt.Errorf("flowdef: step %q: call %s doc is not valid json: %w", id, field, err)
	}
	return nil
}

func validateSwitch(id string, sw *SwitchStep) error {
	if sw.Expr != "" && sw.Classify != nil {
		return fmt.Errorf("flowdef: step %q: switch sets both expr and classify", id)
	}
	if sw.Expr == "" && sw.Classify == nil {
		return fmt.Errorf("flowdef: step %q: switch sets neither expr nor classify", id)
	}
	if len(sw.Cases) == 0 {
		return fmt.Errorf("flowdef: step %q: switch has no cases", id)
	}
	for _, c := range sw.Cases {
		if c.Match == "" {
			return fmt.Errorf("flowdef: step %q: switch case match is empty", id)
		}
		if err := validateBody(c.Body); err != nil {
			return err
		}
	}
	if cl := sw.Classify; cl != nil {
		if cl.Profile == "" {
			return fmt.Errorf("flowdef: step %q: classify.profile is empty", id)
		}
		if len(cl.Labels) == 0 {
			return fmt.Errorf("flowdef: step %q: classify.labels are empty", id)
		}
	}
	return nil
}
