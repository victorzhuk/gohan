package structured

import (
	"errors"
	"math"
	"reflect"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

type strictNested struct {
	Code string `json:"code"`
}

type recursiveStrict []recursiveStrict

type unsupportedStrict struct {
	Any any `json:"any"`
}

type strictRepairDoc struct {
	Total  int          `json:"total" min:"1"`
	Note   string       `json:"note,omitempty"`
	Nested strictNested `json:"nested"`
	Skip   int          `json:"-"`
}

func TestSchemaPartialStrict(t *testing.T) {
	t.Run("required fields present", func(t *testing.T) {
		for _, tc := range []struct{ name, doc, want string }{
			{"missing top-level", `{"total":2}`, "missing required key"},
			{"missing nested", `{"total":2,"nested":{}}`, "$.nested.code: missing required key"},
		} {
			_, err := Partial[strictRepairDoc](tc.doc)
			if !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: Partial = %v, want %q", tc.name, err, tc.want)
			}
		}
		got, err := Partial[strictRepairDoc](`{"total":2,"nested":{"code":"A"}}`)
		if err != nil {
			t.Fatalf("Partial valid: %v", err)
		}
		if got.Total != 2 || got.Nested.Code != "A" {
			t.Fatalf("result = %+v, want total 2 and nested code A", got)
		}
	})

	t.Run("undeclared keys rejected", func(t *testing.T) {
		for _, tc := range []struct{ name, doc, want string }{
			{"top-level", `{"total":2,"nested":{"code":"A"},"extra":1}`, "$.extra: undeclared key"},
			{"nested", `{"total":2,"nested":{"code":"A","x":1}}`, "$.nested.x: undeclared key"},
		} {
			_, err := Partial[strictRepairDoc](tc.doc)
			if !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: Partial = %v, want %q", tc.name, err, tc.want)
			}
		}
	})

	t.Run("invalid json rejected", func(t *testing.T) {
		if _, err := Partial[strictRepairDoc](`{"total":`); !errors.Is(err, types.ErrStructuredOutput) {
			t.Fatalf("Partial = %v, want ErrStructuredOutput", err)
		}
	})
}

func TestPartialShapeRepair(t *testing.T) {
	t.Run("nonnullable struct rejects null", func(t *testing.T) {
		if _, err := Partial[strictRepairDoc](`null`); !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), "unexpected null") {
			t.Fatalf("Partial null = %v, want ErrStructuredOutput naming null", err)
		}
		got, err := Partial[*strictRepairDoc](`null`)
		if err != nil || got != nil {
			t.Fatalf("Partial pointer null = %v, %v, want nil pointer and no error", got, err)
		}
	})

	t.Run("nested struct rejects null unless nullable", func(t *testing.T) {
		if _, err := Partial[strictRepairDoc](`{"total":2,"nested":null}`); !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), "$.nested: unexpected null") {
			t.Fatalf("nested null = %v, want $.nested null error", err)
		}
		type nullableNested struct {
			Total  int           `json:"total"`
			Nested *strictNested `json:"nested"`
		}
		got, err := Partial[nullableNested](`{"total":2,"nested":null}`)
		if err != nil {
			t.Fatalf("nullable nested null = %v", err)
		}
		if got.Nested != nil {
			t.Fatalf("nested = %+v, want nil", got.Nested)
		}
	})

	t.Run("scalar field rejects null", func(t *testing.T) {
		type scalarDoc struct {
			Total int `json:"total"`
		}
		if _, err := Partial[scalarDoc](`{"total":null}`); !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), "$.total: unexpected null") {
			t.Fatalf("scalar null = %v, want $.total null error", err)
		}
	})

	t.Run("top-level slice applies struct shape", func(t *testing.T) {
		if _, err := Partial[[]strictNested](`[{}]`); !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), "$[0].code: missing required key") {
			t.Fatalf("slice missing key = %v, want $[0].code missing", err)
		}
		if _, err := Partial[[]strictNested](`[null]`); !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), "$[0]: unexpected null") {
			t.Fatalf("slice null element = %v, want $[0] null error", err)
		}
		got, err := Partial[[]strictNested](`[{"code":"A"}]`)
		if err != nil || len(got) != 1 || got[0].Code != "A" {
			t.Fatalf("slice valid = %+v, %v", got, err)
		}
		nullable, err := Partial[[]*strictNested](`[null]`)
		if err != nil || len(nullable) != 1 || nullable[0] != nil {
			t.Fatalf("slice pointer null = %+v, %v", nullable, err)
		}
	})

	t.Run("top-level map applies struct shape", func(t *testing.T) {
		if _, err := Partial[map[string]strictNested](`{"a":{}}`); !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), "$.a.code: missing required key") {
			t.Fatalf("map missing key = %v, want $.a.code missing", err)
		}
		if _, err := Partial[map[string]strictNested](`{"a":null}`); !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), "$.a: unexpected null") {
			t.Fatalf("map null value = %v, want $.a null error", err)
		}
		got, err := Partial[map[string]strictNested](`{"a":{"code":"A"}}`)
		if err != nil || got["a"].Code != "A" {
			t.Fatalf("map valid = %+v, %v", got, err)
		}
		nullable, err := Partial[map[string]*strictNested](`{"a":null}`)
		if err != nil || len(nullable) != 1 || nullable["a"] != nil {
			t.Fatalf("map pointer null = %+v, %v", nullable, err)
		}
	})

	t.Run("pointer element applies struct shape", func(t *testing.T) {
		if _, err := Partial[[]*strictNested](`[{}]`); !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), "$[0].code: missing required key") {
			t.Fatalf("slice pointer missing key = %v, want $[0].code missing", err)
		}
		if _, err := Partial[map[string]*strictNested](`{"a":{}}`); !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), "$.a.code: missing required key") {
			t.Fatalf("map pointer missing key = %v, want $.a.code missing", err)
		}
		if _, err := Partial[[]*strictNested](`[{"code":"A","x":1}]`); !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), "$[0].x: undeclared key") {
			t.Fatalf("slice pointer undeclared key = %v, want $[0].x undeclared", err)
		}
		got, err := Partial[[]*strictNested](`[null,{"code":"A"}]`)
		if err != nil || len(got) != 2 || got[0] != nil || got[1] == nil || got[1].Code != "A" {
			t.Fatalf("slice pointer mixed null = %+v, %v", got, err)
		}
		mapped, err := Partial[map[string]*strictNested](`{"a":null,"b":{"code":"B"}}`)
		if err != nil || len(mapped) != 2 || mapped["a"] != nil || mapped["b"] == nil || mapped["b"].Code != "B" {
			t.Fatalf("map pointer mixed null = %+v, %v", mapped, err)
		}
	})

	t.Run("recursive collection rejects over-depth shape", func(t *testing.T) {
		if _, err := Partial[recursiveStrict](`[]`); !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), "nesting depth") {
			t.Fatalf("Partial recursive collection = %v, want ErrStructuredOutput naming nesting depth", err)
		}
	})

	t.Run("strict root struct rejects unsupported shape", func(t *testing.T) {
		if _, err := Partial[unsupportedStrict](`{}`); !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), "unsupported") {
			t.Fatalf("Partial unsupported struct = %v, want ErrStructuredOutput naming unsupported shape", err)
		}
	})

	t.Run("scalar root stays lax", func(t *testing.T) {
		if _, err := Partial[string](`"ok"`); err != nil {
			t.Fatalf("Partial scalar root = %v, want nil", err)
		}
	})
}

func TestPartialViewRepair(t *testing.T) {
	t.Run("braces inside strings do not change depth", func(t *testing.T) {
		view, err := PartialView(`{"a": "}{ [`)
		if err != nil {
			t.Fatalf("PartialView: %v", err)
		}
		if got, _ := view["a"].(string); got != "}{ [" {
			t.Fatalf("a = %q, want the braces inside the string kept", got)
		}
	})

	t.Run("trailing whitespace inside open string preserved", func(t *testing.T) {
		view, err := PartialView(`{"a": "hello `)
		if err != nil {
			t.Fatalf("PartialView: %v", err)
		}
		if got, _ := view["a"].(string); got != "hello " {
			t.Fatalf("a = %q, want the trailing space kept", got)
		}
	})

	t.Run("complete string with braces parses", func(t *testing.T) {
		view, err := PartialView(`{"a": "}{"}`)
		if err != nil {
			t.Fatalf("PartialView: %v", err)
		}
		if got, _ := view["a"].(string); got != "}{" {
			t.Fatalf("a = %q, want the string kept", got)
		}
	})

	t.Run("mismatched closer rejected", func(t *testing.T) {
		if _, err := PartialView(`}`); !errors.Is(err, types.ErrStructuredOutput) {
			t.Fatalf("PartialView = %v, want ErrStructuredOutput", err)
		}
	})
}

func TestValidateRepairRules(t *testing.T) {
	t.Run("nil pointer and interface fields pass", func(t *testing.T) {
		type nilable struct {
			Min *int `json:"min" min:"5"`
			Any any  `json:"any" min:"5"`
		}
		if err := Validate(nilable{}); err != nil {
			t.Fatalf("Validate nil fields = %v, want nil", err)
		}
		low := 1
		if err := Validate(nilable{Min: &low}); !errors.Is(err, types.ErrStructuredOutput) {
			t.Fatalf("Validate non-nil pointer = %v, want ErrStructuredOutput", err)
		}
		if err := Validate(nilable{Any: 1}); !errors.Is(err, types.ErrStructuredOutput) {
			t.Fatalf("Validate non-nil interface = %v, want ErrStructuredOutput", err)
		}
		skipped := reflect.StructOf([]reflect.StructField{{
			Name: "Skip",
			Type: reflect.TypeFor[int](),
			Tag:  reflect.StructTag(`json:"-,omitempty" min:"5"`),
		}})
		if err := Validate(reflect.New(skipped).Elem().Interface()); err != nil {
			t.Fatalf("Validate json-dash field = %v, want nil", err)
		}
	})

	t.Run("float enums formatted with bit size", func(t *testing.T) {
		type enumed struct {
			F64 float64 `json:"f64" enum:"0.25,0.5,1.5"`
			F32 float32 `json:"f32" enum:"0.1"`
		}
		if err := Validate(enumed{F64: 1.5, F32: 0.1}); err != nil {
			t.Fatalf("Validate enum members = %v, want nil", err)
		}
		if err := Validate(enumed{F64: 0.75, F32: 0.1}); !errors.Is(err, types.ErrStructuredOutput) {
			t.Fatalf("Validate non-member = %v, want ErrStructuredOutput", err)
		}
	})
}

func TestRetryOutputTokensRepair(t *testing.T) {
	if got := RetryOutputTokens(0); got != baseToolOutputTokens*2 {
		t.Errorf("RetryOutputTokens(0) = %d, want %d", got, baseToolOutputTokens*2)
	}
	if got := RetryOutputTokens(-4); got != baseToolOutputTokens*2 {
		t.Errorf("RetryOutputTokens(-4) = %d, want %d", got, baseToolOutputTokens*2)
	}
	if got := RetryOutputTokens(100); got != 200 {
		t.Errorf("RetryOutputTokens(100) = %d, want 200", got)
	}
	if got := RetryOutputTokens(math.MaxInt); got != math.MaxInt {
		t.Errorf("RetryOutputTokens(MaxInt) = %d, want saturation", got)
	}
	if got := RetryOutputTokens(math.MaxInt/2 + 1); got != math.MaxInt {
		t.Errorf("RetryOutputTokens(MaxInt/2+1) = %d, want saturation", got)
	}
}
