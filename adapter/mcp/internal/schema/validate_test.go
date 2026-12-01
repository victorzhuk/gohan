package schema

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestValidateNumberBounds(t *testing.T) {
	bounded := json.RawMessage(`{"maximum": 9007199254740992}`)
	if err := Validate(bounded, json.RawMessage("9007199254740993")); !errors.Is(err, ErrInvalid) {
		t.Fatalf("maximum: want ErrInvalid above the bound, got %v", err)
	}
	if err := Validate(bounded, json.RawMessage("9007199254740992")); err != nil {
		t.Fatalf("maximum: want the exact bound accepted, got %v", err)
	}
}

func TestValidateConstExact(t *testing.T) {
	schema := json.RawMessage(`{"const": 9007199254740993}`)
	if err := Validate(schema, json.RawMessage("9007199254740993")); err != nil {
		t.Fatalf("const: want the exact value accepted, got %v", err)
	}
	for _, data := range []string{"9007199254740992", "9007199254740994"} {
		if err := Validate(schema, json.RawMessage(data)); !errors.Is(err, ErrInvalid) {
			t.Fatalf("const %s: want ErrInvalid, got %v", data, err)
		}
	}
}

func TestValidateInvalidSchema(t *testing.T) {
	if err := Validate(json.RawMessage(`{"const": 1e999999}`), json.RawMessage("1")); err == nil {
		t.Fatal("want a malformed schema rejected")
	}
}

func TestValidateNumericRepresentations(t *testing.T) {
	cases := []struct {
		name    string
		schema  string
		data    string
		wantErr bool
	}{
		{"const float spelling", `{"const": 1.0}`, `1`, false},
		{"const same spelling", `{"const": 1.0}`, `1.0`, false},
		{"const exponent spelling", `{"const": 1.0}`, `1e0`, false},
		{"const different value", `{"const": 1.0}`, `1.5`, true},
		{"const integer spelling", `{"const": 1}`, `1.0`, false},
		{"const exponent value", `{"const": 1e2}`, `100`, false},
		{"enum across spellings", `{"enum": [1, 2.5]}`, `1.0`, false},
		{"enum trailing zero", `{"enum": [1, 2.5]}`, `2.50`, false},
		{"enum missing value", `{"enum": [1, 2.5]}`, `3`, true},
		{"array items across spellings", `{"type": "array", "items": {"const": 1.0}}`, `[1, 1.0]`, false},
		{"uint64 boundary", `{"const": 18446744073709551615}`, `18446744073709551616`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(json.RawMessage(tc.schema), json.RawMessage(tc.data))
			if tc.wantErr && !errors.Is(err, ErrInvalid) {
				t.Fatalf("Validate(%s) err = %v, want ErrInvalid", tc.data, err)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("Validate(%s) err = %v, want nil", tc.data, err)
			}
		})
	}
}

func TestValidateDecode(t *testing.T) {
	cases := []struct {
		name    string
		schema  string
		data    string
		wantErr bool
	}{
		{"nested exact integer", `{"type":"object","properties":{"n":{"type":"integer","maximum":9007199254740992}}}`, `{"n": 9007199254740993}`, true},
		{"nested const matches", `{"type":"object","properties":{"n":{"const": 9007199254740993}}}`, `{"n": 9007199254740993}`, false},
		{"nested const differs", `{"type":"object","properties":{"n":{"const": 9007199254740993}}}`, `{"n": 9007199254740992}`, true},
		{"const decimal matches", `{"const": 0.1}`, `0.1`, false},
		{"const decimal differs", `{"const": 0.1}`, `0.2`, true},
		{"const exponent spelling matches", `{"const": 0.1}`, `1e-1`, false},
		{"enum decimal matches", `{"enum": [1, 0.1]}`, `0.1`, false},
		{"nested enum matches", `{"type":"object","properties":{"n":{"enum":[9007199254740993,1]}}}`, `{"n": 9007199254740993}`, false},
		{"nested enum differs", `{"type":"object","properties":{"n":{"enum":[9007199254740993,1]}}}`, `{"n": 9007199254740992}`, true},
		{"wrong type", `{"type":"integer"}`, `"5"`, true},
		{"trailing value", `{"type":"integer"}`, `5 5`, true},
		{"trailing close bracket", `{"type":"integer"}`, `5 ]`, true},
		{"trailing close brace", `{"type":"integer"}`, `5 }`, true},
		{"trailing after object", `{"type":"object"}`, `{"n": 1} {}`, true},
		{"malformed", `{"type":"integer"}`, `5,`, true},
		{"out of range refused", `{"type":"integer"}`, `1e9999999`, true},
		{"out of range not a string", `{"type":"string"}`, `1e9999999`, true},
		{"decimal const matches", `{"const": 1.5}`, `1.5`, false},
		{"decimal const differs", `{"const": 1.5}`, `1.6`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := Validate(json.RawMessage(tc.schema), json.RawMessage(tc.data))
			if tc.wantErr && !errors.Is(err, ErrInvalid) {
				t.Fatalf("want ErrInvalid, got %v", err)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("want accepted, got %v", err)
			}
		})
	}
}
