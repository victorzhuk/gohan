package types

import (
	"bytes"
	"errors"
	"strings"
	"unicode/utf8"

	"encoding/json/jsontext"
)

// ToolArgsError classifies why tool arguments were rejected. Reason is a
// metric label: keep the exact strings stable.
type ToolArgsError struct {
	Reason  string
	Message string
}

func (e *ToolArgsError) Error() string {
	return e.Message
}

// MaxToolArgsBytes bounds one tool call's arguments: the value is
// model-controlled input, and the cap keeps a single call from forcing
// unbounded buffering and decoding before validation.
const MaxToolArgsBytes = 1 << 20

// ValidateToolArgs rejects arguments that are not a strict JSON object:
// malformed syntax, duplicate member names, invalid UTF-8, a non-object
// top level, trailing data after the object, or a value above
// MaxToolArgsBytes. The decoder's default
// options reject duplicate names, so no separate name-tracking pass is
// needed.
func ValidateToolArgs(args jsontext.Value) error {
	if len(args) > MaxToolArgsBytes {
		return &ToolArgsError{
			Reason:  "too_large",
			Message: "tool arguments exceed the size limit",
		}
	}
	if !utf8.Valid(args) {
		return &ToolArgsError{
			Reason:  "invalid_utf8",
			Message: "tool arguments are not valid UTF-8",
		}
	}
	d := jsontext.NewDecoder(bytes.NewReader(args))
	if d.PeekKind() != '{' {
		return &ToolArgsError{
			Reason:  "syntax",
			Message: "tool arguments must be a JSON object",
		}
	}
	if _, err := d.ReadValue(); err != nil {
		if errors.Is(err, jsontext.ErrDuplicateName) {
			return &ToolArgsError{
				Reason:  "duplicate_key",
				Message: "tool arguments contain a duplicate key",
			}
		}
		return &ToolArgsError{
			Reason:  "syntax",
			Message: "tool arguments are not valid JSON: " + err.Error(),
		}
	}
	if rest := args[d.InputOffset():]; !jsonSpaceOnly(rest) {
		return &ToolArgsError{
			Reason:  "syntax",
			Message: "tool arguments hold more than one JSON value",
		}
	}
	return nil
}

// jsonSpaceOnly reports whether b holds nothing but the whitespace the
// JSON grammar allows between values.
func jsonSpaceOnly(b []byte) bool {
	for _, c := range b {
		switch c {
		case ' ', '\t', '\n', '\r':
		default:
			return false
		}
	}
	return true
}

// ArgsErrorResult renders a validation failure as the failed tool result the
// model sees. A non-*ToolArgsError is treated as a syntax failure.
func ArgsErrorResult(err error) ToolResult {
	var argsErr *ToolArgsError
	if !errors.As(err, &argsErr) {
		argsErr = &ToolArgsError{Reason: "syntax", Message: err.Error()}
	}
	var b strings.Builder
	b.WriteString("invalid tool arguments (")
	b.WriteString(argsErr.Reason)
	b.WriteString("): ")
	b.WriteString(argsErr.Message)
	return ToolResult{
		Outcome: Failed,
		Error:   &ToolError{Kind: Permanent, Message: b.String()},
	}
}
