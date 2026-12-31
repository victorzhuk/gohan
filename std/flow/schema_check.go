package flow

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/structured"
)

// schemaCheck freezes the effective schema of a recipe call: the schema
// must be representable in the provider's strict mode, and the returned
// checker rejects the original JSON before any typed decode. Bounds stay
// the typed value's concern; the checker enforces the schema's own rules.
func schemaCheck(schema json.RawMessage, provider string) (func([]byte) error, error) {
	if err := types.ValidateStrictSchema(schema); err != nil {
		return nil, &types.ModelError{Class: types.ClassPermanent, Provider: provider, Err: err}
	}
	check, err := parseSchema(schema)
	if err != nil {
		return nil, &types.ModelError{Class: types.ClassPermanent, Provider: provider, Err: err}
	}
	return check, nil
}

// parseSchema compiles a response schema once into a checker over the
// original JSON text: required and undeclared keys, the map form through
// additionalProperties, arrays through items, enums and patterns. Errors
// name the JSON path and the violated rule; the root is $, children are
// $.key, elements are $.key[0]. A schema without a type and without
// properties is lax: its checker accepts without decoding, so only the
// typed decode judges what the schema leaves unconstrained. A present
// enum accepts only its listed values; an empty one accepts nothing.
func parseSchema(schema json.RawMessage) (func([]byte) error, error) {
	var raw any
	if err := decodeJSONValue(schema, &raw); err != nil {
		return nil, fmt.Errorf("parse response schema: %w", err)
	}
	root, err := compileSchema(raw)
	if err != nil {
		return nil, err
	}
	if root.lax {
		return func([]byte) error { return nil }, nil
	}
	return func(data []byte) error {
		var doc any
		if err := decodeJSONValue(data, &doc); err != nil {
			return fmt.Errorf("$: %s", err)
		}
		return root.check(doc, "$")
	}, nil
}

// decodeJSONValue decodes one whole JSON document with numbers kept as
// json.Number, so the exact-value checks never round through float64.
// Trailing content after the top-level value is an error, matching
// json.Unmarshal's whole-document contract. The bytes left after the
// decode offset decide this, because Decoder.More reports a stray closing
// bracket or brace as an ordinary end of input.
func decodeJSONValue(data []byte, v *any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if rest := bytes.TrimLeft(data[dec.InputOffset():], " \t\n\r"); len(rest) != 0 {
		return fmt.Errorf("invalid character %q after top-level value", rest[0])
	}
	return nil
}

// laxSchema accepts every value: a schema node that declares neither a
// type nor properties constrains nothing.
var laxSchema = &schemaRule{lax: true}

// schemaRule is one compiled schema node.
type schemaRule struct {
	types            []string
	required         []string
	props            map[string]*schemaRule
	closed           bool
	extra            *schemaRule
	items            *schemaRule
	enum             []any
	pattern          *regexp.Regexp
	minimum          *numberBound
	maximum          *numberBound
	exclusiveMinimum *numberBound
	exclusiveMaximum *numberBound
	minLength        *int
	maxLength        *int
	minItems         *int
	maxItems         *int
	lax              bool
}

// numberBound carries a compiled numeric keyword value together with its
// original spelling for error messages.
type numberBound struct {
	value decimal
	text  string
}

func compileNumber(obj map[string]any, key string) (*numberBound, error) {
	raw, ok := obj[key]
	if !ok {
		return nil, nil
	}
	n, ok := raw.(json.Number)
	if !ok {
		return nil, fmt.Errorf("parse response schema: %s must be a number", key)
	}
	return &numberBound{value: parseDecimal(n), text: string(n)}, nil
}

func compileCount(obj map[string]any, key string) (*int, error) {
	raw, ok := obj[key]
	if !ok {
		return nil, nil
	}
	n, ok := raw.(json.Number)
	if !ok {
		return nil, fmt.Errorf("parse response schema: %s must be an integer", key)
	}
	v, err := strconv.Atoi(string(n))
	if err != nil {
		return nil, fmt.Errorf("parse response schema: %s must be an integer", key)
	}
	return &v, nil
}

func compileSchema(raw any) (*schemaRule, error) {
	obj, ok := raw.(map[string]any)
	if !ok {
		return laxSchema, nil
	}
	if !schemaConstrained(obj) {
		return laxSchema, nil
	}
	r := &schemaRule{}
	switch t := obj["type"].(type) {
	case string:
		r.types = []string{t}
	case []any:
		for _, v := range t {
			s, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("parse response schema: unsupported type %q", fmt.Sprint(v))
			}
			r.types = append(r.types, s)
		}
	case nil:
		if _, ok := obj["type"]; ok {
			return nil, fmt.Errorf("parse response schema: unsupported type %q", "<nil>")
		}
	default:
		return nil, fmt.Errorf("parse response schema: unsupported type %q", fmt.Sprint(t))
	}
	for _, t := range r.types {
		if !knownJSONType(t) {
			return nil, fmt.Errorf("parse response schema: unsupported type %q", t)
		}
	}
	if _, ok := obj["type"]; ok && len(r.types) == 0 {
		return nil, fmt.Errorf("parse response schema: unsupported type %q", "")
	}
	var err error
	for _, bound := range []struct {
		key string
		dst **numberBound
	}{
		{"minimum", &r.minimum},
		{"maximum", &r.maximum},
		{"exclusiveMinimum", &r.exclusiveMinimum},
		{"exclusiveMaximum", &r.exclusiveMaximum},
	} {
		if *bound.dst, err = compileNumber(obj, bound.key); err != nil {
			return nil, err
		}
	}
	for _, bound := range []struct {
		key string
		dst **int
	}{
		{"minLength", &r.minLength},
		{"maxLength", &r.maxLength},
		{"minItems", &r.minItems},
		{"maxItems", &r.maxItems},
	} {
		if *bound.dst, err = compileCount(obj, bound.key); err != nil {
			return nil, err
		}
	}
	if e, ok := obj["enum"].([]any); ok {
		r.enum = e
	}
	if p, ok := obj["pattern"].(string); ok && p != "" {
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("parse response schema: invalid pattern %q: %w", p, err)
		}
		r.pattern = re
	}
	if props, ok := obj["properties"].(map[string]any); ok {
		r.props = make(map[string]*schemaRule, len(props))
		for name, p := range props {
			child, err := compileSchema(p)
			if err != nil {
				return nil, err
			}
			r.props[name] = child
		}
	}
	if req, ok := obj["required"].([]any); ok {
		for _, v := range req {
			if s, ok := v.(string); ok {
				r.required = append(r.required, s)
			}
		}
	}
	switch ap := obj["additionalProperties"].(type) {
	case bool:
		r.closed = !ap
	case map[string]any:
		child, err := compileSchema(ap)
		if err != nil {
			return nil, err
		}
		r.extra = child
	}
	if obj["items"] != nil {
		child, err := compileSchema(obj["items"])
		if err != nil {
			return nil, err
		}
		r.items = child
	}
	return r, nil
}

// schemaConstrained reports whether a schema node declares any supported
// keyword. A node without one constrains nothing and stays lax, while a
// node that omits type but carries a keyword such as minimum still compiles
// and enforces that keyword on values of its applicable JSON type.
func schemaConstrained(obj map[string]any) bool {
	for _, key := range [...]string{
		"type", "properties", "required", "additionalProperties", "items",
		"enum", "pattern", "minimum", "maximum", "exclusiveMinimum",
		"exclusiveMaximum", "minLength", "maxLength", "minItems", "maxItems",
	} {
		if _, ok := obj[key]; ok {
			return true
		}
	}
	return false
}

// check walks one decoded JSON value against the compiled rule.
func (r *schemaRule) check(v any, path string) error {
	if r.lax {
		return nil
	}
	if !r.matchesType(v) {
		return fmt.Errorf("%s: expected %s", path, strings.Join(r.types, " or "))
	}
	if r.enum != nil && !satisfiesEnum(r.enum, v) {
		return fmt.Errorf("%s: value %v not in enum %v", path, v, r.enum)
	}
	if r.pattern != nil {
		if s, ok := v.(string); ok && !r.pattern.MatchString(s) {
			return fmt.Errorf("%s: value %q does not match pattern %q", path, s, r.pattern.String())
		}
	}
	if n, ok := v.(json.Number); ok {
		d := parseDecimal(n)
		switch {
		case r.minimum != nil && d.cmp(r.minimum.value) < 0:
			return fmt.Errorf("%s: value %v below minimum %s", path, v, r.minimum.text)
		case r.maximum != nil && d.cmp(r.maximum.value) > 0:
			return fmt.Errorf("%s: value %v above maximum %s", path, v, r.maximum.text)
		case r.exclusiveMinimum != nil && d.cmp(r.exclusiveMinimum.value) <= 0:
			return fmt.Errorf("%s: value %v not above exclusiveMinimum %s", path, v, r.exclusiveMinimum.text)
		case r.exclusiveMaximum != nil && d.cmp(r.exclusiveMaximum.value) >= 0:
			return fmt.Errorf("%s: value %v not below exclusiveMaximum %s", path, v, r.exclusiveMaximum.text)
		}
	}
	if s, ok := v.(string); ok {
		n := utf8.RuneCountInString(s)
		if r.minLength != nil && n < *r.minLength {
			return fmt.Errorf("%s: length %d below minLength %d", path, n, *r.minLength)
		}
		if r.maxLength != nil && n > *r.maxLength {
			return fmt.Errorf("%s: length %d above maxLength %d", path, n, *r.maxLength)
		}
	}
	if arr, ok := v.([]any); ok {
		if r.minItems != nil && len(arr) < *r.minItems {
			return fmt.Errorf("%s: item count %d below minItems %d", path, len(arr), *r.minItems)
		}
		if r.maxItems != nil && len(arr) > *r.maxItems {
			return fmt.Errorf("%s: item count %d above maxItems %d", path, len(arr), *r.maxItems)
		}
	}
	switch v := v.(type) {
	case map[string]any:
		for _, key := range r.required {
			if _, ok := v[key]; !ok {
				return fmt.Errorf("%s.%s: missing required key", path, key)
			}
		}
		for key, val := range v {
			if child := r.props[key]; child != nil {
				if err := child.check(val, path+"."+key); err != nil {
					return err
				}
				continue
			}
			switch {
			case r.closed:
				return fmt.Errorf("%s.%s: undeclared key", path, key)
			case r.extra != nil:
				if err := r.extra.check(val, path+"."+key); err != nil {
					return err
				}
			}
		}
	case []any:
		if r.items != nil {
			for i, el := range v {
				if err := r.items.check(el, fmt.Sprintf("%s[%d]", path, i)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func knownJSONType(t string) bool {
	switch t {
	case "object", "array", "string", "number", "integer", "boolean", "null":
		return true
	}
	return false
}

func (r *schemaRule) matchesType(v any) bool {
	if len(r.types) == 0 {
		return true
	}
	for _, t := range r.types {
		switch t {
		case "object":
			if _, ok := v.(map[string]any); ok {
				return true
			}
		case "array":
			if _, ok := v.([]any); ok {
				return true
			}
		case "string":
			if _, ok := v.(string); ok {
				return true
			}
		case "boolean":
			if _, ok := v.(bool); ok {
				return true
			}
		case "number":
			if _, ok := v.(json.Number); ok {
				return true
			}
		case "integer":
			if n, ok := v.(json.Number); ok && parseDecimal(n).integer() {
				return true
			}
		case "null":
			if v == nil {
				return true
			}
		default:
			return true
		}
	}
	return false
}

// decimal is a decoded JSON number's exact value: sign, significant digits
// without leading or trailing zeros, and the decimal-point position. The
// point is a big integer, so an untrusted exponent such as 1e999999999
// stays exact without expanding into a buffer of zeros.
type decimal struct {
	neg    bool
	digits string
	point  big.Int
}

// parseDecimal reduces one JSON number spelling to its exact value:
// 1, 1.0 and 1e0 collapse to the same decimal, while adjacent integers
// keep their distinct digits.
func parseDecimal(n json.Number) decimal {
	s := string(n)
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	mant := s
	exp := new(big.Int)
	if i := strings.IndexAny(s, "eE"); i >= 0 {
		mant = s[:i]
		e := s[i+1:]
		sign := int64(1)
		if strings.HasPrefix(e, "+") {
			e = e[1:]
		} else if strings.HasPrefix(e, "-") {
			e, sign = e[1:], -1
		}
		if v, ok := new(big.Int).SetString(e, 10); ok {
			exp = v.Mul(v, big.NewInt(sign))
		}
	}
	intPart, fracPart, _ := strings.Cut(mant, ".")
	digits := intPart + fracPart
	point := new(big.Int).SetInt64(int64(len(intPart)))
	point.Add(point, exp)
	lead := strings.TrimLeft(digits, "0")
	point.Sub(point, big.NewInt(int64(len(digits)-len(lead))))
	digits = strings.TrimRight(lead, "0")
	if digits == "" {
		return decimal{digits: "0"}
	}
	return decimal{neg: neg, digits: digits, point: *point}
}

// equal reports whether two decimals carry one mathematical value.
func (d decimal) equal(o decimal) bool {
	if d.digits == "0" || o.digits == "0" {
		return d.digits == o.digits
	}
	return d.neg == o.neg && d.digits == o.digits && d.point.Cmp(&o.point) == 0
}

// cmp orders two decimals by their exact mathematical value without
// expanding arbitrary exponents.
func (d decimal) cmp(o decimal) int {
	if d.digits == "0" && o.digits == "0" {
		return 0
	}
	if d.digits == "0" {
		if o.neg {
			return 1
		}
		return -1
	}
	if o.digits == "0" {
		if d.neg {
			return -1
		}
		return 1
	}
	if d.neg != o.neg {
		if d.neg {
			return -1
		}
		return 1
	}
	c := d.point.Cmp(&o.point)
	if c == 0 {
		n := max(len(d.digits), len(o.digits))
		ad := d.digits + strings.Repeat("0", n-len(d.digits))
		bd := o.digits + strings.Repeat("0", n-len(o.digits))
		c = strings.Compare(ad, bd)
	}
	if d.neg {
		return -c
	}
	return c
}

// integer reports whether the value has no fractional part: 3, 3.0 and
// 3e2 are integers, 3.5 and 3e-2 are not.
func (d decimal) integer() bool {
	if d.digits == "0" {
		return true
	}
	if d.point.Sign() <= 0 {
		return false
	}
	if d.point.Cmp(big.NewInt(int64(len(d.digits)))) >= 0 {
		return true
	}
	return strings.Trim(d.digits[d.point.Int64():], "0") == ""
}

// equalJSONValues compares two decoded JSON values: numbers by their exact
// decimal value, arrays and objects element-wise, everything else by deep
// equality. A number never equals a string that spells the same digits,
// and nested numbers compare by value, not by their original spelling.
func equalJSONValues(a, b any) bool {
	an, aok := a.(json.Number)
	bn, bok := b.(json.Number)
	if aok || bok {
		return aok && bok && parseDecimal(an).equal(parseDecimal(bn))
	}
	switch av := a.(type) {
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !equalJSONValues(av[i], bv[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for key, val := range av {
			other, ok := bv[key]
			if !ok || !equalJSONValues(val, other) {
				return false
			}
		}
		return true
	}
	return reflect.DeepEqual(a, b)
}

func satisfiesEnum(entries []any, v any) bool {
	for _, e := range entries {
		if equalJSONValues(e, v) {
			return true
		}
	}
	return false
}

// decodeValidated is the shared decode of the extraction recipes: the
// original JSON passes the effective-schema check, decodes into a fresh
// Out, and passes the structured-output validator before it is returned,
// so a failed attempt shares nothing with the next.
func decodeValidated[Out any](text string, check func([]byte) error) (Out, error) {
	if err := check([]byte(text)); err != nil {
		var zero Out
		return zero, err
	}
	var out Out
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		var zero Out
		return zero, err
	}
	if err := structured.Validate(out); err != nil {
		var zero Out
		return zero, err
	}
	return out, nil
}
