package jev

import (
	"encoding/json"
	"fmt"
	"strconv"
)

// schemaMatch checks a decoded answer value against the derived schema's
// vocabulary: type, enum, required, properties, additionalProperties and
// items. An unknown object member or a missing required member is a
// mismatch. Keywords outside that vocabulary do not constrain the check.
func schemaMatch(schema map[string]any, v any, path string) error {
	if want, ok := schema["type"].(string); ok && !typeMatches(want, v) {
		return fmt.Errorf("%s: expected %s, got %s", path, want, jsonTypeName(v))
	}
	if enum, ok := schema["enum"].([]any); ok && !enumContains(enum, v) {
		return fmt.Errorf("%s: not one of the enumerated values", path)
	}
	switch val := v.(type) {
	case map[string]any:
		return matchObject(schema, val, path)
	case []any:
		return matchArray(schema, val, path)
	}
	return nil
}

func matchObject(schema map[string]any, obj map[string]any, path string) error {
	if required, ok := schema["required"].([]any); ok {
		for _, name := range required {
			member, ok := name.(string)
			if !ok {
				continue
			}
			if _, present := obj[member]; !present {
				return fmt.Errorf("%s: missing required member %q", path, member)
			}
		}
	}
	props, _ := schema["properties"].(map[string]any)
	additional := schema["additionalProperties"]
	for name, member := range obj {
		if prop, ok := props[name].(map[string]any); ok {
			if err := schemaMatch(prop, member, path+"."+name); err != nil {
				return err
			}
			continue
		}
		switch extra := additional.(type) {
		case bool:
			if !extra {
				return fmt.Errorf("%s: unknown member %q", path, name)
			}
		case map[string]any:
			if err := schemaMatch(extra, member, path+"."+name); err != nil {
				return err
			}
		}
	}
	return nil
}

func matchArray(schema map[string]any, arr []any, path string) error {
	items, ok := schema["items"].(map[string]any)
	if !ok {
		return nil
	}
	for i, elem := range arr {
		if err := schemaMatch(items, elem, fmt.Sprintf("%s[%d]", path, i)); err != nil {
			return err
		}
	}
	return nil
}

// typeMatches reports whether the decoded value carries the named JSON
// type. An integer is a numeric token whose literal has no fractional or
// exponent part, so the check never round-trips through a float.
func typeMatches(want string, v any) bool {
	switch want {
	case "object":
		_, ok := v.(map[string]any)
		return ok
	case "array":
		_, ok := v.([]any)
		return ok
	case "string":
		_, ok := v.(string)
		return ok
	case "number":
		_, ok := v.(json.Number)
		return ok
	case "integer":
		n, ok := v.(json.Number)
		if !ok {
			return false
		}
		if _, err := n.Int64(); err == nil {
			return true
		}
		_, err := strconv.ParseUint(n.String(), 10, 64)
		return err == nil
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "null":
		return v == nil
	}
	return false
}

func jsonTypeName(v any) string {
	switch v.(type) {
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case json.Number:
		return "number"
	case bool:
		return "boolean"
	case nil:
		return "null"
	}
	return "unknown"
}

func enumContains(enum []any, v any) bool {
	for _, entry := range enum {
		if jsonEqual(entry, v) {
			return true
		}
	}
	return false
}

// jsonEqual compares two JSON-decoded values by kind, so numeric tokens
// stay strings and never compare equal across representations.
func jsonEqual(a, b any) bool {
	switch av := a.(type) {
	case json.Number:
		bv, ok := b.(json.Number)
		return ok && av == bv
	case string:
		bv, ok := b.(string)
		return ok && av == bv
	case bool:
		bv, ok := b.(bool)
		return ok && av == bv
	case nil:
		return b == nil
	case []any:
		bv, ok := b.([]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for i := range av {
			if !jsonEqual(av[i], bv[i]) {
				return false
			}
		}
		return true
	case map[string]any:
		bv, ok := b.(map[string]any)
		if !ok || len(av) != len(bv) {
			return false
		}
		for k, elem := range av {
			other, ok := bv[k]
			if !ok || !jsonEqual(elem, other) {
				return false
			}
		}
		return true
	}
	return false
}
