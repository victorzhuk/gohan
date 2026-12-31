// Package flowdef parses flow definitions written as canonical JSON or as
// the restricted YAML subset shared by std packages.
package flowdef

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	model "github.com/victorzhuk/gohan/core/flowdef"
	"github.com/victorzhuk/gohan/std/internal/yamlmini"
)

// Parsing limits. A Frontend limit field of zero applies the default; a
// positive value replaces it.
const (
	// DefaultMaxDefinitionBytes bounds a definition source when
	// Frontend.MaxDefinitionBytes is zero.
	DefaultMaxDefinitionBytes = 1 << 20

	// DefaultMaxSteps bounds the parsed step count when Frontend.MaxSteps
	// is zero.
	DefaultMaxSteps = 10000
)

var (
	// ErrDefinitionTooLarge reports a definition source exceeding the
	// byte limit.
	ErrDefinitionTooLarge = errors.New("flowdef: definition exceeds the size limit")

	// ErrDefinitionTooComplex reports a definition exceeding the step
	// count or a nesting depth limit.
	ErrDefinitionTooComplex = errors.New("flowdef: definition exceeds complexity limits")
)

// Frontend is the JSON and YAML definition parser. The limit fields are
// optional configuration: zero applies the package default, a positive
// value replaces it.
type Frontend struct {
	// MaxDefinitionBytes caps the source size in bytes.
	MaxDefinitionBytes int

	// MaxSteps caps the number of steps in the parsed definition,
	// container steps included.
	MaxSteps int
}

// New returns a Frontend ready for use.
func New() Frontend { return Frontend{} }

// Name identifies the front-end to callers holding a Lang.
func (Frontend) Name() string { return "json+yaml" }

// Capabilities reports the parser's guarantees.
func (Frontend) Capabilities() model.Capability { return model.Deterministic }

// Parse decodes src as canonical JSON when it opens with an object and as
// the restricted YAML subset otherwise.
func (f Frontend) Parse(src []byte) (model.Definition, error) {
	if limit := f.maxBytes(); len(src) > limit {
		return model.Definition{}, fmt.Errorf("%w: %d bytes exceeds the %d byte limit", ErrDefinitionTooLarge, len(src), limit)
	}
	def, err := f.decode(src)
	if err != nil {
		return model.Definition{}, err
	}
	if n := countSteps(def.Steps); n > f.maxSteps() {
		return model.Definition{}, fmt.Errorf("%w: %d steps exceeds the %d step limit", ErrDefinitionTooComplex, n, f.maxSteps())
	}
	return def, nil
}

func (f Frontend) maxBytes() int {
	if f.MaxDefinitionBytes > 0 {
		return f.MaxDefinitionBytes
	}
	return DefaultMaxDefinitionBytes
}

func (f Frontend) maxSteps() int {
	if f.MaxSteps > 0 {
		return f.MaxSteps
	}
	return DefaultMaxSteps
}

func (Frontend) decode(src []byte) (model.Definition, error) {
	if trimmed := bytes.TrimLeft(src, " \t\r\n"); len(trimmed) > 0 && trimmed[0] == '{' {
		return parseJSON(src)
	}
	return parseYAML(src)
}

func parseJSON(src []byte) (model.Definition, error) {
	dec := json.NewDecoder(bytes.NewReader(src))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return model.Definition{}, fmt.Errorf("flowdef: decode: %w", err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		if err == nil {
			return model.Definition{}, errors.New("flowdef: trailing data after the definition")
		}
		return model.Definition{}, fmt.Errorf("flowdef: decode: %w", err)
	}
	if err := normalizeApproval(root); err != nil {
		return model.Definition{}, err
	}
	data, err := json.Marshal(root)
	if err != nil {
		return model.Definition{}, fmt.Errorf("flowdef: decode: %w", err)
	}
	return model.DecodeJSON(data)
}

func parseYAML(src []byte) (model.Definition, error) {
	root, err := yamlmini.Decode(src)
	if err != nil {
		if errors.Is(err, yamlmini.ErrDepthExceeded) {
			return model.Definition{}, fmt.Errorf("flowdef: yaml: %w: %v", ErrDefinitionTooComplex, err)
		}
		return model.Definition{}, err
	}
	body, ok := root.(map[string]any)
	if !ok {
		return model.Definition{}, fmt.Errorf("flowdef: yaml: root is %s, want a mapping", rootKind(root))
	}
	if err := normalizeApproval(body); err != nil {
		return model.Definition{}, fmt.Errorf("flowdef: yaml: %w", err)
	}
	data, err := json.Marshal(body)
	if err != nil {
		return model.Definition{}, fmt.Errorf("flowdef: yaml: %w", err)
	}
	def, err := model.DecodeJSON(data)
	if err != nil {
		return model.Definition{}, fmt.Errorf("flowdef: yaml: %w", err)
	}
	return def, nil
}

const maxApprovalDepth = 64

// normalizeApproval rewrites the spec's string approval forms to booleans on
// call steps only; schema data stays untouched and other strings remain for
// the decoder to reject.
func normalizeApproval(root any) error {
	def, ok := root.(map[string]any)
	if !ok {
		return nil
	}
	for _, steps := range fieldValues(def, "steps") {
		if err := normalizeSteps(steps, 0); err != nil {
			return err
		}
	}
	return nil
}

// fieldValues returns every value under a key that encoding/json would match
// to the field name by case folding.
func fieldValues(m map[string]any, name string) []any {
	var values []any
	for key, value := range m {
		if strings.EqualFold(key, name) {
			values = append(values, value)
		}
	}
	return values
}

func normalizeSteps(v any, depth int) error {
	if depth > maxApprovalDepth {
		return fmt.Errorf("%w: approval walk exceeds depth %d", ErrDefinitionTooComplex, maxApprovalDepth)
	}
	steps, ok := v.([]any)
	if !ok {
		return nil
	}
	for _, item := range steps {
		step, ok := item.(map[string]any)
		if !ok {
			continue
		}
		for _, call := range fieldValues(step, "call") {
			callMap, ok := call.(map[string]any)
			if !ok {
				continue
			}
			for key, value := range callMap {
				if !strings.EqualFold(key, "approval") {
					continue
				}
				switch value {
				case "required":
					callMap[key] = true
				case "optional":
					callMap[key] = false
				}
			}
		}
		if err := normalizeChildren(step, depth+1); err != nil {
			return err
		}
	}
	return nil
}

func normalizeChildren(step map[string]any, depth int) error {
	for _, do := range fieldValues(step, "do") {
		if err := normalizeSteps(do, depth); err != nil {
			return err
		}
	}
	for _, name := range []string{"for", "fork"} {
		for _, raw := range fieldValues(step, name) {
			container, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if err := normalizeBody(container, depth); err != nil {
				return err
			}
		}
	}
	for _, raw := range fieldValues(step, "switch") {
		sw, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		for _, rawCases := range fieldValues(sw, "cases") {
			cases, ok := rawCases.([]any)
			if !ok {
				continue
			}
			for _, item := range cases {
				c, ok := item.(map[string]any)
				if !ok {
					continue
				}
				if err := normalizeBody(c, depth); err != nil {
					return err
				}
			}
		}
	}
	for _, raw := range fieldValues(step, "try") {
		tr, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if err := normalizeBody(tr, depth); err != nil {
			return err
		}
		for _, catch := range fieldValues(tr, "catch") {
			if err := normalizeSteps(catch, depth); err != nil {
				return err
			}
		}
	}
	return nil
}

func normalizeBody(container map[string]any, depth int) error {
	for _, body := range fieldValues(container, "body") {
		if err := normalizeSteps(body, depth); err != nil {
			return err
		}
	}
	return nil
}

func rootKind(v any) string {
	switch v.(type) {
	case map[string]any:
		return "a mapping"
	case []any:
		return "a sequence"
	case string:
		return "a string"
	case int64:
		return "an integer"
	case json.Number:
		return "a number"
	case bool:
		return "a boolean"
	case nil:
		return "an empty document"
	default:
		return fmt.Sprintf("a %T", v)
	}
}

// countSteps counts the steps in a parsed body, container steps included.
func countSteps(steps []model.Step) int {
	n := len(steps)
	for _, s := range steps {
		n += countSteps(s.Do)
		if s.For != nil {
			n += countSteps(s.For.Body)
		}
		if s.Fork != nil {
			n += countSteps(s.Fork.Body)
		}
		if s.Switch != nil {
			for _, c := range s.Switch.Cases {
				n += countSteps(c.Body)
			}
		}
		if s.Try != nil {
			n += countSteps(s.Try.Body)
			n += countSteps(s.Try.Catch)
		}
	}
	return n
}
