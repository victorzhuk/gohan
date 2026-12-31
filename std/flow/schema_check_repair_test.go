package flow

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
)

func TestSchemaCheckRepair(t *testing.T) {
	t.Run("bounds enforced", func(t *testing.T) {
		schema := json.RawMessage(`{
		  "type": "object",
		  "properties": {
		    "n": {"type": "number", "minimum": 1, "maximum": 3},
		    "x": {"type": "number", "exclusiveMinimum": 0, "exclusiveMaximum": 1},
		    "s": {"type": "string", "minLength": 2, "maxLength": 3},
		    "a": {"type": "array", "minItems": 1, "maxItems": 2, "items": {"type": "string"}}
		  },
		  "required": ["n", "x", "s", "a"],
		  "additionalProperties": false
		}`)
		check, err := parseSchema(schema)
		if err != nil {
			t.Fatalf("parseSchema: %v", err)
		}
		if err := check([]byte(`{"n":1,"x":0.5,"s":"日a","a":["z"]}`)); err != nil {
			t.Fatalf("check(good): %v", err)
		}
		cases := []struct{ name, payload, want string }{
			{"below minimum", `{"n":0.5,"x":0.5,"s":"日a","a":["z"]}`, "below minimum"},
			{"above maximum", `{"n":3.5,"x":0.5,"s":"日a","a":["z"]}`, "above maximum"},
			{"at exclusive minimum", `{"n":1,"x":0,"s":"日a","a":["z"]}`, "not above exclusiveMinimum"},
			{"at exclusive maximum", `{"n":1,"x":1,"s":"日a","a":["z"]}`, "not below exclusiveMaximum"},
			{"below min length", `{"n":1,"x":0.5,"s":"a","a":["z"]}`, "below minLength"},
			{"above max length", `{"n":1,"x":0.5,"s":"日日日a","a":["z"]}`, "above maxLength"},
			{"below min items", `{"n":1,"x":0.5,"s":"日a","a":[]}`, "below minItems"},
			{"above max items", `{"n":1,"x":0.5,"s":"日a","a":["1","2","3"]}`, "above maxItems"},
		}
		for _, tc := range cases {
			err := check([]byte(tc.payload))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
			}
		}
	})

	t.Run("typeless keyword constraints compiled", func(t *testing.T) {
		schema := json.RawMessage(`{
		  "type": "object",
		  "properties": {
		    "n": {"minimum": 1, "maximum": 3},
		    "s": {"minLength": 2},
		    "a": {"minItems": 1},
		    "tag": {"enum": ["x", "y"]}
		  },
		  "additionalProperties": false
		}`)
		check, err := parseSchema(schema)
		if err != nil {
			t.Fatalf("parseSchema: %v", err)
		}
		if err := check([]byte(`{"n":2,"s":"ab","a":[1],"tag":"x"}`)); err != nil {
			t.Fatalf("check(good): %v", err)
		}
		for _, tc := range []struct{ name, payload, want string }{
			{"below minimum", `{"n":0,"s":"ab","a":[1],"tag":"x"}`, "below minimum"},
			{"above maximum", `{"n":4,"s":"ab","a":[1],"tag":"x"}`, "above maximum"},
			{"below min length", `{"n":2,"s":"a","a":[1],"tag":"x"}`, "below minLength"},
			{"below min items", `{"n":2,"s":"ab","a":[],"tag":"x"}`, "below minItems"},
			{"enum mismatch", `{"n":2,"s":"ab","a":[1],"tag":"z"}`, "not in enum"},
		} {
			err := check([]byte(tc.payload))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: err = %v, want %q", tc.name, err, tc.want)
			}
		}
		root, err := parseSchema(json.RawMessage(`{"minimum": 1}`))
		if err != nil {
			t.Fatalf("parseSchema(typeless root): %v", err)
		}
		if err := root([]byte(`0`)); err == nil || !strings.Contains(err.Error(), "below minimum") {
			t.Fatalf("typeless root check(0) = %v, want below minimum", err)
		}
		if err := root([]byte(`2`)); err != nil {
			t.Fatalf("typeless root check(2) = %v, want nil", err)
		}
		lax, err := parseSchema(json.RawMessage(`{}`))
		if err != nil {
			t.Fatalf("parseSchema(lax): %v", err)
		}
		for _, payload := range []string{`0`, `"anything"`, `null`} {
			if err := lax([]byte(payload)); err != nil {
				t.Fatalf("lax check(%s) = %v, want nil", payload, err)
			}
		}
	})

	t.Run("unknown and empty types rejected", func(t *testing.T) {
		for _, schema := range []string{
			`{"type":"date"}`,
			`{"type":""}`,
			`{"type":[]}`,
			`{"type":["string","bogus"]}`,
			`{"type":"object","properties":{"x":{"type":"widget"}}}`,
		} {
			_, err := parseSchema(json.RawMessage(schema))
			if err == nil || !strings.Contains(err.Error(), "parse response schema: unsupported type") {
				t.Errorf("parseSchema(%s) = %v, want unsupported type", schema, err)
			}
		}
	})
}

func TestExtractRepairTurns(t *testing.T) {
	t.Run("fallback invalid json becomes null args", func(t *testing.T) {
		m := &scriptedModel{profile: types.ModelProfile{Name: "cheap"}}
		m.streams = [][]streamItem{
			{{chunk: types.ModelChunk{Kind: types.DeltaToolArgs, Delta: `not json`}}},
			{{chunk: types.ModelChunk{Kind: types.DeltaToolArgs, Delta: `{"total":4}`}}},
		}
		s := recipeStack(t, chains.PromptSet{RepairInstruction: "fix it"}, m)
		got, err := Extract[invoice](s, "cheap").Invoke(gohanctx(), nil)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if got.Total != 4 {
			t.Fatalf("result = %+v, want total 4", got)
		}
		if m.calls != 2 {
			t.Fatalf("model calls = %d, want the one repair turn", m.calls)
		}
		msgs := m.requests[1].Messages
		if len(msgs) != 3 {
			t.Fatalf("repair messages = %d, want user, assistant and one user reply", len(msgs))
		}
		use, ok := msgs[1].Blocks[0].(types.ToolUse)
		if !ok {
			t.Fatalf("assistant block = %T, want types.ToolUse", msgs[1].Blocks[0])
		}
		if string(use.Args) != "null" {
			t.Errorf("ToolUse.Args = %s, want null for invalid JSON", use.Args)
		}
		last := msgs[2]
		if last.Role != types.RoleUser || len(last.Blocks) != 2 {
			t.Fatalf("repair reply = %+v, want one ToolResult and one instruction", last)
		}
		res, ok := last.Blocks[0].(types.ToolResult)
		if !ok {
			t.Fatalf("repair block[0] = %T, want types.ToolResult", last.Blocks[0])
		}
		if res.Error == nil || res.Error.Message != res.Content[0].(types.Text).Text {
			t.Fatalf("ToolResult = %+v, want the error text on both fields", res)
		}
		if !strings.Contains(res.Error.Message, "structured output:") {
			t.Errorf("ToolResult error = %q, want the structured output error", res.Error.Message)
		}
		if got := last.Blocks[1].(types.Text).Text; got != "fix it" {
			t.Errorf("repair text = %q, want the instruction", got)
		}
	})

	t.Run("fallback valid json args preserved", func(t *testing.T) {
		m := &scriptedModel{profile: types.ModelProfile{Name: "cheap"}}
		m.streams = [][]streamItem{
			{{chunk: types.ModelChunk{Kind: types.DeltaToolArgs, Delta: `{"total":0}`}}},
			{{chunk: types.ModelChunk{Kind: types.DeltaToolArgs, Delta: `{"total":4}`}}},
		}
		s := recipeStack(t, chains.PromptSet{}, m)
		if _, err := Extract[invoice](s, "cheap").Invoke(gohanctx(), nil); err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		msgs := m.requests[1].Messages
		use, ok := msgs[1].Blocks[0].(types.ToolUse)
		if !ok {
			t.Fatalf("assistant block = %T, want types.ToolUse", msgs[1].Blocks[0])
		}
		if string(use.Args) != `{"total":0}` {
			t.Errorf("ToolUse.Args = %s, want the valid JSON preserved", use.Args)
		}
		last := msgs[2]
		if last.Role != types.RoleUser || len(last.Blocks) != 1 {
			t.Fatalf("repair reply = %+v, want only the ToolResult without instruction", last)
		}
		if _, ok := last.Blocks[0].(types.ToolResult); !ok {
			t.Fatalf("repair block = %T, want types.ToolResult", last.Blocks[0])
		}
	})

	t.Run("constrained repair carries error then instruction", func(t *testing.T) {
		m := newConstrainedTextModel("cheap", `{"total":0}`, `{"total":6}`)
		s := recipeStack(t, chains.PromptSet{RepairInstruction: "fix it"}, m)
		got, err := Extract[invoice](s, "cheap").Invoke(gohanctx(), nil)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if got.Total != 6 {
			t.Fatalf("result = %+v, want total 6", got)
		}
		msgs := m.requests[1].Messages
		if len(msgs) != 3 {
			t.Fatalf("repair messages = %d, want user, assistant and one user reply", len(msgs))
		}
		for i := 1; i < len(msgs); i++ {
			if msgs[i-1].Role == types.RoleUser && msgs[i].Role == types.RoleUser {
				t.Fatalf("messages %d and %d are consecutive user turns", i-1, i)
			}
		}
		last := msgs[2]
		if last.Role != types.RoleUser || len(last.Blocks) != 2 {
			t.Fatalf("repair reply = %+v, want the error and the instruction", last)
		}
		errText, ok := last.Blocks[0].(types.Text)
		if !ok || !strings.Contains(errText.Text, "below minimum") {
			t.Fatalf("repair error block = %v, want the validation error", last.Blocks[0])
		}
		if got := last.Blocks[1].(types.Text).Text; got != "fix it" {
			t.Errorf("repair text = %q, want the instruction", got)
		}
	})
}

func TestJudgeSchemaCheck(t *testing.T) {
	m := newConstrainedTextModel("cheap", `{"score":1.5}`, `{"score":0.5}`)
	d := Judge[string](recipeStack(t, chains.PromptSet{}, m), "cheap", "rate it")
	dec, err := d.Decide(gohanctx(), "candidate")
	if err != nil {
		t.Fatalf("Decide: %v", err)
	}
	if dec.Value != 0.5 {
		t.Fatalf("score = %v, want 0.5 after the repair turn", dec.Value)
	}
	if m.calls != 2 {
		t.Fatalf("model calls = %d, want the one repair turn", m.calls)
	}
	last := m.requests[1].Messages[len(m.requests[1].Messages)-1]
	if last.Role != types.RoleUser || len(last.Blocks) == 0 {
		t.Fatalf("repair reply = %+v, want the schema error", last)
	}
	errText, ok := last.Blocks[0].(types.Text)
	if !ok || !strings.Contains(errText.Text, "$.score") || !strings.Contains(errText.Text, "above maximum") {
		t.Fatalf("repair error = %v, want the schema bound named at $.score", last.Blocks[0])
	}
}

func TestClassifyRepair(t *testing.T) {
	t.Run("empty labels rejected", func(t *testing.T) {
		m := newConstrainedTextModel("cheap", `{"label":"refund"}`)
		s := recipeStack(t, chains.PromptSet{}, m)
		_, err := Classify(s, "cheap", []label{}).Invoke(gohanctx(), nil)
		if err == nil || !strings.Contains(err.Error(), "flow.classify: labels must not be empty") {
			t.Fatalf("err = %v, want labels must not be empty", err)
		}
		if m.calls != 0 {
			t.Fatalf("model calls = %d, want 0 before the provider", m.calls)
		}
	})

	t.Run("undeclared key repaired through schema check", func(t *testing.T) {
		m := &scriptedModel{profile: types.ModelProfile{Name: "cheap"}}
		m.profile.Caps.Constrained = true
		got, err := classifyCall(t, m, `{"label":"refund","extra":"x"}`, `{"label":"billing"}`)
		if err != nil {
			t.Fatalf("Invoke: %v", err)
		}
		if got != "billing" {
			t.Fatalf("label = %q, want billing", got)
		}
		if m.calls != 2 {
			t.Fatalf("model calls = %d, want the one repair turn", m.calls)
		}
		last := m.requests[1].Messages[len(m.requests[1].Messages)-1]
		if last.Role != types.RoleUser || len(last.Blocks) == 0 {
			t.Fatalf("repair reply = %+v, want the schema error", last)
		}
		errText, ok := last.Blocks[0].(types.Text)
		if !ok || !strings.Contains(errText.Text, "undeclared key") {
			t.Fatalf("repair error = %v, want the undeclared key named", last.Blocks[0])
		}
	})

	t.Run("outside label set stays permanent after repairs", func(t *testing.T) {
		m := &scriptedModel{profile: types.ModelProfile{Name: "cheap"}}
		m.profile.Caps.Constrained = true
		_, err := classifyCall(t, m, `{"label":"car"}`, `{"label":"car"}`)
		var me *types.ModelError
		if !errors.As(err, &me) || me.Class != types.ClassPermanent {
			t.Fatalf("err = %v, want a Permanent model error", err)
		}
	})
}
