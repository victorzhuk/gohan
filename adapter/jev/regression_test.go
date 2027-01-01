package jev

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func decodeTestJSON(t *testing.T, raw string) any {
	t.Helper()
	var v any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
	return v
}

func TestSchemaValidationRegression(t *testing.T) {
	t.Run("jev.schema-keywords-enforced", func(t *testing.T) {
		schema := decodeTestJSON(t, `{
			"type":"object",
			"minProperties":1,
			"maxProperties":2,
			"required":["name","score"],
			"properties":{
				"name":{"type":"string","minLength":2,"maxLength":4,"pattern":"^a"},
				"score":{"type":"number","minimum":0,"maximum":1},
				"count":{"type":"integer","minItems":1}
			},
			"additionalProperties":false
		}`).(map[string]any)
		if err := validateSchema(schema, "value"); err != nil {
			t.Fatalf("validateSchema: %v", err)
		}
		good := decodeTestJSON(t, `{"name":"ab","score":0.5}`)
		if err := schemaMatch(schema, good, "value"); err != nil {
			t.Errorf("good value rejected: %v", err)
		}
		for _, tc := range []struct{ name, raw string }{
			{"minLength", `{"name":"a","score":0.5}`},
			{"maxLength", `{"name":"abcde","score":0.5}`},
			{"pattern", `{"name":"bb","score":0.5}`},
			{"minimum", `{"name":"ab","score":-0.1}`},
			{"maximum", `{"name":"ab","score":1.1}`},
			{"unknown-member", `{"name":"ab","score":0.5,"extra":1}`},
			{"missing-required", `{"name":"ab"}`},
			{"integer-type", `{"name":"ab","score":0.5,"count":1.5}`},
		} {
			if err := schemaMatch(schema, decodeTestJSON(t, tc.raw), "value"); err == nil {
				t.Errorf("%s: %s accepted, want mismatch", tc.name, tc.raw)
			}
		}
		unsupported := map[string]any{"oneOf": []any{}}
		if err := validateSchema(unsupported, "value"); err == nil {
			t.Errorf("unsupported keyword accepted")
		}
	})

	t.Run("jev.numeric-enum-matches-json-number", func(t *testing.T) {
		schema := decodeTestJSON(t, `{"type":"number","enum":[1,2.5]}`).(map[string]any)
		if err := validateSchema(schema, "value"); err != nil {
			t.Fatalf("validateSchema: %v", err)
		}
		for _, raw := range []string{"1", "1.0", "2.500"} {
			if err := schemaMatch(schema, decodeTestJSON(t, raw), "value"); err != nil {
				t.Errorf("%s rejected: %v", raw, err)
			}
		}
		if err := schemaMatch(schema, decodeTestJSON(t, "3"), "value"); err == nil {
			t.Errorf("3 accepted, want enum mismatch")
		}
	})

	t.Run("jev.decode-answer-trailing-data", func(t *testing.T) {
		for _, raw := range []string{
			`{"value":1,"probability":0.5} {"value":2}`,
			`{"value":1,"probability":0.5} trailing`,
		} {
			if _, _, err := decodeAnswer([]byte(raw)); err == nil {
				t.Errorf("%q accepted, want trailing data error", raw)
			}
		}
		if _, _, err := decodeAnswer(bytes.Repeat([]byte(" "), maxAnswerBytes+1)); err == nil {
			t.Errorf("oversized answer accepted")
		}
	})
}
