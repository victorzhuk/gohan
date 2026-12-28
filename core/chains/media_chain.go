package chains

import (
	"context"

	"github.com/victorzhuk/gohan/core/types"
)

// EmbedFunc runs one embed call.
type EmbedFunc func(ctx context.Context, req types.EmbedRequest) (types.EmbedResponse, error)

// EmbedMiddleware wraps one embed call.
type EmbedMiddleware func(next EmbedFunc) EmbedFunc

// TranscribeFunc runs one transcribe call.
type TranscribeFunc func(ctx context.Context, req types.TranscribeRequest) (types.Transcript, error)

// TranscribeMiddleware wraps one transcribe call.
type TranscribeMiddleware func(next TranscribeFunc) TranscribeFunc
