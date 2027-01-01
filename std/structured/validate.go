package structured

import (
	"encoding/base64"
	"fmt"
	"math/big"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/victorzhuk/gohan/core/types"
)

// ValidateRepair is the structured-output strategy: validate the model's
// output against the declared type and its bounds, and allow at most Max
// repair turns before ErrStructuredOutput is returned.
type ValidateRepair struct {
	Max int
}

// NewValidateRepair freezes the strategy value the caller passes into Build.
func NewValidateRepair(max int) ValidateRepair {
	return ValidateRepair{Max: max}
}

// Validate checks the rules declared with the `min`, `max`, `enum` and
// `pattern` struct tags after decoding, because a constrained provider's
// own schema enforcement cannot be trusted to have applied them. `pattern`
// applies to string values; a []byte field is pattern-checked on its base64
// wire form by the effective schema before decode. Bounds are
// inclusive: numbers compare the value, strings compare code points, []byte
// compares its base64 length, slices and arrays compare element count, maps
// compare entry count. A value outside a declared rule fails with
// ErrStructuredOutput and never reaches business code.
func Validate[Out any](out Out) error {
	v := reflect.ValueOf(out)
	if err := validateBounds(value(v), ""); err != nil {
		return fmt.Errorf("validate structured output: %w: %s", types.ErrStructuredOutput, err)
	}
	return nil
}

// refusalPhrases is the frozen refusal-as-JSON phrase set: a string equal
// to one of these after trimming, case-folding and dropping one trailing
// punctuation run classifies the call ClassContentPolicy.
var refusalPhrases = []string{
	"i cannot assist with that",
	"i can't assist with that",
	"i cannot help with that",
	"i can't help with that",
}

// Classify reports whether out carries a refusal phrased as schema-valid
// JSON: a reachable string exactly equal to a frozen phrase, ignoring
// surrounding whitespace, letter case and trailing punctuation. A string
// that merely contains a phrase does not classify. The metric
// gohan.model.refusal_as_json is recorded by the caller; this package
// exposes no metric API.
func Classify(out any) (types.ErrorClass, bool) {
	if findRefusal(reflect.ValueOf(out)) {
		return types.ClassContentPolicy, true
	}
	return 0, false
}

func findRefusal(v reflect.Value) bool {
	switch v.Kind() {
	case reflect.Pointer, reflect.Interface:
		if v.IsNil() {
			return false
		}
		return findRefusal(v.Elem())
	case reflect.String:
		return isRefusalPhrase(v.String())
	case reflect.Struct:
		for i := range v.NumField() {
			if findRefusal(v.Field(i)) {
				return true
			}
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			if findRefusal(v.MapIndex(k)) {
				return true
			}
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			if findRefusal(v.Index(i)) {
				return true
			}
		}
	}
	return false
}

func isRefusalPhrase(s string) bool {
	s = strings.TrimRight(strings.ToLower(strings.TrimSpace(s)), ".!?")
	for _, p := range refusalPhrases {
		if s == p {
			return true
		}
	}
	return false
}

func value(v reflect.Value) reflect.Value {
	for v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		if v.IsNil() {
			return v
		}
		v = v.Elem()
	}
	return v
}

func jsonTagName(f reflect.StructField) string {
	name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	return name
}

func validateBounds(v reflect.Value, path string) error {
	v = value(v)
	if v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		return nil
	}
	switch v.Kind() {
	case reflect.Invalid:
		return nil
	case reflect.Struct:
		t := v.Type()
		for i := range t.NumField() {
			f := t.Field(i)
			if !f.IsExported() || jsonTagName(f) == "-" {
				continue
			}
			fp := f.Name
			if path != "" {
				fp = path + "." + f.Name
			}
			if err := checkFieldBounds(v.Field(i), f, fp); err != nil {
				return err
			}
		}
	case reflect.Slice, reflect.Array:
		for i := range v.Len() {
			if err := validateBounds(v.Index(i), fmt.Sprintf("%s[%d]", path, i)); err != nil {
				return err
			}
		}
	case reflect.Map:
		for _, k := range v.MapKeys() {
			if err := validateBounds(v.MapIndex(k), path+"."+fmt.Sprint(k.Interface())); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkFieldBounds(v reflect.Value, f reflect.StructField, path string) error {
	v = value(v)
	if v.Kind() == reflect.Invalid || v.Kind() == reflect.Pointer || v.Kind() == reflect.Interface {
		return nil
	}
	if raw, ok := f.Tag.Lookup("min"); ok {
		if err := checkBound(v, path, "min", raw, true); err != nil {
			return err
		}
	}
	if raw, ok := f.Tag.Lookup("max"); ok {
		if err := checkBound(v, path, "max", raw, false); err != nil {
			return err
		}
	}
	if raw := f.Tag.Get("enum"); raw != "" {
		if err := checkEnum(v, path, raw); err != nil {
			return err
		}
	}
	if raw := f.Tag.Get("pattern"); raw != "" {
		if err := checkPattern(v, path, raw); err != nil {
			return err
		}
	}
	return validateBounds(v, path)
}

// checkBound compares the quantity the min and max tags bound — the value
// for numbers, the length for strings and []byte, the element or entry
// count for collections — with the inclusive limit.
func checkBound(v reflect.Value, path, tag, raw string, below bool) error {
	if v.Kind() == reflect.Float32 || v.Kind() == reflect.Float64 {
		b, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return fmt.Errorf("field %s: malformed %s tag %q", path, tag, raw)
		}
		n := v.Float()
		if below && n < b {
			return fmt.Errorf("field %s: value %v below minimum %v", path, n, b)
		}
		if !below && n > b {
			return fmt.Errorf("field %s: value %v above maximum %v", path, n, b)
		}
		return nil
	}
	b, ok := new(big.Rat).SetString(raw)
	if !ok {
		return fmt.Errorf("field %s: malformed %s tag %q", path, tag, raw)
	}
	n, ok := boundQuantity(v)
	if !ok {
		return fmt.Errorf("field %s: %s tag on non-numeric field", path, tag)
	}
	cmp := n.Cmp(b)
	if below && cmp < 0 {
		return fmt.Errorf("field %s: value %s below minimum %s", path, n.RatString(), raw)
	}
	if !below && cmp > 0 {
		return fmt.Errorf("field %s: value %s above maximum %s", path, n.RatString(), raw)
	}
	return nil
}

// boundQuantity measures the quantity the min and max tags bound as an exact
// rational: integer values never round through float64. The value itself for
// integers, code points for strings, base64 length for []byte (the wire form
// encoding/json decodes), element count for slices and arrays, entry count for
// maps.
func boundQuantity(v reflect.Value) (*big.Rat, bool) {
	switch v.Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return new(big.Rat).SetInt64(v.Int()), true
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return new(big.Rat).SetInt(new(big.Int).SetUint64(v.Uint())), true
	case reflect.String:
		return new(big.Rat).SetInt64(int64(utf8.RuneCountInString(v.String()))), true
	case reflect.Slice:
		if v.Type().Elem().Kind() == reflect.Uint8 {
			return new(big.Rat).SetInt64(int64(base64.StdEncoding.EncodedLen(v.Len()))), true
		}
		return new(big.Rat).SetInt64(int64(v.Len())), true
	case reflect.Array:
		return new(big.Rat).SetInt64(int64(v.Len())), true
	case reflect.Map:
		return new(big.Rat).SetInt64(int64(v.Len())), true
	}
	return nil, false
}

func checkEnum(v reflect.Value, path, tag string) error {
	var s string
	switch v.Kind() {
	case reflect.Float32:
		s = strconv.FormatFloat(v.Float(), 'g', -1, 32)
	case reflect.Float64:
		s = strconv.FormatFloat(v.Float(), 'g', -1, 64)
	default:
		s = fmt.Sprint(v.Interface())
	}
	for _, want := range strings.Split(tag, ",") {
		if s == want {
			return nil
		}
	}
	return fmt.Errorf("field %s: value %s not in enum %q", path, s, tag)
}

// checkPattern compiles the tag once and matches string values. A []byte
// field never matches here: the pattern holds on its base64 wire form,
// which the effective schema checks before typed decode, and the decoded
// bytes carry no textual contract.
func checkPattern(v reflect.Value, path, tag string) error {
	re, err := regexp.Compile(tag)
	if err != nil {
		return fmt.Errorf("field %s: malformed pattern tag %q", path, tag)
	}
	if v.Kind() == reflect.String && !re.MatchString(v.String()) {
		return fmt.Errorf("field %s: value %q does not match pattern %q", path, v.String(), tag)
	}
	return nil
}
