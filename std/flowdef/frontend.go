// Package flowdef parses flow definitions written as canonical JSON or as
// the restricted YAML subset shared by std packages.
package flowdef

import (
	"bytes"
	"encoding/json"
	"fmt"

	model "github.com/victorzhuk/gohan/core/flowdef"
	"github.com/victorzhuk/gohan/std/internal/yamlmini"
)

// Frontend is the JSON and YAML definition parser.
type Frontend struct{}

// New returns a Frontend ready for use.
func New() Frontend { return Frontend{} }

// Name identifies the front-end to callers holding a Lang.
func (Frontend) Name() string { return "json+yaml" }

// Capabilities reports the parser's guarantees.
func (Frontend) Capabilities() model.Capability { return model.Deterministic }

// Parse decodes src as canonical JSON when it opens with an object and as
// the restricted YAML subset otherwise.
func (Frontend) Parse(src []byte) (model.Definition, error) {
	if trimmed := bytes.TrimLeft(src, " \t\r\n"); len(trimmed) > 0 && trimmed[0] == '{' {
		return model.DecodeJSON(src)
	}
	return parseYAML(src)
}

func parseYAML(src []byte) (model.Definition, error) {
	root, err := yamlmini.Decode(src)
	if err != nil {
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
	case bool:
		return "a boolean"
	case nil:
		return "an empty document"
	default:
		return fmt.Sprintf("a %T", v)
	}
}
