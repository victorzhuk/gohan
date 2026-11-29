package flowdef

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	model "github.com/victorzhuk/gohan/core/flowdef"
	"pgregory.net/rapid"
)

var jsonNumberRe = regexp.MustCompile(`^-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?$`)

var flowRunes = flowAlphabet()

func flowAlphabet() []rune {
	runes := make([]rune, 0, 0x7E-0x20+1+8)
	for r := rune(0x20); r <= 0x7E; r++ {
		runes = append(runes, r)
	}
	return append(runes, []rune("éüñ日本語🙂Ωж")...)
}

func flowStringGen() *rapid.Generator[string] {
	return rapid.StringOfN(rapid.RuneFrom(flowRunes), 0, 16, 64)
}

func nonEmptyStringGen() *rapid.Generator[string] {
	return rapid.StringOfN(rapid.RuneFrom(flowRunes), 1, 16, 64)
}

// docKeyGen stays inside the YAML mapping grammar: keys render unquoted and
// must match [A-Za-z0-9_.-] without a leading dash.
func docKeyGen() *rapid.Generator[string] {
	first := rapid.RuneFrom([]rune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ_"))
	rest := rapid.RuneFrom([]rune("abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_"))
	return rapid.Custom(func(t *rapid.T) string {
		s := string(first.Draw(t, "first"))
		for i, n := 0, rapid.IntRange(0, 8).Draw(t, "n"); i < n; i++ {
			s += string(rest.Draw(t, "rest"))
		}
		return s
	})
}

// docFloatGen replaces a drawn negative zero with zero: -0 would decode as
// an integer on the YAML path and as json.Number on the JSON path.
var docFloatGen = rapid.Custom(func(t *rapid.T) float64 {
	f := rapid.Float64Range(-1e6, 1e6).Draw(t, "float")
	if f == 0 {
		return 0
	}
	return f
}).AsAny()

var docScalarGen = rapid.OneOf(
	flowStringGen().AsAny(),
	rapid.Int64Range(-1<<40, 1<<40).AsAny(),
	docFloatGen,
	rapid.Bool().AsAny(),
)

func docRawGen() *rapid.Generator[json.RawMessage] {
	return rapid.Custom(func(t *rapid.T) json.RawMessage {
		if rapid.Bool().Draw(t, "absent") {
			return nil
		}
		v := rapid.OneOf(
			flowStringGen().AsAny(),
			rapid.Int64Range(-1<<40, 1<<40).AsAny(),
			rapid.Bool().AsAny(),
			rapid.SliceOfN(docScalarGen, 1, 3).AsAny(),
			rapid.MapOfN(docKeyGen(), docScalarGen, 1, 3).AsAny(),
		).Draw(t, "doc")
		data, err := json.Marshal(v)
		if err != nil {
			panic("docRawGen: " + err.Error())
		}
		return data
	})
}

func schemaGen() *rapid.Generator[model.Schema] {
	return rapid.Custom(func(t *rapid.T) model.Schema {
		return model.Schema{
			Name: flowStringGen().Draw(t, "name"),
			Doc:  docRawGen().Draw(t, "doc"),
		}
	})
}

func stepListGen(depth int) *rapid.Generator[[]model.Step] {
	if depth == 0 {
		return rapid.Just[[]model.Step](nil)
	}
	return rapid.Custom(func(t *rapid.T) []model.Step {
		if rapid.Bool().Draw(t, "present") {
			return nil
		}
		return rapid.SliceOfN(stepGen(depth-1), 1, 3).Draw(t, "steps")
	})
}

var stepKinds = []model.StepKind{
	model.StepCall,
	model.StepDo,
	model.StepFor,
	model.StepFork,
	model.StepSwitch,
	model.StepTry,
	model.StepWait,
	model.StepListen,
	model.StepSet,
	model.StepRaise,
}

func caseGen(depth int) *rapid.Generator[model.Case] {
	return rapid.Custom(func(t *rapid.T) model.Case {
		return model.Case{
			Match: flowStringGen().Draw(t, "match"),
			Body:  stepListGen(depth).Draw(t, "body"),
		}
	})
}

func switchGen(depth int) *rapid.Generator[*model.SwitchStep] {
	return rapid.Custom(func(t *rapid.T) *model.SwitchStep {
		sw := &model.SwitchStep{}
		if rapid.Bool().Draw(t, "byExpr") {
			sw.Expr = nonEmptyStringGen().Draw(t, "expr")
		} else {
			sw.Classify = &model.ClassifyStep{
				Profile: nonEmptyStringGen().Draw(t, "profile"),
				Labels:  rapid.SliceOfN(flowStringGen(), 1, 3).Draw(t, "labels"),
			}
		}
		if rapid.Bool().Draw(t, "withCases") {
			sw.Cases = rapid.SliceOfN(caseGen(depth), 1, 3).Draw(t, "cases")
		}
		return sw
	})
}

func stepGen(depth int) *rapid.Generator[model.Step] {
	return rapid.Custom(func(t *rapid.T) model.Step {
		s := model.Step{
			ID:     nonEmptyStringGen().Draw(t, "id"),
			Kind:   rapid.SampledFrom(stepKinds).Draw(t, "kind"),
			Input:  flowStringGen().Draw(t, "input"),
			Output: flowStringGen().Draw(t, "output"),
		}
		switch s.Kind {
		case model.StepCall:
			s.Call = &model.CallStep{
				Kind:     rapid.SampledFrom([]model.CallKind{model.CallFlow, model.CallTool, model.CallModel}).Draw(t, "callKind"),
				Name:     nonEmptyStringGen().Draw(t, "callName"),
				In:       schemaGen().Draw(t, "in"),
				Out:      schemaGen().Draw(t, "out"),
				Approval: rapid.Bool().Draw(t, "approval"),
			}
		case model.StepDo:
			s.Do = stepListGen(depth).Draw(t, "do")
		case model.StepFor:
			s.For = &model.ForStep{
				Max:  rapid.IntRange(0, 1000000).Draw(t, "max"),
				Body: stepListGen(depth).Draw(t, "body"),
			}
		case model.StepFork:
			s.Fork = &model.ForkStep{
				Parallelism: rapid.IntRange(0, 64).Draw(t, "parallelism"),
				OnError: rapid.SampledFrom([]model.OnError{
					model.OnError(""),
					model.FailFast,
					model.Collect,
				}).Draw(t, "onError"),
				Body: stepListGen(depth).Draw(t, "body"),
			}
		case model.StepSwitch:
			s.Switch = switchGen(depth).Draw(t, "switch")
		case model.StepTry:
			s.Try = &model.TryStep{
				Body:  stepListGen(depth).Draw(t, "body"),
				Catch: stepListGen(depth).Draw(t, "catch"),
			}
		case model.StepWait:
			s.Wait = &model.WaitStep{Duration: time.Duration(rapid.Int64Range(0, 1e12).Draw(t, "duration"))}
		case model.StepListen:
			s.Listen = &model.ListenStep{
				Event: flowStringGen().Draw(t, "event"),
				Key:   flowStringGen().Draw(t, "key"),
			}
		case model.StepSet:
			s.Set = &model.SetStep{Expr: flowStringGen().Draw(t, "expr")}
		case model.StepRaise:
			s.Raise = &model.RaiseStep{Message: flowStringGen().Draw(t, "message")}
		}
		return s
	})
}

func definitionGen() *rapid.Generator[model.Definition] {
	return rapid.Custom(func(t *rapid.T) model.Definition {
		return model.Definition{
			Name:    flowStringGen().Draw(t, "name"),
			Version: flowStringGen().Draw(t, "version"),
			Steps:   rapid.SliceOfN(stepGen(3), 1, 4).Draw(t, "steps"),
		}
	})
}

func treeOf(t *rapid.T, data []byte) any {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		t.Fatalf("decode canonical json: %v", err)
	}
	return v
}

func renderYAML(v any) (string, error) {
	root, ok := v.(map[string]any)
	if !ok {
		return "", errors.New("root is not a mapping")
	}
	lines, err := renderMapping(root, 0)
	if err != nil {
		return "", err
	}
	return strings.Join(lines, "\n") + "\n", nil
}

func renderMapping(m map[string]any, indent int) ([]string, error) {
	pad := strings.Repeat(" ", indent)
	var lines []string
	for _, k := range slices.Sorted(maps.Keys(m)) {
		switch val := m[k].(type) {
		case map[string]any:
			lines = append(lines, pad+k+":")
			sub, err := renderMapping(val, indent+2)
			if err != nil {
				return nil, err
			}
			lines = append(lines, sub...)
		case []any:
			lines = append(lines, pad+k+":")
			sub, err := renderSequence(val, indent+2)
			if err != nil {
				return nil, err
			}
			lines = append(lines, sub...)
		default:
			text, isNil, err := renderScalar(val)
			if err != nil {
				return nil, err
			}
			if isNil {
				lines = append(lines, pad+k+":")
				continue
			}
			lines = append(lines, pad+k+": "+text)
		}
	}
	return lines, nil
}

func renderSequence(seq []any, indent int) ([]string, error) {
	pad := strings.Repeat(" ", indent)
	var lines []string
	for _, item := range seq {
		switch it := item.(type) {
		case map[string]any:
			if len(it) == 0 {
				return nil, errors.New("unsupported sequence item")
			}
			sub, err := renderMapping(it, indent+2)
			if err != nil {
				return nil, err
			}
			lines = append(lines, pad+"- "+strings.TrimLeft(sub[0], " "))
			lines = append(lines, sub[1:]...)
		default:
			text, isNil, err := renderScalar(it)
			if err != nil {
				return nil, err
			}
			if isNil {
				return nil, errors.New("unsupported sequence item")
			}
			lines = append(lines, pad+"- "+text)
		}
	}
	return lines, nil
}

func renderScalar(v any) (text string, isNil bool, err error) {
	switch t := v.(type) {
	case nil:
		return "", true, nil
	case string:
		return strconv.Quote(t), false, nil
	case bool:
		return strconv.FormatBool(t), false, nil
	case json.Number:
		if !jsonNumberRe.MatchString(string(t)) {
			panic("renderScalar: " + string(t) + " is not a JSON number")
		}
		return string(t), false, nil
	default:
		return "", false, fmt.Errorf("unsupported value of type %T", v)
	}
}

func TestFrontendParseArbitraryInputProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		src := rapid.SliceOfN(rapid.Uint8(), 0, 4096).Draw(t, "src")
		def, err := New().Parse(src)
		if err != nil && !reflect.DeepEqual(def, model.Definition{}) {
			t.Fatalf("failed Parse returned a non-zero definition: %#v", def)
		}
	})
}

func TestFrontendJSONAndYAMLAgreeProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		def := definitionGen().Draw(t, "def")
		jsonBytes, err := json.Marshal(def)
		if err != nil {
			t.Fatalf("marshal definition: %v", err)
		}
		yamlText, err := renderYAML(treeOf(t, jsonBytes))
		if err != nil {
			t.Fatalf("render %s: %v", jsonBytes, err)
		}
		fromJSON, err := New().Parse(jsonBytes)
		if err != nil {
			t.Fatalf("json parse: %v", err)
		}
		fromYAML, err := New().Parse([]byte(yamlText))
		if err != nil {
			t.Fatalf("yaml parse of %q: %v", yamlText, err)
		}
		if !reflect.DeepEqual(fromJSON, def) {
			t.Fatalf("json round trip mismatch:\n got %#v\nwant %#v", fromJSON, def)
		}
		if !reflect.DeepEqual(fromYAML, def) {
			t.Fatalf("yaml round trip mismatch for %q:\n got %#v\nwant %#v", yamlText, fromYAML, def)
		}
	})
}

func TestFrontendLayoutInvariantProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		def := definitionGen().Draw(t, "def")
		jsonBytes, err := json.Marshal(def)
		if err != nil {
			t.Fatalf("marshal definition: %v", err)
		}
		yamlText, err := renderYAML(treeOf(t, jsonBytes))
		if err != nil {
			t.Fatalf("render: %v", err)
		}
		indent := strings.Repeat(" ", rapid.IntRange(1, 4).Draw(t, "indent"))
		var out []string
		for _, line := range strings.Split(strings.TrimSuffix(yamlText, "\n"), "\n") {
			if rapid.Bool().Draw(t, "note") {
				out = append(out, "", "# note")
			}
			out = append(out, indent+line)
		}
		got, err := New().Parse([]byte(strings.Join(out, "\n") + "\n"))
		if err != nil {
			t.Fatalf("layout parse: %v", err)
		}
		if !reflect.DeepEqual(got, def) {
			t.Fatalf("layout invariant mismatch:\n got %#v\nwant %#v", got, def)
		}
	})
}

func TestFrontendCanonicalStableProperty(t *testing.T) {
	rapid.Check(t, func(t *rapid.T) {
		def := definitionGen().Draw(t, "def")
		canon, err := model.CanonicalJSON(def)
		if err != nil {
			t.Fatalf("CanonicalJSON() error = %v", err)
		}
		again, err := New().Parse(canon)
		if err != nil {
			t.Fatalf("Parse(canonical) error = %v", err)
		}
		if !reflect.DeepEqual(again, def) {
			got, _ := json.Marshal(again)
			want, _ := json.Marshal(def)
			t.Fatalf("canonical parse mismatch:\n got %s\nwant %s", got, want)
		}
		second, err := model.CanonicalJSON(again)
		if err != nil {
			t.Fatalf("CanonicalJSON(again) error = %v", err)
		}
		if !bytes.Equal(second, canon) {
			t.Fatalf("canonical form is not a fixed point:\n%s\n%s", canon, second)
		}
	})
}
