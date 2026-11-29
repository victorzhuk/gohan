// Package flowdef parses flow definitions written as canonical JSON or as
// the restricted YAML subset shared by std packages.
package flowdef

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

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
	// count or the YAML nesting depth limit.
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
		return model.DecodeJSON(src)
	}
	return parseYAML(src)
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
	normalizeApproval(body)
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

// normalizeApproval rewrites the spec's string approval forms to booleans
// inside any call mapping; other strings stay for the decoder to reject.
func normalizeApproval(v any) {
	switch t := v.(type) {
	case map[string]any:
		for _, val := range t {
			normalizeApproval(val)
		}
		call, ok := t["call"].(map[string]any)
		if !ok {
			return
		}
		switch call["approval"] {
		case "required":
			call["approval"] = true
		case "optional":
			call["approval"] = false
		}
	case []any:
		for _, item := range t {
			normalizeApproval(item)
		}
	}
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
