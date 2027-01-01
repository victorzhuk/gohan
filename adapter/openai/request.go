package openai

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"strings"

	"github.com/victorzhuk/gohan/core/types"
)

const cacheBreakpointMarker = "gohan:cache_breakpoint"

// assembleBody maps one ModelRequest onto the chat-completions body. Every
// capability decision comes from the profile, never from call state.
func (p *Provider) assembleBody(ctx context.Context, req types.ModelRequest) (map[string]any, error) {
	body := map[string]any{
		"model":          p.profile.Version,
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
	}
	if p.unaryOnly {
		body["stream"] = false
		delete(body, "stream_options")
	}
	// messages stays untyped so the opaque compaction item can ride
	// through as the provider sent it: json.RawMessage marshals
	// byte-identically and is never pruned or rewritten.
	var messages []any
	if sys := systemText(req.System); sys != "" {
		messages = append(messages, map[string]any{"role": "system", "content": sys})
	}
	breaksMapped := 0
	breaksDropped := 0
	var pending map[string]any
	flush := func() {
		if pending != nil {
			messages = append(messages, pending)
			pending = nil
		}
	}
	for _, msg := range req.Messages {
		var content []string
		var rich []any
		var toolCalls []map[string]any
		addText := func(s string) {
			if rich != nil {
				rich = append(rich, map[string]any{"type": "text", "text": s})
				return
			}
			content = append(content, s)
		}
		for _, block := range msg.Blocks {
			switch bl := block.(type) {
			case types.Text:
				addText(bl.Text)
			case types.Image, types.Audio, types.File:
				part, err := p.openaiBlobPart(block)
				if err != nil {
					return nil, err
				}
				if rich == nil {
					for _, s := range content {
						rich = append(rich, map[string]any{"type": "text", "text": s})
					}
					content = nil
				}
				rich = append(rich, part)
			case types.Reasoning:
			case types.ToolUse:
				toolCalls = append(toolCalls, map[string]any{
					"id":   bl.ID,
					"type": "function",
					"function": map[string]any{
						"name":      bl.Name,
						"arguments": string(bl.Args),
					},
				})
			case types.ToolResult:
				flush()
				messages = append(messages, map[string]any{
					"role":         "tool",
					"tool_call_id": bl.ID,
					"content":      blocksText(bl.Content),
				})
			case types.CacheBreak:
				flush()
				if p.profile.Caps.Cache == types.CacheExplicit && breaksMapped < p.profile.Caps.CacheBreakpoints {
					messages = append(messages, map[string]any{
						"role":    "system",
						"content": cacheBreakpointMarker,
					})
					breaksMapped++
				} else {
					breaksDropped++
				}
			case types.Raw:
				flush()
				if bl.Provider == p.profile.Name {
					if obj, ok := bl.Value.(map[string]any); ok {
						messages = append(messages, obj)
					} else if data, err := json.Marshal(bl.Value); err == nil {
						var obj map[string]any
						if json.Unmarshal(data, &obj) == nil && obj != nil {
							messages = append(messages, obj)
						}
					}
				}
			case types.Compaction:
				flush()
				if bl.Kind != types.CompactionOpaque || bl.Opaque.Provider != p.profile.Name {
					continue
				}
				if raw, ok := bl.Opaque.Value.(json.RawMessage); ok && len(raw) > 0 {
					trimmed := bytes.TrimSpace(raw)
					if len(trimmed) > 0 && trimmed[0] == '[' {
						var items []json.RawMessage
						if json.Unmarshal(trimmed, &items) == nil {
							for _, item := range items {
								messages = append(messages, item)
							}
							continue
						}
					}
					messages = append(messages, raw)
				}
			}
		}
		if len(content) == 0 && rich == nil && len(toolCalls) == 0 {
			continue
		}
		flush()
		pending = map[string]any{"role": string(msg.Role)}
		switch {
		case rich != nil:
			pending["content"] = rich
		case len(toolCalls) > 0:
			pending["content"] = strings.Join(content, "\n")
			pending["tool_calls"] = toolCalls
		default:
			pending["content"] = strings.Join(content, "\n")
		}
	}
	flush()
	if breaksDropped > 0 {
		slog.InfoContext(ctx, "cache breakpoints dropped",
			"gohan.cache.breakpoints_dropped", breaksDropped)
		if tel := types.TelemetryFrom(ctx); tel != nil {
			tel.Count(ctx, "gohan.cache.breakpoints_dropped", int64(breaksDropped),
				types.String(types.KeyModelProfile, p.profile.Name))
		}
	}
	body["messages"] = messages
	if len(req.Tools) > 0 {
		tools := make([]map[string]any, 0, len(req.Tools))
		for _, spec := range req.Tools {
			function := map[string]any{
				"name":        spec.Name,
				"description": spec.Description,
				"parameters":  spec.Schema,
			}
			// The strict marker is opt-in and rides inside the schema the
			// caller wrote: only a marked schema pays the validation and
			// gets the flag lifted onto function, unmarked schemas keep
			// today's pass-through.
			if strictMarked(spec.Schema) {
				if err := types.ValidateStrictSchema(spec.Schema); err != nil {
					return nil, &types.ModelError{
						Class:    types.ClassPermanent,
						Provider: p.profile.Name,
						Err:      fmt.Errorf("tool %q strict schema: %w", spec.Name, err),
					}
				}
				function["strict"] = true
			}
			tools = append(tools, map[string]any{
				"type":     "function",
				"function": function,
			})
		}
		body["tools"] = tools
		switch req.Options.ToolChoice {
		case types.ToolChoiceAuto:
			body["tool_choice"] = "auto"
		case types.ToolChoiceNone:
			body["tool_choice"] = "none"
		case types.ToolChoiceAny:
			body["tool_choice"] = "required"
		}
	}
	if req.Options.MaxTokens > 0 {
		body[p.maxTokensField] = req.Options.MaxTokens
	}
	if req.Options.Temperature != nil {
		body["temperature"] = *req.Options.Temperature
	}
	if len(req.Options.ResponseSchema) > 0 && p.profile.Caps.Constrained {
		var schema any
		if err := json.Unmarshal(req.Options.ResponseSchema, &schema); err != nil {
			return nil, fmt.Errorf("decode response schema: %w", err)
		}
		body["response_format"] = map[string]any{
			"type": "json_schema",
			"json_schema": map[string]any{
				"name":   p.profile.Name,
				"strict": true,
				"schema": schema,
			},
		}
	}
	if p.priorityField != "" {
		if types.IsGovernedModelOptionKey(p.priorityField) || p.priorityField == "metadata" {
			return nil, &types.ModelError{
				Class:    types.ClassPermanent,
				Provider: p.profile.Name,
				Err:      fmt.Errorf("priority field %q is adapter-owned", p.priorityField),
			}
		}
		if _, ok := req.Options.Extra[p.priorityField]; ok {
			return nil, &types.ModelError{
				Class:    types.ClassPermanent,
				Provider: p.profile.Name,
				Err:      fmt.Errorf("priority field %q is already set in option extra", p.priorityField),
			}
		}
	}
	if req.Options.Priority != 0 {
		if p.priorityField == "" {
			return nil, &types.ModelError{
				Class:    types.ClassPermanent,
				Provider: p.profile.Name,
				Err:      errors.New("option priority has no configured request field"),
			}
		}
		body[p.priorityField] = req.Options.Priority
	}
	if meta := costTagMetadata(req.Metadata.CostTags); len(meta) > 0 {
		body["metadata"] = meta
	}
	if n, ok := req.Options.Extra["n"]; ok && !singleChoice(n) {
		return nil, &types.ModelError{
			Class:    types.ClassPermanent,
			Provider: p.profile.Name,
			Code:     "gohan.extra_multi_choice",
			Err:      fmt.Errorf("option extra \"n\" requests %v choices; only a single choice is supported", n),
		}
	}
	for key, value := range req.Options.Extra {
		if types.IsGovernedModelOptionKey(key) {
			continue
		}
		body[key] = value
	}
	return body, nil
}

// singleChoice reports whether an Extra["n"] value asks for exactly one
// completion choice.
func singleChoice(v any) bool {
	switch n := v.(type) {
	case int:
		return n == 1
	case int32:
		return n == 1
	case int64:
		return n == 1
	case uint:
		return n == 1
	case uint32:
		return n == 1
	case uint64:
		return n == 1
	case float32:
		return n == 1
	case float64:
		return n == 1
	case json.Number:
		f, err := n.Float64()
		return err == nil && f == 1
	default:
		return false
	}
}

// strictMarked reports whether the caller pinned strict mode on the schema's
// top level. nil, lax and undecodable schemas stay unmarked: the read is
// best-effort, and only an explicit marker switches a schema onto the
// validated strict path.
func strictMarked(schema json.RawMessage) bool {
	var top struct {
		Strict bool `json:"strict"`
	}
	if json.Unmarshal(schema, &top) != nil {
		return false
	}
	return top.Strict
}

func costTagMetadata(tags types.CostTags) map[string]any {
	meta := make(map[string]any, 3)
	if tags.Feature != "" {
		meta["feature"] = tags.Feature
	}
	if tags.Environment != "" {
		meta["environment"] = tags.Environment
	}
	if tags.CostCenter != "" {
		meta["cost_center"] = tags.CostCenter
	}
	return meta
}

func systemText(blocks []types.Block) string {
	var parts []string
	for _, block := range blocks {
		if text, ok := block.(types.Text); ok {
			parts = append(parts, text.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func blocksText(blocks []types.Block) string {
	var parts []string
	for _, block := range blocks {
		if text, ok := block.(types.Text); ok {
			parts = append(parts, text.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// openaiBlobPart renders a blob block as one chat-completions content part:
// the provider id when one was issued for the ref, otherwise the bytes as a
// data URI. A block with neither is refused before the transport runs.
func (p *Provider) openaiBlobPart(block types.Block) (map[string]any, error) {
	switch bl := block.(type) {
	case types.Image:
		ref, ok := blobRef(bl.Blob, bl.MIME, bl.Data)
		if !ok {
			return nil, p.unresolvedBlob("image")
		}
		return map[string]any{"type": "image_url", "image_url": map[string]any{"url": ref}}, nil
	case types.Audio:
		format, ok := audioFormat(bl.MIME)
		if !ok {
			return nil, &types.ModelError{
				Class:    types.ClassPermanent,
				Provider: p.profile.Name,
				Err:      fmt.Errorf("audio MIME %q is not an input_audio format; want wav or mp3", bl.MIME),
			}
		}
		if len(bl.Data) == 0 {
			if bl.Blob.ProviderID != "" {
				return nil, &types.ModelError{
					Class:    types.ClassPermanent,
					Provider: p.profile.Name,
					Err:      errors.New("audio input_audio takes inline bytes; a provider file id is not accepted"),
				}
			}
			return nil, p.unresolvedBlob("audio")
		}
		return map[string]any{
			"type": "input_audio",
			"input_audio": map[string]any{
				"data":   base64.StdEncoding.EncodeToString(bl.Data),
				"format": format,
			},
		}, nil
	case types.File:
		ref, ok := blobRef(bl.Blob, bl.MIME, bl.Data)
		if !ok {
			return nil, p.unresolvedBlob("file")
		}
		if bl.Blob.ProviderID != "" {
			return map[string]any{"type": "file", "file": map[string]any{"file_id": ref, "filename": bl.Name}}, nil
		}
		return map[string]any{"type": "file", "file": map[string]any{"file_data": ref, "filename": bl.Name}}, nil
	}
	return nil, nil
}

// unresolvedBlob names only the block kind, never the block content.
func (p *Provider) unresolvedBlob(kind string) *types.ModelError {
	return &types.ModelError{
		Class:    types.ClassPermanent,
		Provider: p.profile.Name,
		Err:      fmt.Errorf("%s block has neither provider id nor data", kind),
	}
}

// blobRef prefers the issued provider id over the bytes: assembly only
// stamps an id the target provider itself issued.
func blobRef(b types.Blob, mime string, data []byte) (string, bool) {
	if b.ProviderID != "" {
		return b.ProviderID, true
	}
	if len(data) == 0 {
		return "", false
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), true
}

// audioFormat maps an audio MIME onto the two input_audio format values
// the endpoint documents.
func audioFormat(mimeType string) (string, bool) {
	mediaType, _, err := mime.ParseMediaType(mimeType)
	if err != nil {
		return "", false
	}
	switch mediaType {
	case "audio/wav", "audio/wave", "audio/x-wav":
		return "wav", true
	case "audio/mpeg", "audio/mp3":
		return "mp3", true
	}
	return "", false
}

func marshalBody(body map[string]any) (*bytes.Reader, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	return bytes.NewReader(data), nil
}
