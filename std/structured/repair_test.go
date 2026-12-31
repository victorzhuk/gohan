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
