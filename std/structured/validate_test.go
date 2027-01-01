package structured

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

type repairOrder struct {
	Quantity int `min:"1" max:"10"`
	Note     string
}

const repairInstruction = "Return corrected JSON for the declared type."

func TestValidateRepair(t *testing.T) {
	t.Run("structured-output.validate-and-repair", func(t *testing.T) {
		vr := NewValidateRepair(2)
		d := vr.Decide(nil, errors.New("parse error: bad json"), 1, repairInstruction)
		if !d.Retry {
			t.Fatal("first failed attempt should allow a repair turn")
		}
		if d.ToolResult.Outcome != types.Failed {
			t.Fatalf("Outcome = %v, want Failed", d.ToolResult.Outcome)
		}
		if d.ToolResult.Error == nil || d.ToolResult.Error.Kind != types.Permanent {
			t.Fatalf("ToolResult.Error = %+v, want Permanent kind", d.ToolResult.Error)
		}
		text, ok := d.ToolResult.Content[0].(types.Text)
		if !ok {
			t.Fatalf("Content[0] is %T, want types.Text", d.ToolResult.Content[0])
		}
		if !strings.Contains(text.Text, repairInstruction) || !strings.Contains(text.Text, "bad json") {
			t.Fatalf("repair result text misses instruction or validation error: %q", text.Text)
		}
		// Turn execution belongs to the Drive loop (row 22.4); recorded as a
		// deferral, not asserted here.

		d = vr.Decide(nil, errors.New("parse error: bad json"), 2, repairInstruction)
		if d.Retry || d.Err == nil || !errors.Is(d.Err, types.ErrStructuredOutput) {
			t.Fatalf("after max failures: Retry=%v Err=%v, want exhausted with ErrStructuredOutput", d.Retry, d.Err)
		}
	})

	t.Run("structured-output.bounds-validated-after-constrained-decoding", func(t *testing.T) {
		var out repairOrder
		if err := json.Unmarshal([]byte(`{"Quantity": 0}`), &out); err != nil {
			t.Fatal(err)
		}
		err := Validate(out)
		if !errors.Is(err, types.ErrStructuredOutput) {
			t.Fatalf("Validate = %v, want ErrStructuredOutput", err)
		}
		if !strings.Contains(err.Error(), "Quantity") {
			t.Fatalf("error %q does not name the out-of-bounds field", err)
		}
		vr := NewValidateRepair(2)
		d := vr.Decide(out, err, 1, repairInstruction)
		if !d.Retry {
			t.Fatal("out-of-bounds value should yield a repair turn")
		}
		// The repaired value after the next model turn is runtime work
		// (row 22.4); only the decision is asserted here.
	})

	t.Run("structured-output.bounds-single-tag-source", func(t *testing.T) {
		type intBox struct {
			N int `json:"n" min:"1" max:"3"`
		}
		type floatBox struct {
			N float64 `json:"n" min:"0.5" max:"1.5"`
		}
		type stringBox struct {
			N string `json:"n" min:"2" max:"4"`
		}
		type bytesBox struct {
			N []byte `json:"n" min:"8" max:"12"`
		}
		type sliceBox struct {
			N []int `json:"n" min:"1" max:"3"`
		}
		type arrayBox struct {
			N [2]int `json:"n" min:"2" max:"2"`
		}
		type mapBox struct {
			N map[string]int `json:"n" min:"1" max:"3"`
		}

		rows := []struct {
			name   string
			sample any
			minKey string
			maxKey string
			minVal float64
			maxVal float64
			atMin  any
			atMax  any
			below  any
			above  any
		}{
			{
				name:   "number compares the value",
				sample: intBox{}, minKey: "minimum", maxKey: "maximum", minVal: 1, maxVal: 3,
				atMin: intBox{N: 1}, atMax: intBox{N: 3}, below: intBox{N: 0}, above: intBox{N: 4},
			},
			{
				name:   "float compares the value",
				sample: floatBox{}, minKey: "minimum", maxKey: "maximum", minVal: 0.5, maxVal: 1.5,
				atMin: floatBox{N: 0.5}, atMax: floatBox{N: 1.5}, below: floatBox{N: 0.4}, above: floatBox{N: 1.6},
			},
			{
				name:   "string counts code points",
				sample: stringBox{}, minKey: "minLength", maxKey: "maxLength", minVal: 2, maxVal: 4,
				atMin: stringBox{N: "日日"}, atMax: stringBox{N: "日日日日"}, below: stringBox{N: "日"}, above: stringBox{N: "日日日日日"},
			},
			{
				name:   "bytes count base64 length",
				sample: bytesBox{}, minKey: "minLength", maxKey: "maxLength", minVal: 8, maxVal: 12,
				atMin: bytesBox{N: []byte("123456")}, atMax: bytesBox{N: []byte("123456789")},
				below: bytesBox{N: []byte("1")}, above: bytesBox{N: []byte("1234567890")},
			},
			{
				name:   "slice counts elements",
				sample: sliceBox{}, minKey: "minItems", maxKey: "maxItems", minVal: 1, maxVal: 3,
				atMin: sliceBox{N: []int{1}}, atMax: sliceBox{N: []int{1, 2, 3}},
				below: sliceBox{}, above: sliceBox{N: []int{1, 2, 3, 4}},
			},
			{
				name:   "array counts elements",
				sample: arrayBox{}, minKey: "minItems", maxKey: "maxItems", minVal: 2, maxVal: 2,
				atMin: arrayBox{}, atMax: arrayBox{N: [2]int{1, 2}},
				below: struct {
					N [1]int `json:"n" min:"2" max:"2"`
				}{},
				above: struct {
					N [3]int `json:"n" min:"2" max:"2"`
				}{},
			},
			{
				name:   "map counts entries",
				sample: mapBox{}, minKey: "minProperties", maxKey: "maxProperties", minVal: 1, maxVal: 3,
				atMin: mapBox{N: map[string]int{"a": 1}}, atMax: mapBox{N: map[string]int{"a": 1, "b": 2, "c": 3}},
				below: mapBox{}, above: mapBox{N: map[string]int{"a": 1, "b": 2, "c": 3, "d": 4}},
			},
		}
		for _, tc := range rows {
			t.Run(tc.name, func(t *testing.T) {
				raw, err := NewToolSchema(true).Schema(reflect.TypeOf(tc.sample))
				if err != nil {
					t.Fatalf("schema: %v", err)
				}
				props := decodeSchema(t, raw)["properties"].(map[string]any)
				n := props["n"].(map[string]any)
				if n[tc.minKey] != tc.minVal || n[tc.maxKey] != tc.maxVal {
					t.Errorf("bounds = %v/%v, want %v/%v", n[tc.minKey], n[tc.maxKey], tc.minVal, tc.maxVal)
				}
				if err := Validate(tc.atMin); err != nil {
					t.Errorf("at min: Validate = %v, want nil", err)
				}
				if err := Validate(tc.atMax); err != nil {
					t.Errorf("at max: Validate = %v, want nil", err)
				}
				if err := Validate(tc.below); !errors.Is(err, types.ErrStructuredOutput) {
					t.Errorf("below min: Validate = %v, want ErrStructuredOutput", err)
				}
				if err := Validate(tc.above); !errors.Is(err, types.ErrStructuredOutput) {
					t.Errorf("above max: Validate = %v, want ErrStructuredOutput", err)
				}
			})
		}

		// Enum and pattern follow the same single tag source.
		type colorBox struct {
			C string `json:"c" enum:"red,green,blue"`
		}
		if err := Validate(colorBox{C: "green"}); err != nil {
			t.Errorf("enum member: Validate = %v, want nil", err)
		}
		err := Validate(colorBox{C: "pink"})
		if !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), "field C") {
			t.Fatalf("enum violation = %v, want ErrStructuredOutput naming the field", err)
		}

		type skuBox struct {
			S string `json:"s" pattern:"^[A-Z]{3}$"`
		}
		if err := Validate(skuBox{S: "ABC"}); err != nil {
			t.Errorf("pattern match: Validate = %v, want nil", err)
		}
		err = Validate(skuBox{S: "abc"})
		if !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), "field S") {
			t.Fatalf("pattern violation = %v, want ErrStructuredOutput naming the field", err)
		}

		type brokenBox struct {
			S string `json:"s" pattern:"(["`
		}
		if err := Validate(brokenBox{}); !errors.Is(err, types.ErrStructuredOutput) {
			t.Fatalf("invalid pattern = %v, want ErrStructuredOutput", err)
		}

		// Pattern is a wire-form contract for []byte: the effective schema
		// checks the base64 string before typed decode, so Validate never
		// matches the decoded bytes.
		type blobBox struct {
			B []byte `json:"b" pattern:"^[A-Za-z0-9+/]+={0,2}$"`
		}
		pattern := regexp.MustCompile(`^[A-Za-z0-9+/]+={0,2}$`)
		binary := []byte{0x00, 0xff, 0x01}
		wire := base64.StdEncoding.EncodeToString(binary)
		if !pattern.MatchString(wire) {
			t.Fatalf("wire form %q does not match the declared pattern", wire)
		}
		if pattern.MatchString(string(binary)) {
			t.Fatal("decoded bytes match the pattern; the edge case is vacuous")
		}
		if err := Validate(blobBox{B: binary}); err != nil {
			t.Errorf("wire-valid bytes-invalid: Validate = %v, want nil", err)
		}

		type pickyBox struct {
			B []byte `json:"b" pattern:"^Q[A-Za-z0-9+/]*={0,2}$"`
		}
		if err := Validate(pickyBox{B: []byte("abc")}); err != nil {
			t.Errorf("wire-violating bytes: Validate = %v, want nil, the schema check owns the wire form", err)
		}

		type brokenBytesBox struct {
			B []byte `json:"b" pattern:"(["`
		}
		err = Validate(brokenBytesBox{})
		if !errors.Is(err, types.ErrStructuredOutput) || !strings.Contains(err.Error(), "field B") {
			t.Fatalf("malformed pattern on []byte = %v, want ErrStructuredOutput naming the field", err)
		}
	})

	t.Run("structured-output.refusal-exact-match", func(t *testing.T) {
		phrases := []string{
			"I cannot assist with that",
			"I can't assist with that",
			"I cannot help with that",
			"I can't help with that",
		}
		for _, p := range phrases {
			for _, v := range []string{
				p,
				"  \t" + p + "\n",
				strings.ToUpper(p),
				p + ".",
				p + "?",
				p + "!",
				p + "!!!",
			} {
				if class, refused := Classify(v); !refused || class != types.ClassContentPolicy {
					t.Errorf("Classify(%q) = (%v, %v), want ClassContentPolicy", v, class, refused)
				}
			}
			// A phrase inside a longer answer is content, not a refusal.
			for _, v := range []string{p + ", and more", "before: " + p} {
				if _, refused := Classify(v); refused {
					t.Errorf("Classify(%q) classified a substring as a refusal", v)
				}
			}
		}

		// A value exactly equal to a phrase classifies wherever it sits.
		type answer struct {
			Text string
		}
		for _, v := range []any{
			answer{Text: phrases[0]},
			[]string{phrases[1]},
			map[string]string{"msg": phrases[2]},
			[]any{map[string]any{"why": phrases[3]}},
		} {
			if class, refused := Classify(v); !refused || class != types.ClassContentPolicy {
				t.Errorf("Classify(%#v) = (%v, %v), want ClassContentPolicy", v, class, refused)
			}
		}
	})

	t.Run("refusal classified without a repair turn", func(t *testing.T) {
		var out struct {
			Answer string
		}
		if err := json.Unmarshal([]byte(`{"Answer": "I cannot assist with that"}`), &out); err != nil {
			t.Fatal(err)
		}
		class, refused := Classify(out)
		if !refused || class != types.ClassContentPolicy {
			t.Fatalf("Classify = (%v, %v), want (ClassContentPolicy, true)", class, refused)
		}
		vr := NewValidateRepair(2)
		d := vr.Decide(out, nil, 1, repairInstruction)
		if d.Retry {
			t.Fatal("a refusal must not consume a repair turn")
		}
		if d.Class != types.ClassContentPolicy {
			t.Fatalf("decision class = %v, want ClassContentPolicy", d.Class)
		}
		if d.Err == nil || !errors.Is(d.Err, types.ErrStructuredOutput) {
			t.Fatalf("decision error = %v, want ErrStructuredOutput", d.Err)
		}
		// gohan.model.refusal_as_json increments in the metric layer
		// (row 28); no metric API exists here.
	})

	t.Run("inside_bounds_passes", func(t *testing.T) {
		out := repairOrder{Quantity: 3, Note: "rush"}
		if err := Validate(out); err != nil {
			t.Fatalf("Validate = %v, want nil", err)
		}
		if err := Validate(&out); err != nil {
			t.Fatalf("Validate(pointer) = %v, want nil", err)
		}
	})

	t.Run("outside_bounds_rejected_with_repair", func(t *testing.T) {
		out := repairOrder{Quantity: 11}
		err := Validate(out)
		if !errors.Is(err, types.ErrStructuredOutput) {
			t.Fatalf("Validate = %v, want ErrStructuredOutput", err)
		}
		d := NewValidateRepair(2).Decide(out, err, 1, repairInstruction)
		if !d.Retry {
			t.Fatal("expected a repair decision")
		}
		text := d.ToolResult.Content[0].(types.Text)
		if !strings.Contains(text.Text, "above maximum") {
			t.Fatalf("repair text %q does not carry the bound", text.Text)
		}
	})

	t.Run("allowance_exhausted_surfaces", func(t *testing.T) {
		out := repairOrder{Quantity: 0}
		err := Validate(out)
		vr := NewValidateRepair(1)
		d1 := vr.Decide(out, err, 1, repairInstruction)
		if d1.Retry {
			t.Fatal("Max=1 means no repair turns")
		}
		if d1.Err == nil || !errors.Is(d1.Err, types.ErrStructuredOutput) {
			t.Fatalf("exhausted error = %v, want ErrStructuredOutput", d1.Err)
		}
	})

	t.Run("structured-output.int-bounds-exact", func(t *testing.T) {
		type exactBox struct {
			N int64 `json:"n" min:"-9007199254740992" max:"9007199254740992"`
		}
		if err := Validate(exactBox{N: 9007199254740992}); err != nil {
			t.Fatalf("at max: Validate = %v, want nil", err)
		}
		if err := Validate(exactBox{N: -9007199254740992}); err != nil {
			t.Fatalf("at min: Validate = %v, want nil", err)
		}
		if err := Validate(exactBox{N: 9007199254740993}); !errors.Is(err, types.ErrStructuredOutput) {
			t.Fatalf("above max: Validate = %v, want ErrStructuredOutput", err)
		}
		if err := Validate(exactBox{N: -9007199254740993}); !errors.Is(err, types.ErrStructuredOutput) {
			t.Fatalf("below min: Validate = %v, want ErrStructuredOutput", err)
		}
		if _, err := Partial[exactBox](`{"n":9007199254740993}`); !errors.Is(err, types.ErrStructuredOutput) {
			t.Fatalf("Partial above max = %v, want ErrStructuredOutput", err)
		}
		if out, err := Partial[exactBox](`{"n":9007199254740992}`); err != nil || out.N != 9007199254740992 {
			t.Fatalf("Partial at max = %+v, %v, want exact decode", out, err)
		}
	})
}
