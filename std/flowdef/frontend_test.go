package flowdef

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	model "github.com/victorzhuk/gohan/core/flowdef"
)

const everyVerbYAML = `name: greeting
version: "1"
steps:
  - id: fetch
    kind: call
    call:
      kind: tool
      name: users.fetch
      in:
        name: FetchIn
      out:
        name: FetchOut
      approval: true
  - id: block
    kind: do
    do:
      - id: loop
        kind: for
        for:
          max: 5
          body:
            - id: beat
              kind: wait
              wait:
                duration: 1500000000
      - id: fan
        kind: fork
        fork:
          parallelism: 2
          onError: collect
          body:
            - id: tune
              kind: set
              set:
                expr: "x + 1"
      - id: route
        kind: switch
        switch:
          classify:
            profile: intent
            labels:
              - sales
              - support
          cases:
            - match: sales
              body:
                - id: listen-stop
                  kind: listen
                  listen:
                    event: stop
                    key: reason
            - match: support
              body:
                - id: sorry
                  kind: raise
                  raise:
                    message: hand off to support
      - id: guard
        kind: try
        try:
          body:
            - id: probe
              kind: wait
              wait:
                duration: 2000000
          catch:
            - id: log
              kind: set
              set:
                expr: "0"
`

func everyVerbDef() model.Definition {
	return model.Definition{
		Name:    "greeting",
		Version: "1",
		Steps: []model.Step{
			{
				ID:   "fetch",
				Kind: model.StepCall,
				Call: &model.CallStep{
					Kind:     model.CallTool,
					Name:     "users.fetch",
					In:       model.Schema{Name: "FetchIn"},
					Out:      model.Schema{Name: "FetchOut"},
					Approval: true,
				},
			},
			{
				ID:   "block",
				Kind: model.StepDo,
				Do: []model.Step{
					{
						ID:   "loop",
						Kind: model.StepFor,
						For: &model.ForStep{
							Max: 5,
							Body: []model.Step{
								{
									ID:   "beat",
									Kind: model.StepWait,
									Wait: &model.WaitStep{Duration: 1500000000},
								},
							},
						},
					},
					{
						ID:   "fan",
						Kind: model.StepFork,
						Fork: &model.ForkStep{
							Parallelism: 2,
							OnError:     model.Collect,
							Body: []model.Step{
								{
									ID:   "tune",
									Kind: model.StepSet,
									Set:  &model.SetStep{Expr: "x + 1"},
								},
							},
						},
					},
					{
						ID:   "route",
						Kind: model.StepSwitch,
						Switch: &model.SwitchStep{
							Classify: &model.ClassifyStep{
								Profile: "intent",
								Labels:  []string{"sales", "support"},
							},
							Cases: []model.Case{
								{
									Match: "sales",
									Body: []model.Step{
										{
											ID:     "listen-stop",
											Kind:   model.StepListen,
											Listen: &model.ListenStep{Event: "stop", Key: "reason"},
										},
									},
								},
								{
									Match: "support",
									Body: []model.Step{
										{
											ID:    "sorry",
											Kind:  model.StepRaise,
											Raise: &model.RaiseStep{Message: "hand off to support"},
										},
									},
								},
							},
						},
					},
					{
						ID:   "guard",
						Kind: model.StepTry,
						Try: &model.TryStep{
							Body: []model.Step{
								{
									ID:   "probe",
									Kind: model.StepWait,
									Wait: &model.WaitStep{Duration: 2000000},
								},
							},
							Catch: []model.Step{
								{
									ID:   "log",
									Kind: model.StepSet,
									Set:  &model.SetStep{Expr: "0"},
								},
							},
						},
					},
				},
			},
		},
	}
}

func TestParseYAMLEveryVerb(t *testing.T) {
	def, err := New().Parse([]byte(everyVerbYAML))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	want := everyVerbDef()
	if !reflect.DeepEqual(def, want) {
		t.Fatalf("Parse() = %+v, want %+v", def, want)
	}
}

func TestParseJSONAndYAMLAgree(t *testing.T) {
	fe := New()
	def, err := fe.Parse([]byte(everyVerbYAML))
	if err != nil {
		t.Fatalf("Parse(yaml) error = %v", err)
	}
	canon, err := model.CanonicalJSON(def)
	if err != nil {
		t.Fatalf("CanonicalJSON() error = %v", err)
	}
	fromJSON, err := fe.Parse(canon)
	if err != nil {
		t.Fatalf("Parse(json) error = %v", err)
	}
	if !reflect.DeepEqual(def, fromJSON) {
		t.Fatalf("JSON and YAML definitions differ: %+v vs %+v", def, fromJSON)
	}
	jsonCanon, err := model.CanonicalJSON(def)
	if err != nil {
		t.Fatalf("CanonicalJSON(yaml def) error = %v", err)
	}
	yamlCanon, err := model.CanonicalJSON(fromJSON)
	if err != nil {
		t.Fatalf("CanonicalJSON(json def) error = %v", err)
	}
	if !bytes.Equal(jsonCanon, yamlCanon) {
		t.Fatalf("canonical bytes differ:\n%s\n%s", jsonCanon, yamlCanon)
	}
}

func TestParseCanonicalJSONRoundTrip(t *testing.T) {
	fe := New()
	def, err := fe.Parse([]byte(everyVerbYAML))
	if err != nil {
		t.Fatalf("Parse(yaml) error = %v", err)
	}
	canon, err := model.CanonicalJSON(def)
	if err != nil {
		t.Fatalf("CanonicalJSON() error = %v", err)
	}
	back, err := fe.Parse(canon)
	if err != nil {
		t.Fatalf("Parse(canonical) error = %v", err)
	}
	if !reflect.DeepEqual(def, back) {
		t.Fatalf("round trip changed the definition: %+v vs %+v", def, back)
	}
}

func TestParseLeadingWhitespaceJSON(t *testing.T) {
	canon, err := model.CanonicalJSON(everyVerbDef())
	if err != nil {
		t.Fatalf("CanonicalJSON() error = %v", err)
	}
	src := append([]byte("\n\t  "), canon...)
	def, err := New().Parse(src)
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if want := everyVerbDef(); !reflect.DeepEqual(def, want) {
		t.Fatalf("Parse() = %+v, want %+v", def, want)
	}
}

func TestParseYAMLDocBlockMapping(t *testing.T) {
	def, err := New().Parse([]byte(`steps:
  - id: charge
    kind: call
    call:
      kind: tool
      name: ledger.charge
      out:
        doc:
          type: object
          required:
            - id
          properties:
            id:
              type: string
`))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	var got, want any
	if err := json.Unmarshal(def.Steps[0].Call.Out.Doc, &got); err != nil {
		t.Fatalf("unmarshal doc: %v", err)
	}
	const wantJSON = `{"properties":{"id":{"type":"string"}},"required":["id"],"type":"object"}`
	if err := json.Unmarshal([]byte(wantJSON), &want); err != nil {
		t.Fatalf("unmarshal want: %v", err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("doc = %s, want %s", def.Steps[0].Call.Out.Doc, wantJSON)
	}
}

func TestParseYAMLApprovalForms(t *testing.T) {
	const src = `name: approve
steps:
  - id: ask
    kind: call
    call:
      kind: tool
      name: ledger.charge
      approval: required
      in:
        name: ChargeIn
  - id: nested
    kind: do
    do:
      - id: inner
        kind: call
        call:
          kind: flow
          name: greet.flow
          approval: optional
`
	def, err := New().Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if !def.Steps[0].Call.Approval {
		t.Fatalf("top-level approval = false, want true")
	}
	if def.Steps[1].Do[0].Call.Approval {
		t.Fatalf("nested approval = true, want false")
	}
}

func TestParseYAMLDocNumbersAreJSONNumbers(t *testing.T) {
	const src = `name: numbers
steps:
  - id: call
    kind: call
    call:
      kind: tool
      name: ledger.charge
      out:
        doc:
          minimum: 0.5
          maximum: 1e3
          ratio: 1.0
          label: "1.5"
`
	def, err := New().Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(def.Steps[0].Call.Out.Doc))
	dec.UseNumber()
	var got any
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("decode doc: %v", err)
	}
	want := map[string]any{
		"maximum": json.Number("1e3"),
		"minimum": json.Number("0.5"),
		"ratio":   json.Number("1.0"),
		"label":   "1.5",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("doc decodes to %+v, want %+v", got, want)
	}
}

func TestParseYAMLQuotedHashAndEscapedQuoteInSequence(t *testing.T) {
	const src = `name: quoted
steps:
  - id: call
    kind: call
    call:
      kind: tool
      name: ledger.charge
      out:
        doc:
          - note: "a # b"
          - note: "escaped \"quote\": ok"
`
	def, err := New().Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(def.Steps[0].Call.Out.Doc))
	dec.UseNumber()
	var got any
	if err := dec.Decode(&got); err != nil {
		t.Fatalf("decode doc: %v", err)
	}
	want := []any{
		map[string]any{"note": "a # b"},
		map[string]any{"note": `escaped "quote": ok`},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("doc decodes to %#v, want %#v", got, want)
	}
}

func TestParseRejects(t *testing.T) {
	tests := []struct {
		name    string
		src     string
		wantErr string
	}{
		{
			name: "yaml unknown key",
			src: `name: x
bogus: 1
steps:
  - id: a
    kind: wait
    wait:
      duration: 1000
`,
			wantErr: "bogus",
		},
		{
			name:    "json unknown key",
			src:     `{"name":"x","steps":[],"bogus":1}`,
			wantErr: "bogus",
		},
		{
			name:    "yaml anchor",
			src:     "name: &a x\n",
			wantErr: "line ",
		},
		{
			name:    "yaml root sequence",
			src:     "- a\n- b\n",
			wantErr: "mapping",
		},
		{
			name:    "yaml empty document",
			src:     "\n \n",
			wantErr: "mapping",
		},
		{
			name: "yaml approval unknown string",
			src: `name: x
steps:
  - id: a
    kind: call
    call:
      kind: tool
      name: pay
      approval: maybe
`,
			wantErr: "approval",
		},
		{
			name:    "json mixed-case unknown key",
			src:     `{"Name":"x","Steps":[],"Bogus":1}`,
			wantErr: "Bogus",
		},
		{
			name:    "json mixed-case approval unknown string",
			src:     `{"Name":"x","Steps":[{"ID":"a","Kind":"call","Call":{"Kind":"tool","Name":"pay","Approval":"maybe"}}]}`,
			wantErr: "Approval",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := New().Parse([]byte(tt.src))
			if err == nil {
				t.Fatalf("Parse() error = nil, want error containing %q", tt.wantErr)
			}
			if !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("Parse() error = %q, want containing %q", err.Error(), tt.wantErr)
			}
		})
	}
}

func TestParseApprovalScopedToCallSteps(t *testing.T) {
	const yamlSrc = `name: scoped
steps:
  - id: top
    kind: call
    call:
      kind: tool
      name: pay
      approval: required
      in:
        name: PayIn
        doc:
          call:
            approval: required
          nested:
            - call:
                approval: optional
  - id: inner
    kind: try
    try:
      body:
        - id: nested
          kind: call
          call:
            kind: flow
            name: child
            approval: optional
      catch:
        - id: fallback
          kind: call
          call:
            kind: tool
            name: pay.fallback
            approval: required
`
	const jsonSrc = `{
		"name": "scoped",
		"steps": [
			{
				"id": "top",
				"kind": "call",
				"call": {
					"kind": "tool",
					"name": "pay",
					"approval": "required",
					"in": {
						"name": "PayIn",
						"doc": {
							"call": {"approval": "required"},
							"nested": [{"call": {"approval": "optional"}}]
						}
					}
				}
			},
			{
				"id": "inner",
				"kind": "try",
				"try": {
					"body": [
						{
							"id": "nested",
							"kind": "call",
							"call": {"kind": "flow", "name": "child", "approval": "optional"}
						}
					],
					"catch": [
						{
							"id": "fallback",
							"kind": "call",
							"call": {"kind": "tool", "name": "pay.fallback", "approval": "required"}
						}
					]
				}
			}
		]
	}`
	for name, src := range map[string]string{"yaml": yamlSrc, "json": jsonSrc} {
		t.Run(name, func(t *testing.T) {
			def, err := New().Parse([]byte(src))
			if err != nil {
				t.Fatalf("Parse() error = %v", err)
			}
			if !def.Steps[0].Call.Approval {
				t.Fatal("top call approval = false, want true")
			}
			try := def.Steps[1].Try
			if try == nil || len(try.Body) != 1 || len(try.Catch) != 1 {
				t.Fatalf("try = %+v, want body and catch steps", try)
			}
			if try.Body[0].Call.Approval {
				t.Fatal("nested call approval = true, want false")
			}
			if !try.Catch[0].Call.Approval {
				t.Fatal("catch call approval = false, want true")
			}
			dec := json.NewDecoder(bytes.NewReader(def.Steps[0].Call.In.Doc))
			var doc map[string]any
			if err := dec.Decode(&doc); err != nil {
				t.Fatalf("decode doc: %v", err)
			}
			call, ok := doc["call"].(map[string]any)
			if !ok || call["approval"] != "required" {
				t.Fatalf("doc call approval = %v, want untouched string", doc["call"])
			}
			nested, ok := doc["nested"].([]any)
			if !ok || len(nested) != 1 {
				t.Fatalf("doc nested = %v, want one entry", doc["nested"])
			}
			entry, ok := nested[0].(map[string]any)
			if !ok {
				t.Fatalf("doc nested entry = %T, want object", nested[0])
			}
			inner, ok := entry["call"].(map[string]any)
			if !ok || inner["approval"] != "optional" {
				t.Fatalf("doc nested approval = %v, want untouched string", entry["call"])
			}
		})
	}
}

func nestedStepsJSONWithKeys(depth int, stepsKey, doKey string) []byte {
	var b strings.Builder
	b.WriteString(`{"name":"deep","` + stepsKey + `":[`)
	for range depth {
		b.WriteString(`{"id":"s","kind":"do","` + doKey + `":[`)
	}
	b.WriteString(`{"id":"leaf","kind":"wait","wait":{"duration":1}}`)
	for range depth {
		b.WriteString(`]}`)
	}
	b.WriteString(`]}`)
	return []byte(b.String())
}

func nestedStepsJSON(depth int) []byte {
	return nestedStepsJSONWithKeys(depth, "steps", "do")
}

func TestParseApprovalDepthCap(t *testing.T) {
	if _, err := New().Parse(nestedStepsJSON(64)); err != nil {
		t.Fatalf("Parse() at depth 64 error = %v", err)
	}
	_, err := New().Parse(nestedStepsJSON(65))
	if !errors.Is(err, ErrDefinitionTooComplex) {
		t.Fatalf("Parse() at depth 65 error = %v, want ErrDefinitionTooComplex", err)
	}
}

func TestParseApprovalDepthCapMixedCase(t *testing.T) {
	cases := []struct {
		name     string
		stepsKey string
		doKey    string
	}{
		{name: "Steps and Do", stepsKey: "Steps", doKey: "Do"},
		{name: "steps and DO", stepsKey: "steps", doKey: "DO"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := New().Parse(nestedStepsJSONWithKeys(64, tc.stepsKey, tc.doKey)); err != nil {
				t.Fatalf("Parse() at depth 64 error = %v", err)
			}
			_, err := New().Parse(nestedStepsJSONWithKeys(65, tc.stepsKey, tc.doKey))
			if !errors.Is(err, ErrDefinitionTooComplex) {
				t.Fatalf("Parse() at depth 65 error = %v, want ErrDefinitionTooComplex", err)
			}
		})
	}
}

func TestParseMixedCaseApproval(t *testing.T) {
	const src = `{
		"Name": "mixed",
		"Steps": [
			{
				"ID": "top",
				"Kind": "call",
				"Call": {
					"Kind": "tool",
					"Name": "pay",
					"Approval": "required",
					"In": {
						"Name": "PayIn",
						"Doc": {
							"Call": {"Approval": "required"}
						}
					}
				}
			},
			{
				"ID": "block",
				"Kind": "do",
				"Do": [
					{
						"ID": "loop",
						"Kind": "for",
						"For": {
							"Max": 1,
							"Body": [
								{"ID": "in-for", "Kind": "call", "Call": {"Kind": "tool", "Name": "a", "Approval": "optional"}}
							]
						}
					},
					{
						"ID": "fan",
						"Kind": "fork",
						"Fork": {
							"Parallelism": 1,
							"Body": [
								{"ID": "in-fork", "Kind": "call", "Call": {"Kind": "tool", "Name": "b", "Approval": "required"}}
							]
						}
					},
					{
						"ID": "route",
						"Kind": "switch",
						"Switch": {
							"Expr": "x",
							"Cases": [
								{
									"Match": "a",
									"Body": [
										{"ID": "in-case", "Kind": "call", "Call": {"Kind": "tool", "Name": "c", "Approval": "optional"}}
									]
								}
							]
						}
					},
					{
						"ID": "guard",
						"Kind": "try",
						"Try": {
							"Body": [
								{"ID": "in-try", "Kind": "call", "Call": {"Kind": "tool", "Name": "d", "Approval": "required"}}
							],
							"Catch": [
								{"ID": "in-catch", "Kind": "call", "Call": {"Kind": "tool", "Name": "e", "Approval": "optional"}}
							]
						}
					}
				]
			}
		]
	}`
	def, err := New().Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	approvalOf := func(step model.Step) bool {
		t.Helper()
		if step.Call == nil {
			t.Fatalf("step %q has no call payload", step.ID)
		}
		return step.Call.Approval
	}
	if len(def.Steps) != 2 {
		t.Fatalf("steps = %d, want 2", len(def.Steps))
	}
	if !approvalOf(def.Steps[0]) {
		t.Fatal("top call approval = false, want true")
	}
	do := def.Steps[1].Do
	if len(do) != 4 {
		t.Fatalf("nested steps = %d, want 4", len(do))
	}
	if approvalOf(do[0].For.Body[0]) {
		t.Fatal("for body approval = true, want false")
	}
	if !approvalOf(do[1].Fork.Body[0]) {
		t.Fatal("fork body approval = false, want true")
	}
	if approvalOf(do[2].Switch.Cases[0].Body[0]) {
		t.Fatal("switch case approval = true, want false")
	}
	if !approvalOf(do[3].Try.Body[0]) {
		t.Fatal("try body approval = false, want true")
	}
	if approvalOf(do[3].Try.Catch[0]) {
		t.Fatal("try catch approval = true, want false")
	}
	var doc map[string]any
	if err := json.Unmarshal(def.Steps[0].Call.In.Doc, &doc); err != nil {
		t.Fatalf("decode doc: %v", err)
	}
	call, ok := doc["Call"].(map[string]any)
	if !ok || call["Approval"] != "required" {
		t.Fatalf("doc call approval = %v, want untouched string", doc["Call"])
	}
}

func TestParseMixedCaseApprovalYAML(t *testing.T) {
	const src = `name: mixed
Steps:
  - id: ask
    kind: call
    Call:
      kind: tool
      name: pay
      Approval: required
      in:
        name: PayIn
        doc:
          Call:
            Approval: required
  - id: nested
    kind: do
    Do:
      - id: inner
        kind: call
        Call:
          kind: flow
          name: child
          Approval: optional
`
	def, err := New().Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	if !def.Steps[0].Call.Approval {
		t.Fatal("top call approval = false, want true")
	}
	if def.Steps[1].Do[0].Call.Approval {
		t.Fatal("nested call approval = true, want false")
	}
	var doc map[string]any
	if err := json.Unmarshal(def.Steps[0].Call.In.Doc, &doc); err != nil {
		t.Fatalf("decode doc: %v", err)
	}
	call, ok := doc["Call"].(map[string]any)
	if !ok || call["Approval"] != "required" {
		t.Fatalf("doc call approval = %v, want untouched string", doc["Call"])
	}
}

func TestParseApprovalWalkIgnoresArgs(t *testing.T) {
	deep := nestedStepsJSONWithKeys(100, "Steps", "Do")
	src := `{"Name":"x","Steps":[{"ID":"a","Kind":"call","Call":{"Kind":"tool","Name":"pay","In":{"Name":"PayIn","Doc":{"Call":{"Approval":"required"},"Nested":` + string(deep) + `}}}}]}`
	def, err := New().Parse([]byte(src))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(def.Steps[0].Call.In.Doc, &doc); err != nil {
		t.Fatalf("decode doc: %v", err)
	}
	call, ok := doc["Call"].(map[string]any)
	if !ok || call["Approval"] != "required" {
		t.Fatalf("doc call approval = %v, want untouched string", doc["Call"])
	}
	nested, ok := doc["Nested"].(map[string]any)
	if !ok || nested["name"] != "deep" {
		t.Fatalf("doc nested = %v, want nested definition", doc["Nested"])
	}
}
