package gohan

import (
	"context"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
)

// previewAssemble renders the safe preview of one flow's assembled request:
// it calls the declared preview once, represents unresolved blob references
// deterministically, and applies the shared prompt insertion. It performs no
// provider, uploader, store or budget operation.
func previewAssemble(
	preview func(context.Context, types.AssembleInput) (types.ModelRequest, error),
	ctx context.Context,
	in types.AssembleInput,
	ps chains.PromptSet,
) (types.ModelRequest, error) {
	req, err := preview(ctx, in)
	if err != nil {
		return types.ModelRequest{}, err
	}
	return insertPrompts(previewBlobs(req), ps), nil
}

// previewBlobs detaches the request and clears every carried Blob's
// provider identity: the preview represents the unresolved reference as
// Ref, SHA256 and Bytes alone. The returned request shares no mutable state
// with what the preview returned.
func previewBlobs(req types.ModelRequest) types.ModelRequest {
	out := cloneRequest(req)
	out.System = clearBlobIdentities(out.System)
	for i := range out.Messages {
		out.Messages[i].Blocks = clearBlobIdentities(out.Messages[i].Blocks)
	}
	return out
}

func clearBlobIdentities(blocks []types.Block) []types.Block {
	for i, b := range blocks {
		switch bl := b.(type) {
		case types.Image:
			bl.Blob.Provider, bl.Blob.ProviderID = "", ""
			blocks[i] = bl
		case types.Audio:
			bl.Blob.Provider, bl.Blob.ProviderID = "", ""
			blocks[i] = bl
		case types.File:
			bl.Blob.Provider, bl.Blob.ProviderID = "", ""
			blocks[i] = bl
		case types.Document:
			bl.Content = clearBlobIdentities(bl.Content)
			blocks[i] = bl
		case types.ToolResult:
			bl.Content = clearBlobIdentities(bl.Content)
			blocks[i] = bl
		case types.Compaction:
			bl.Summary = clearBlobIdentities(bl.Summary)
			blocks[i] = bl
		}
	}
	return blocks
}

// cloneAssembleInput copies every mutable slice and map a preview receives.
func cloneAssembleInput(in types.AssembleInput) types.AssembleInput {
	in.Profile = cloneProfile(in.Profile)
	in.System = cloneBlocksDeep(in.System)
	in.Tools = cloneToolSpecs(in.Tools)
	in.History = cloneMessages(in.History)
	in.Input = cloneMessages(in.Input)
	if in.Providers != nil {
		providers := make(map[types.ContextSlot][]types.ContextProvider, len(in.Providers))
		for slot, list := range in.Providers {
			providers[slot] = append([]types.ContextProvider(nil), list...)
		}
		in.Providers = providers
	}
	return in
}

func cloneProfile(p types.ModelProfile) types.ModelProfile {
	if p.Caps.Fidelity != nil {
		fidelity := make(map[types.BlockKind]types.Fidelity, len(p.Caps.Fidelity))
		for k, v := range p.Caps.Fidelity {
			fidelity[k] = v
		}
		p.Caps.Fidelity = fidelity
	}
	if p.Caps.ProviderTools != nil {
		tools := make(map[string]types.ProviderToolCap, len(p.Caps.ProviderTools))
		for k, v := range p.Caps.ProviderTools {
			tools[k] = v
		}
		p.Caps.ProviderTools = tools
	}
	p.Caps.Blobs.Formats = append([]string(nil), p.Caps.Blobs.Formats...)
	p.Caps.Embed.Dimensions = append([]int(nil), p.Caps.Embed.Dimensions...)
	if p.Pricing.ProviderCall != nil {
		calls := make(map[string]float64, len(p.Pricing.ProviderCall))
		for k, v := range p.Pricing.ProviderCall {
			calls[k] = v
		}
		p.Pricing.ProviderCall = calls
	}
	return p
}

// cloneRequest detaches a previewed request from the preview's internals.
func cloneRequest(req types.ModelRequest) types.ModelRequest {
	req.System = cloneBlocksDeep(req.System)
	req.Tools = cloneToolSpecs(req.Tools)
	req.Messages = cloneMessages(req.Messages)
	if req.Options.Temperature != nil {
		temp := *req.Options.Temperature
		req.Options.Temperature = &temp
	}
	req.Options.ResponseSchema = append([]byte(nil), req.Options.ResponseSchema...)
	req.Options.Extra = cloneAnyMap(req.Options.Extra)
	return req
}

// cloneAnyMap copies a metadata map and every nested JSON container it
// carries. Values that are not JSON containers pass through unchanged.
func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneJSONValue(v)
	}
	return out
}

func cloneJSONValue(v any) any {
	switch t := v.(type) {
	case map[string]any:
		return cloneAnyMap(t)
	case []any:
		if t == nil {
			return nil
		}
		out := make([]any, len(t))
		for i, child := range t {
			out[i] = cloneJSONValue(child)
		}
		return out
	default:
		return v
	}
}

func cloneMessages(in []types.Message) []types.Message {
	if in == nil {
		return nil
	}
	out := make([]types.Message, len(in))
	for i, msg := range in {
		msg.Blocks = cloneBlocksDeep(msg.Blocks)
		msg.Meta = cloneAnyMap(msg.Meta)
		out[i] = msg
	}
	return out
}

func cloneBlocksDeep(in []types.Block) []types.Block {
	if in == nil {
		return nil
	}
	out := make([]types.Block, len(in))
	for i, b := range in {
		switch bl := b.(type) {
		case types.Image:
			bl.Data = append([]byte(nil), bl.Data...)
			out[i] = bl
		case types.Audio:
			bl.Data = append([]byte(nil), bl.Data...)
			out[i] = bl
		case types.File:
			bl.Data = append([]byte(nil), bl.Data...)
			out[i] = bl
		case types.Reasoning:
			bl.Signature = append([]byte(nil), bl.Signature...)
			out[i] = bl
		case types.ToolUse:
			bl.Args = append(bl.Args[:0:0], bl.Args...)
			out[i] = bl
		case types.ToolResult:
			bl.Content = cloneBlocksDeep(bl.Content)
			if bl.Error != nil {
				e := *bl.Error
				bl.Error = &e
			}
			out[i] = bl
		case types.Document:
			bl.Content = cloneBlocksDeep(bl.Content)
			if bl.Meta != nil {
				meta := make(map[string]string, len(bl.Meta))
				for k, v := range bl.Meta {
					meta[k] = v
				}
				bl.Meta = meta
			}
			out[i] = bl
		case types.Compaction:
			bl.Summary = cloneBlocksDeep(bl.Summary)
			out[i] = bl
		default:
			out[i] = b
		}
	}
	return out
}

func cloneToolSpecs(in []types.ToolSpec) []types.ToolSpec {
	if in == nil {
		return nil
	}
	out := make([]types.ToolSpec, len(in))
	for i, spec := range in {
		spec.Schema = append([]byte(nil), spec.Schema...)
		spec.RequiredScopes = append([]string(nil), spec.RequiredScopes...)
		if spec.Egress != nil {
			eg := *spec.Egress
			eg.Allow = append([]string(nil), eg.Allow...)
			eg.Schemes = append([]string(nil), eg.Schemes...)
			spec.Egress = &eg
		}
		out[i] = spec
	}
	return out
}
