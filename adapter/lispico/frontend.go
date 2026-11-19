// Package lispico implements a flowdef.DefinitionParser over s-expressions
// and a restricted flowdef.ExprLang over the go-lispico fail-closed dialect.
// Both front-ends declare exactly Deterministic|StepLimit.
package lispico

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/victorzhuk/go-lispico/core"
	"github.com/victorzhuk/gohan/core/flowdef"
)

// Frontend parses flow definitions written as s-expressions.
type Frontend struct{}

// New returns a Frontend ready for use.
func New() Frontend { return Frontend{} }

// Name identifies the front-end to callers holding a Lang.
func (Frontend) Name() string { return "lisp" }

// Capabilities reports the parser's guarantees.
func (Frontend) Capabilities() flowdef.Capability {
	return flowdef.Deterministic | flowdef.StepLimit
}

// Parse decodes exactly one (flow ...) form into the canonical Definition.
// The ten step verbs carry the same field names as the JSON keys, so both
// front-ends produce one canonical encoding for one flow.
func (Frontend) Parse(src []byte) (flowdef.Definition, error) {
	forms, err := core.Read(string(src))
	if err != nil {
		return flowdef.Definition{}, fmt.Errorf("lispico: parse: %w", err)
	}
	switch len(forms) {
	case 0:
		return flowdef.Definition{}, errors.New(`lispico: form 1: empty document, want (flow "<name>" ...)`)
	case 1:
		return parseDocument(forms[0])
	default:
		return flowdef.Definition{}, errors.New("lispico: form 2: trailing form after the flow form")
	}
}

func parseDocument(v core.Value) (flowdef.Definition, error) {
	el, ok := listItems(v)
	if !ok {
		return flowdef.Definition{}, fmt.Errorf("lispico: form 1: root form is %s, want (flow ...)", kindName(v))
	}
	if head, ok := symbolHead(el); !ok || head != "flow" {
		return flowdef.Definition{}, errors.New(`lispico: form 1: root form must start with the "flow" symbol`)
	}
	if len(el) < 2 {
		return flowdef.Definition{}, errors.New("lispico: form 1: flow name is missing")
	}
	name, ok := el[1].(core.String)
	if !ok {
		return flowdef.Definition{}, fmt.Errorf("lispico: form 1: flow name is %s, want a string", kindName(el[1]))
	}
	rest := el[2:]
	var version string
	if len(rest) > 0 && isFieldForm(rest[0], "version") {
		ver, err := versionField(rest[0])
		if err != nil {
			return flowdef.Definition{}, err
		}
		version = ver
		rest = rest[1:]
	}
	if len(rest) == 0 {
		return flowdef.Definition{}, errors.New("lispico: form 1: flow carries no steps")
	}
	steps := make([]flowdef.Step, 0, len(rest))
	for i, item := range rest {
		step, err := parseStep(item, i+1)
		if err != nil {
			return flowdef.Definition{}, err
		}
		steps = append(steps, step)
	}
	return flowdef.Definition{Name: name.V, Version: version, Steps: steps}, nil
}

// versionField reads a (version "<version>") root field. The caller
// confirms the head symbol first, so only the value's shape can fail here.
func versionField(v core.Value) (string, error) {
	el, _ := listItems(v)
	if len(el) != 2 {
		return "", fmt.Errorf(`lispico: form 1: field "version" takes one value, got %d`, len(el)-1)
	}
	s, ok := el[1].(core.String)
	if !ok {
		return "", fmt.Errorf(`lispico: form 1: field "version" is %s, want a string`, kindName(el[1]))
	}
	return s.V, nil
}

func parseStep(v core.Value, index int) (flowdef.Step, error) {
	pos := fmt.Sprintf("form %d", index)
	el, ok := listItems(v)
	if !ok {
		return flowdef.Step{}, fmt.Errorf("lispico: %s: step form is %s, want (<verb> \"<id>\" ...)", pos, kindName(v))
	}
	verb, ok := symbolHead(el)
	if !ok {
		return flowdef.Step{}, fmt.Errorf("lispico: %s: step form carries no verb symbol", pos)
	}
	if len(el) < 2 {
		return flowdef.Step{}, fmt.Errorf("lispico: %s: verb %q: step id is missing", pos, verb)
	}
	id, ok := el[1].(core.String)
	if !ok {
		return flowdef.Step{}, fmt.Errorf("lispico: %s: verb %q: step id is %s, want a string", pos, verb, kindName(el[1]))
	}
	fields, err := parseFieldForms(el[2:])
	if err != nil {
		return flowdef.Step{}, fmt.Errorf("lispico: %s: step %q: %w", pos, id.V, err)
	}
	step, err := buildStep(verb, id.V, newFieldMap(fields))
	if err != nil {
		return flowdef.Step{}, fmt.Errorf("lispico: %s: step %q: %w", pos, id.V, err)
	}
	return step, nil
}

func buildStep(verb, id string, fm fieldMap) (flowdef.Step, error) {
	step := flowdef.Step{ID: id, Kind: flowdef.StepKind(verb)}
	if f, ok := fm.get("input"); ok {
		s, err := f.oneString()
		if err != nil {
			return flowdef.Step{}, err
		}
		step.Input = s
	}
	if f, ok := fm.get("output"); ok {
		s, err := f.oneString()
		if err != nil {
			return flowdef.Step{}, err
		}
		step.Output = s
	}
	var err error
	switch verb {
	case "call":
		err = buildCall(&step, fm)
	case "do":
		f, err := fm.require("do")
		if err != nil {
			return flowdef.Step{}, err
		}
		step.Do, err = f.minSteps(1)
		if err != nil {
			return flowdef.Step{}, err
		}
	case "for":
		err = buildFor(&step, fm)
	case "fork":
		err = buildFork(&step, fm)
	case "switch":
		err = buildSwitch(&step, fm)
	case "try":
		err = buildTry(&step, fm)
	case "wait":
		err = buildWait(&step, fm)
	case "listen":
		err = buildListen(&step, fm)
	case "set":
		err = buildSet(&step, fm)
	case "raise":
		err = buildRaise(&step, fm)
	default:
		return flowdef.Step{}, fmt.Errorf("unknown verb %q", verb)
	}
	if err != nil {
		return flowdef.Step{}, err
	}
	if err := fm.check(); err != nil {
		return flowdef.Step{}, err
	}
	return step, nil
}

func buildCall(step *flowdef.Step, fm fieldMap) error {
	kindF, err := fm.require("kind")
	if err != nil {
		return err
	}
	kind, err := kindF.oneString()
	if err != nil {
		return err
	}
	nameF, err := fm.require("name")
	if err != nil {
		return err
	}
	name, err := nameF.oneString()
	if err != nil {
		return err
	}
	in, err := fm.schema("in")
	if err != nil {
		return err
	}
	out, err := fm.schema("out")
	if err != nil {
		return err
	}
	var approval bool
	if f, ok := fm.get("approval"); ok {
		approval, err = f.approval()
		if err != nil {
			return err
		}
	}
	step.Call = &flowdef.CallStep{Kind: flowdef.CallKind(kind), Name: name, In: in, Out: out, Approval: approval}
	return nil
}

func buildFor(step *flowdef.Step, fm fieldMap) error {
	maxF, err := fm.require("max")
	if err != nil {
		return err
	}
	max, err := maxF.oneInt()
	if err != nil {
		return err
	}
	bodyF, err := fm.require("body")
	if err != nil {
		return err
	}
	body, err := bodyF.minSteps(1)
	if err != nil {
		return err
	}
	step.For = &flowdef.ForStep{Max: max, Body: body}
	return nil
}

func buildFork(step *flowdef.Step, fm fieldMap) error {
	parF, err := fm.require("parallelism")
	if err != nil {
		return err
	}
	parallelism, err := parF.oneInt()
	if err != nil {
		return err
	}
	var onError flowdef.OnError
	if f, ok := fm.get("onError"); ok {
		s, err := f.oneString()
		if err != nil {
			return err
		}
		onError = flowdef.OnError(s)
	}
	bodyF, err := fm.require("body")
	if err != nil {
		return err
	}
	body, err := bodyF.minSteps(1)
	if err != nil {
		return err
	}
	step.Fork = &flowdef.ForkStep{Parallelism: parallelism, OnError: onError, Body: body}
	return nil
}

func buildSwitch(step *flowdef.Step, fm fieldMap) error {
	exprF, hasExpr := fm.get("expr")
	classifyF, hasClassify := fm.get("classify")
	if hasExpr == hasClassify {
		if hasExpr {
			return errors.New(`switch carries both "expr" and "classify", want exactly one`)
		}
		return errors.New(`switch carries neither "expr" nor "classify"`)
	}
	var sw flowdef.SwitchStep
	if hasExpr {
		expr, err := exprF.oneString()
		if err != nil {
			return err
		}
		sw.Expr = expr
	} else {
		classify, err := classifyF.classify()
		if err != nil {
			return err
		}
		sw.Classify = classify
	}
	casesF, err := fm.require("cases")
	if err != nil {
		return err
	}
	sw.Cases, err = casesF.cases()
	if err != nil {
		return err
	}
	step.Switch = &sw
	return nil
}

func buildTry(step *flowdef.Step, fm fieldMap) error {
	bodyF, err := fm.require("body")
	if err != nil {
		return err
	}
	body, err := bodyF.minSteps(1)
	if err != nil {
		return err
	}
	catchF, err := fm.require("catch")
	if err != nil {
		return err
	}
	catch, err := catchF.minSteps(1)
	if err != nil {
		return err
	}
	step.Try = &flowdef.TryStep{Body: body, Catch: catch}
	return nil
}

func buildWait(step *flowdef.Step, fm fieldMap) error {
	durF, err := fm.require("duration")
	if err != nil {
		return err
	}
	d, err := durF.duration()
	if err != nil {
		return err
	}
	step.Wait = &flowdef.WaitStep{Duration: d}
	return nil
}

func buildListen(step *flowdef.Step, fm fieldMap) error {
	eventF, err := fm.require("event")
	if err != nil {
		return err
	}
	event, err := eventF.oneString()
	if err != nil {
		return err
	}
	keyF, err := fm.require("key")
	if err != nil {
		return err
	}
	key, err := keyF.oneString()
	if err != nil {
		return err
	}
	step.Listen = &flowdef.ListenStep{Event: event, Key: key}
	return nil
}

func buildSet(step *flowdef.Step, fm fieldMap) error {
	exprF, err := fm.require("expr")
	if err != nil {
		return err
	}
	expr, err := exprF.oneString()
	if err != nil {
		return err
	}
	step.Set = &flowdef.SetStep{Expr: expr}
	return nil
}

func buildRaise(step *flowdef.Step, fm fieldMap) error {
	msgF, err := fm.require("message")
	if err != nil {
		return err
	}
	msg, err := msgF.oneString()
	if err != nil {
		return err
	}
	step.Raise = &flowdef.RaiseStep{Message: msg}
	return nil
}

// field is one (<name> <value>...) form with its head symbol resolved.
type field struct {
	name   string
	values []core.Value
}

func parseFieldForms(items []core.Value) ([]field, error) {
	fields := make([]field, 0, len(items))
	seen := make(map[string]struct{}, len(items))
	for _, item := range items {
		el, ok := listItems(item)
		if !ok {
			return nil, fmt.Errorf("field form is %s, want (<name> ...)", kindName(item))
		}
		if len(el) == 0 {
			return nil, errors.New("field form is empty, want (<name> ...)")
		}
		head, ok := el[0].(core.Symbol)
		if !ok {
			return nil, fmt.Errorf("field name is %s, want a symbol", kindName(el[0]))
		}
		if _, dup := seen[head.V]; dup {
			return nil, fmt.Errorf("duplicate field %q", head.V)
		}
		seen[head.V] = struct{}{}
		fields = append(fields, field{name: head.V, values: el[1:]})
	}
	return fields, nil
}

// fieldMap indexes the field forms of one step and tracks which ones a
// verb constructor consumed, so unknown fields fail the step.
type fieldMap struct {
	m    map[string]field
	used map[string]struct{}
}

func newFieldMap(fields []field) fieldMap {
	m := fieldMap{m: make(map[string]field, len(fields)), used: make(map[string]struct{}, len(fields))}
	for _, f := range fields {
		m.m[f.name] = f
	}
	return m
}

func (m fieldMap) get(name string) (field, bool) {
	f, ok := m.m[name]
	if ok {
		m.used[name] = struct{}{}
	}
	return f, ok
}

func (m fieldMap) require(name string) (field, error) {
	f, ok := m.get(name)
	if !ok {
		return field{}, fmt.Errorf("missing field %q", name)
	}
	return f, nil
}

// check reports the fields the verb constructor never consumed. Names come
// out sorted so one step with several unknown fields always reports the
// same first offender.
func (m fieldMap) check() error {
	for _, name := range slices.Sorted(maps.Keys(m.m)) {
		if _, ok := m.used[name]; !ok {
			return fmt.Errorf("unknown field %q", name)
		}
	}
	return nil
}

func (f field) arityOne() (core.Value, error) {
	if len(f.values) != 1 {
		return nil, fmt.Errorf("field %q takes one value, got %d", f.name, len(f.values))
	}
	return f.values[0], nil
}

func (f field) oneString() (string, error) {
	v, err := f.arityOne()
	if err != nil {
		return "", err
	}
	s, ok := v.(core.String)
	if !ok {
		return "", fmt.Errorf("field %q is %s, want a string", f.name, kindName(v))
	}
	return s.V, nil
}

func (f field) oneInt() (int, error) {
	v, err := f.arityOne()
	if err != nil {
		return 0, err
	}
	n, ok := v.(core.Int)
	if !ok {
		return 0, fmt.Errorf("field %q is %s, want an integer", f.name, kindName(v))
	}
	if n.V > math.MaxInt || n.V < math.MinInt {
		return 0, fmt.Errorf("field %q value %d does not fit an int", f.name, n.V)
	}
	return int(n.V), nil
}

func (f field) approval() (bool, error) {
	v, err := f.arityOne()
	if err != nil {
		return false, err
	}
	switch t := v.(type) {
	case core.Bool:
		return t.V, nil
	case core.String:
		switch t.V {
		case "required":
			return true, nil
		case "optional":
			return false, nil
		default:
			return false, fmt.Errorf(`field %q: unknown form %q, want a bool or "required"|"optional"`, f.name, t.V)
		}
	default:
		return false, fmt.Errorf(`field %q is %s, want a bool or "required"|"optional"`, f.name, kindName(v))
	}
}

func (f field) duration() (time.Duration, error) {
	v, err := f.arityOne()
	if err != nil {
		return 0, err
	}
	switch t := v.(type) {
	case core.String:
		d, err := time.ParseDuration(t.V)
		if err != nil {
			return 0, fmt.Errorf("field %q: %w", f.name, err)
		}
		return d, nil
	case core.Int:
		return time.Duration(t.V), nil
	default:
		return 0, fmt.Errorf("field %q is %s, want a duration string or integer nanoseconds", f.name, kindName(v))
	}
}

// steps decodes zero or more step forms in source order. The index of each
// nested form restarts at 1 inside the body it belongs to.
func (f field) steps() ([]flowdef.Step, error) {
	out := make([]flowdef.Step, 0, len(f.values))
	for i, v := range f.values {
		step, err := parseStep(v, i+1)
		if err != nil {
			return nil, err
		}
		out = append(out, step)
	}
	return out, nil
}

func (f field) minSteps(min int) ([]flowdef.Step, error) {
	steps, err := f.steps()
	if err != nil {
		return nil, err
	}
	if len(steps) < min {
		return nil, fmt.Errorf("field %q takes at least %d steps, got %d", f.name, min, len(steps))
	}
	return steps, nil
}

func (f field) cases() ([]flowdef.Case, error) {
	if len(f.values) == 0 {
		return nil, fmt.Errorf("field %q takes at least one case", f.name)
	}
	out := make([]flowdef.Case, 0, len(f.values))
	for i, v := range f.values {
		c, err := parseCase(v)
		if err != nil {
			return nil, fmt.Errorf("case %d: %w", i+1, err)
		}
		out = append(out, c)
	}
	return out, nil
}

func parseCase(v core.Value) (flowdef.Case, error) {
	el, ok := listItems(v)
	if !ok {
		return flowdef.Case{}, fmt.Errorf("case form is %s, want (case ...)", kindName(v))
	}
	if head, ok := symbolHead(el); !ok || head != "case" {
		return flowdef.Case{}, errors.New(`case form must start with the "case" symbol`)
	}
	fields, err := parseFieldForms(el[1:])
	if err != nil {
		return flowdef.Case{}, err
	}
	fm := newFieldMap(fields)
	matchF, err := fm.require("match")
	if err != nil {
		return flowdef.Case{}, err
	}
	match, err := matchF.oneString()
	if err != nil {
		return flowdef.Case{}, err
	}
	bodyF, err := fm.require("body")
	if err != nil {
		return flowdef.Case{}, err
	}
	body, err := bodyF.minSteps(1)
	if err != nil {
		return flowdef.Case{}, err
	}
	if err := fm.check(); err != nil {
		return flowdef.Case{}, err
	}
	return flowdef.Case{Match: match, Body: body}, nil
}

func (f field) classify() (*flowdef.ClassifyStep, error) {
	fields, err := parseFieldForms(f.values)
	if err != nil {
		return nil, err
	}
	fm := newFieldMap(fields)
	profileF, err := fm.require("profile")
	if err != nil {
		return nil, err
	}
	profile, err := profileF.oneString()
	if err != nil {
		return nil, err
	}
	labelsF, err := fm.require("labels")
	if err != nil {
		return nil, err
	}
	labels, err := labelsF.labels()
	if err != nil {
		return nil, err
	}
	if err := fm.check(); err != nil {
		return nil, err
	}
	return &flowdef.ClassifyStep{Profile: profile, Labels: labels}, nil
}

func (f field) labels() ([]string, error) {
	if len(f.values) == 0 {
		return nil, fmt.Errorf("field %q takes at least one label", f.name)
	}
	out := make([]string, 0, len(f.values))
	for _, v := range f.values {
		s, ok := v.(core.String)
		if !ok {
			return nil, fmt.Errorf("field %q label is %s, want a string", f.name, kindName(v))
		}
		out = append(out, s.V)
	}
	return out, nil
}

// schema decodes an optional (in ...) or (out ...) field whose value is the
// schema's own field list. The doc string must be valid JSON; it is copied
// verbatim into a RawMessage for the canonical encoder to normalize.
func (m fieldMap) schema(name string) (flowdef.Schema, error) {
	f, ok := m.get(name)
	if !ok {
		return flowdef.Schema{}, nil
	}
	fields, err := parseFieldForms(f.values)
	if err != nil {
		return flowdef.Schema{}, err
	}
	fm := newFieldMap(fields)
	var sc flowdef.Schema
	if nf, ok := fm.get("name"); ok {
		sc.Name, err = nf.oneString()
		if err != nil {
			return flowdef.Schema{}, err
		}
	}
	if df, ok := fm.get("doc"); ok {
		doc, err := df.oneString()
		if err != nil {
			return flowdef.Schema{}, err
		}
		var body any
		if err := json.Unmarshal([]byte(doc), &body); err != nil {
			return flowdef.Schema{}, fmt.Errorf("field %q: invalid JSON: %w", f.name, err)
		}
		sc.Doc = json.RawMessage(doc)
	}
	if err := fm.check(); err != nil {
		return flowdef.Schema{}, err
	}
	return sc, nil
}

func listItems(v core.Value) ([]core.Value, bool) {
	if l, ok := v.(core.List); ok {
		return l.ToSlice(), true
	}
	return nil, false
}

func symbolHead(items []core.Value) (string, bool) {
	if len(items) == 0 {
		return "", false
	}
	s, ok := items[0].(core.Symbol)
	if !ok {
		return "", false
	}
	return s.V, true
}

// isFieldForm reports whether v is a field form headed by name. It guards
// the optional root version field against a step that merely looks like one.
func isFieldForm(v core.Value, name string) bool {
	el, ok := listItems(v)
	if !ok {
		return false
	}
	head, ok := symbolHead(el)
	return ok && head == name
}

func kindName(v core.Value) string {
	switch v.(type) {
	case core.String:
		return "a string"
	case core.Int:
		return "an integer"
	case core.Float:
		return "a float"
	case core.Bool:
		return "a bool"
	case core.Symbol:
		return "a symbol"
	case core.Keyword:
		return "a keyword"
	case core.Nil:
		return "nil"
	case core.List:
		return "a list"
	case core.Vector:
		return "a vector"
	case *core.HashMap:
		return "a map"
	default:
		return fmt.Sprintf("a %T", v)
	}
}
