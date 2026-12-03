package flowdef

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func validDef() Definition {
	return Definition{
		Name:    "demo",
		Version: "1",
		Steps: []Step{
			{ID: "pick", Kind: StepSet, Set: &SetStep{Expr: `"hello"`}},
			{ID: "fetch", Kind: StepCall, Input: "url", Output: "page", Call: &CallStep{
				Kind: CallTool,
				Name: "http-get",
				In:   Schema{Name: "GetIn"},
				Out:  Schema{Doc: json.RawMessage(`{"type":"object"}`)},
			}},
			{ID: "body", Kind: StepDo, Do: []Step{
				{ID: "tick", Kind: StepSet, Set: &SetStep{Expr: "1"}},
			}},
			{ID: "loop", Kind: StepFor, For: &ForStep{Max: 3, Body: []Step{
				{ID: "tick", Kind: StepRaise, Raise: &RaiseStep{Message: "again"}},
			}}},
			{ID: "race", Kind: StepFork, Fork: &ForkStep{Parallelism: 2, OnError: Collect, Body: []Step{
				{ID: "arm", Kind: StepWait, Wait: &WaitStep{Duration: time.Second}},
			}}},
			{ID: "route", Kind: StepSwitch, Switch: &SwitchStep{Expr: "kind", Cases: []Case{
				{Match: "a", Body: []Step{{ID: "a", Kind: StepRaise, Raise: &RaiseStep{Message: "a"}}}},
				{Match: "_", Body: []Step{{ID: "b", Kind: StepSet, Set: &SetStep{Expr: "2"}}}},
			}}},
			{ID: "guard", Kind: StepTry, Try: &TryStep{
				Body:  []Step{{ID: "risky", Kind: StepRaise, Raise: &RaiseStep{Message: "boom"}}},
				Catch: []Step{{ID: "calm", Kind: StepSet, Set: &SetStep{Expr: `"caught"`}}},
			}},
			{ID: "pause", Kind: StepWait, Wait: &WaitStep{Duration: 1500 * time.Millisecond}},
			{ID: "hear", Kind: StepListen, Listen: &ListenStep{Event: "tick", Key: "last"}},
			{ID: "stop", Kind: StepRaise, Raise: &RaiseStep{Message: "done"}},
		},
	}
}

func TestValidateAcceptsEveryVerb(t *testing.T) {
	if err := Validate(validDef()); err != nil {
		t.Fatalf("valid definition rejected: %v", err)
	}
}

func TestValidateAcceptsClassifySwitch(t *testing.T) {
	def := validDef()
	def.Steps[5].Switch.Expr = ""
	def.Steps[5].Switch.Classify = &ClassifyStep{Profile: "support", Labels: []string{"billing", "other"}}
	if err := Validate(def); err != nil {
		t.Fatalf("classify switch rejected: %v", err)
	}
}

func TestValidateStructuralRules(t *testing.T) {
	cases := []struct {
		name string
		want string
		mut  func(*Definition)
	}{
		{"definition name empty", "name", func(d *Definition) { d.Name = "" }},
		{"definition steps empty", "steps", func(d *Definition) { d.Steps = nil }},
		{"step id empty", "id", func(d *Definition) { d.Steps[0].ID = "" }},
		{"duplicate id", `"pick"`, func(d *Definition) { d.Steps[9].ID = "pick" }},
		{"unknown kind", `"pick"`, func(d *Definition) { d.Steps[0].Kind = StepKind("mystery") }},
		{"missing payload", `"pick"`, func(d *Definition) { d.Steps[0].Set = nil }},
		{"extra payload", `"stop"`, func(d *Definition) { d.Steps[9].Set = &SetStep{Expr: "1"} }},
		{"do body empty", `"body"`, func(d *Definition) { d.Steps[2].Do = nil }},
		{"for max not positive", `"loop"`, func(d *Definition) { d.Steps[3].For.Max = 0 }},
		{"fork parallelism not positive", `"race"`, func(d *Definition) { d.Steps[4].Fork.Parallelism = 0 }},
		{"fork onError unknown", `"race"`, func(d *Definition) { d.Steps[4].Fork.OnError = "bogus" }},
		{"switch sets both", `"route"`, func(d *Definition) {
			d.Steps[5].Switch.Classify = &ClassifyStep{Profile: "p", Labels: []string{"x"}}
		}},
		{"switch sets neither", `"route"`, func(d *Definition) { d.Steps[5].Switch.Expr = "" }},
		{"switch without cases", `"route"`, func(d *Definition) { d.Steps[5].Switch.Cases = nil }},
		{"case match empty", `"route"`, func(d *Definition) { d.Steps[5].Switch.Cases[0].Match = "" }},
		{"classify profile empty", `"route"`, func(d *Definition) {
			d.Steps[5].Switch.Expr = ""
			d.Steps[5].Switch.Classify = &ClassifyStep{Labels: []string{"x"}}
		}},
		{"classify labels empty", `"route"`, func(d *Definition) {
			d.Steps[5].Switch.Expr = ""
			d.Steps[5].Switch.Classify = &ClassifyStep{Profile: "p"}
		}},
		{"try body empty", `"guard"`, func(d *Definition) { d.Steps[6].Try.Body = nil }},
		{"try catch empty", `"guard"`, func(d *Definition) { d.Steps[6].Try.Catch = nil }},
		{"wait duration not positive", `"pause"`, func(d *Definition) { d.Steps[7].Wait.Duration = 0 }},
		{"listen event empty", `"hear"`, func(d *Definition) { d.Steps[8].Listen.Event = "" }},
		{"listen key empty", `"hear"`, func(d *Definition) { d.Steps[8].Listen.Key = "" }},
		{"set expr empty", `"pick"`, func(d *Definition) { d.Steps[0].Set.Expr = "" }},
		{"raise message empty", `"stop"`, func(d *Definition) { d.Steps[9].Raise.Message = "" }},
		{"call name empty", `"fetch"`, func(d *Definition) { d.Steps[1].Call.Name = "" }},
		{"call kind unknown", `"fetch"`, func(d *Definition) { d.Steps[1].Call.Kind = CallKind("widget") }},
		{"call doc invalid json", `"fetch"`, func(d *Definition) {
			d.Steps[1].Call.In = Schema{Doc: json.RawMessage(`{"type":`)}
		}},
		{"nested do step invalid", `"tick"`, func(d *Definition) { d.Steps[2].Do[0].Set.Expr = "" }},
		{"nested for step invalid", `"tick"`, func(d *Definition) { d.Steps[3].For.Body[0].Raise.Message = "" }},
		{"nested fork step invalid", `"arm"`, func(d *Definition) { d.Steps[4].Fork.Body[0].Wait.Duration = 0 }},
		{"nested try catch step invalid", `"calm"`, func(d *Definition) { d.Steps[6].Try.Catch[0].Set.Expr = "" }},
		{"nested case step invalid", `"a"`, func(d *Definition) {
			d.Steps[5].Switch.Cases[0].Body[0].Raise.Message = ""
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			def := validDef()
			tc.mut(&def)
			err := Validate(def)
			if err == nil {
				t.Fatalf("%s: want rejection, got none", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s: error %q does not mention %s", tc.name, err, tc.want)
			}
		})
	}
}

func TestCanonicalJSONDeterministicRoundTrip(t *testing.T) {
	def := validDef()
	first, err := CanonicalJSON(def)
	if err != nil {
		t.Fatalf("canonical: %v", err)
	}
	second, err := CanonicalJSON(def)
	if err != nil {
		t.Fatalf("canonical: %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatal("two encodings of one definition differ")
	}
	back, err := DecodeJSON(first)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !reflect.DeepEqual(back, def) {
		t.Fatalf("round trip lost data:\nwant %#v\ngot  %#v", def, back)
	}
}

func TestCanonicalJSONCompactsDocs(t *testing.T) {
	compact, err := CanonicalJSON(validDef())
	if err != nil {
		t.Fatalf("canonical: %v", err)
	}
	padded := validDef()
	padded.Steps[1].Call.Out.Doc = json.RawMessage("{\n  \"type\": \"object\"\n}")
	paddedJSON, err := CanonicalJSON(padded)
	if err != nil {
		t.Fatalf("canonical: %v", err)
	}
	if !bytes.Equal(compact, paddedJSON) {
		t.Fatal("doc whitespace changed the canonical bytes")
	}
}

func TestCanonicalJSONDocKeyOrder(t *testing.T) {
	build := func(doc string) Definition {
		def := validDef()
		def.Steps[1].Call.Out = Schema{Doc: json.RawMessage(doc)}
		return def
	}
	first, err := CanonicalJSON(build(`{"a":1,"b":{"x":true,"y":null}}`))
	if err != nil {
		t.Fatalf("CanonicalJSON() error = %v", err)
	}
	second, err := CanonicalJSON(build(`{"b":{"y":null,"x":true},"a":1}`))
	if err != nil {
		t.Fatalf("CanonicalJSON() error = %v", err)
	}
	if !bytes.Equal(first, second) {
		t.Fatalf("doc key order changed canonical bytes:\n%s\n%s", first, second)
	}
}

func TestCanonicalJSONStabilityVector(t *testing.T) {
	def := validDef()
	def.Steps[1].Call.Out = Schema{Doc: json.RawMessage(
		`{"required":["amount"],"type":"object","properties":{"amount":{"minimum":1,"type":"number"}}}`,
	)}
	def.Steps[1].Call.Approval = true
	got, err := CanonicalJSON(def)
	if err != nil {
		t.Fatalf("CanonicalJSON() error = %v", err)
	}
	const want = `{"name":"demo","version":"1","steps":[{"id":"pick","kind":"set","set":{"expr":"\"hello\""}},{"id":"fetch","kind":"call","input":"url","output":"page","call":{"kind":"tool","name":"http-get","in":{"name":"GetIn"},"out":{"doc":{"properties":{"amount":{"minimum":1,"type":"number"}},"required":["amount"],"type":"object"}},"approval":true}},{"id":"body","kind":"do","do":[{"id":"tick","kind":"set","set":{"expr":"1"}}]},{"id":"loop","kind":"for","for":{"max":3,"body":[{"id":"tick","kind":"raise","raise":{"message":"again"}}]}},{"id":"race","kind":"fork","fork":{"parallelism":2,"onError":"collect","body":[{"id":"arm","kind":"wait","wait":{"duration":1000000000}}]}},{"id":"route","kind":"switch","switch":{"expr":"kind","cases":[{"match":"a","body":[{"id":"a","kind":"raise","raise":{"message":"a"}}]},{"match":"_","body":[{"id":"b","kind":"set","set":{"expr":"2"}}]}]}},{"id":"guard","kind":"try","try":{"body":[{"id":"risky","kind":"raise","raise":{"message":"boom"}}],"catch":[{"id":"calm","kind":"set","set":{"expr":"\"caught\""}}]}},{"id":"pause","kind":"wait","wait":{"duration":1500000000}},{"id":"hear","kind":"listen","listen":{"event":"tick","key":"last"}},{"id":"stop","kind":"raise","raise":{"message":"done"}}]}`
	if string(got) != want {
		t.Fatalf("canonical bytes drifted:\ngot:  %s\nwant: %s", got, want)
	}
}

func TestCanonicalJSONRejectsInvalidDoc(t *testing.T) {
	def := validDef()
	def.Steps[1].Call.In.Doc = json.RawMessage(`{"type":`)
	if _, err := CanonicalJSON(def); err == nil || !strings.Contains(err.Error(), `"fetch"`) {
		t.Fatalf("want invalid-doc error naming the step, got %v", err)
	}
}

func TestCanonicalJSONKeepsDocNumbersVerbatim(t *testing.T) {
	def := validDef()
	def.Steps[1].Call.Out.Doc = json.RawMessage(
		`{"n":12345678901234567890,"e":1e400,"small":0.5,"sorted":1,"a":2}`,
	)
	got, err := CanonicalJSON(def)
	if err != nil {
		t.Fatalf("CanonicalJSON() error = %v", err)
	}
	const wantDoc = `"out":{"doc":{"a":2,"e":1e400,"n":12345678901234567890,"small":0.5,"sorted":1}}`
	if !strings.Contains(string(got), wantDoc) {
		t.Fatalf("doc numbers changed in canonical bytes:\ngot:  %s\nwant: %s", got, wantDoc)
	}

	for _, doc := range []string{
		`{}{}`,
		`{"type":"object"}}`,
		`{"type":"object"}]`,
	} {
		trailing := validDef()
		trailing.Steps[1].Call.In.Doc = json.RawMessage(doc)
		if _, err := CanonicalJSON(trailing); err == nil {
			t.Fatalf("want trailing data refused: %s", doc)
		}
	}
}

func TestCanonicalJSONPreservesNilSwitchCases(t *testing.T) {
	build := func(cases []Case) Definition {
		return Definition{
			Name: "route",
			Steps: []Step{
				{ID: "route", Kind: StepSwitch, Switch: &SwitchStep{Expr: "kind", Cases: cases}},
			},
		}
	}
	if err := Validate(build(nil)); err == nil {
		t.Fatal("want Validate to refuse a caseless switch")
	}
	nilCases, err := CanonicalJSON(build(nil))
	if err != nil {
		t.Fatalf("canonical: %v", err)
	}
	const nilWant = `{"name":"route","steps":[{"id":"route","kind":"switch","switch":{"expr":"kind","cases":null}}]}`
	if string(nilCases) != nilWant {
		t.Fatalf("canonical bytes dropped nil cases:\n got %s\nwant %s", nilCases, nilWant)
	}
	back, err := DecodeJSON(nilCases)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !reflect.DeepEqual(back, build(nil)) {
		t.Fatalf("round trip lost nil cases:\n got %#v\nwant %#v", back, build(nil))
	}
	emptyCases, err := CanonicalJSON(build([]Case{}))
	if err != nil {
		t.Fatalf("canonical: %v", err)
	}
	const emptyWant = `{"name":"route","steps":[{"id":"route","kind":"switch","switch":{"expr":"kind","cases":[]}}]}`
	if string(emptyCases) != emptyWant {
		t.Fatalf("canonical bytes changed non-nil empty cases:\n got %s\nwant %s", emptyCases, emptyWant)
	}
	back, err = DecodeJSON(emptyCases)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if back.Steps[0].Switch.Cases == nil || len(back.Steps[0].Switch.Cases) != 0 {
		t.Fatalf("round trip lost non-nil empty cases: %#v", back.Steps[0].Switch.Cases)
	}
}

func TestDecodeJSONRefusesUnknownKeys(t *testing.T) {
	top := `{"name":"demo","steps":[],"surprise":1}`
	if _, err := DecodeJSON([]byte(top)); err == nil {
		t.Fatal("want unknown top-level key refused")
	}
	nested := `{"name":"demo","steps":[{"id":"s","kind":"set","set":{"expr":"1","nope":2}}]}`
	if _, err := DecodeJSON([]byte(nested)); err == nil {
		t.Fatal("want unknown nested key refused")
	}
}

func TestDecodeJSONRefusesTrailingData(t *testing.T) {
	src := `{"name":"demo","steps":[]} {"name":"other","steps":[]}`
	if _, err := DecodeJSON([]byte(src)); err == nil {
		t.Fatal("want trailing document refused")
	}
}

func TestCanonicalDefOwnsInputMemory(t *testing.T) {
	def := validDef()
	def.Steps[1].Call.Out.Doc = json.RawMessage(`  { "type" : "object" }  `)
	def.Steps[5].Switch.Expr = ""
	def.Steps[5].Switch.Classify = &ClassifyStep{Profile: "support", Labels: []string{"billing", "other"}}

	got, err := canonicalDef(def)
	if err != nil {
		t.Fatalf("canonicalDef() error = %v", err)
	}

	def.Steps[1].Call.Out.Doc[3] = 'X'
	def.Steps[5].Switch.Classify.Profile = "hacked"
	def.Steps[5].Switch.Classify.Labels[0] = "hacked"
	def.Steps[7].Wait.Duration = 99 * time.Second
	def.Steps[8].Listen.Event = "hacked"
	def.Steps[9].Raise.Message = "hacked"
	def.Steps[2].Do[0].Set.Expr = "hacked"

	if gotDoc := string(got.Steps[1].Call.Out.Doc); gotDoc != `{"type":"object"}` {
		t.Errorf("canonical Doc = %s, want the compacted copy", gotDoc)
	}
	if got.Steps[5].Switch.Classify.Profile != "support" {
		t.Errorf("canonical Classify.Profile = %q, want %q", got.Steps[5].Switch.Classify.Profile, "support")
	}
	if labels := got.Steps[5].Switch.Classify.Labels; labels[0] != "billing" || labels[1] != "other" {
		t.Errorf("canonical Labels = %v, want [billing other]", labels)
	}
	if got.Steps[7].Wait.Duration != 1500*time.Millisecond {
		t.Errorf("canonical Wait.Duration = %v, want 1.5s", got.Steps[7].Wait.Duration)
	}
	if got.Steps[8].Listen.Event != "tick" {
		t.Errorf("canonical Listen.Event = %q, want %q", got.Steps[8].Listen.Event, "tick")
	}
	if got.Steps[9].Raise.Message != "done" {
		t.Errorf("canonical Raise.Message = %q, want %q", got.Steps[9].Raise.Message, "done")
	}
	if got.Steps[2].Do[0].Set.Expr != "1" {
		t.Errorf("canonical nested Set.Expr = %q, want %q", got.Steps[2].Do[0].Set.Expr, "1")
	}
}
