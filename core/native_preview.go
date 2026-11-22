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

// previewBlobs copies the request with every carried Blob's provider
// identity cleared: the preview represents the unresolved reference as
// Ref, SHA256 and Bytes alone. The copies keep the request the preview
// returned unmutated.
func previewBlobs(req types.ModelRequest) types.ModelRequest {
	if blocks := blobIdentityFree(req.System); blocks != nil {
		req.System = blocks
	}
	messages := req.Messages
	copied := false
	for i, msg := range messages {
		blocks := blobIdentityFree(msg.Blocks)
		if blocks == nil {
			continue
		}
		if !copied {
			messages = make([]types.Message, len(req.Messages))
			copy(messages, req.Messages)
			copied = true
		}
		messages[i].Blocks = blocks
	}
	req.Messages = messages
	return req
}

// blobIdentityFree returns a copy of blocks with every carried Blob's
// provider and provider id cleared, or nil when no block carries a Blob.
func blobIdentityFree(blocks []types.Block) []types.Block {
	out := make([]types.Block, len(blocks))
	blobs := false
	for i, b := range blocks {
		switch bl := b.(type) {
		case types.Image:
			bl.Blob.Provider, bl.Blob.ProviderID = "", ""
			b = bl
			blobs = true
		case types.Audio:
			bl.Blob.Provider, bl.Blob.ProviderID = "", ""
			b = bl
			blobs = true
		case types.File:
			bl.Blob.Provider, bl.Blob.ProviderID = "", ""
			b = bl
			blobs = true
		}
		out[i] = b
	}
	if !blobs {
		return nil
	}
	return out
}
