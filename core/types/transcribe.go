package types

import (
	"context"
	"time"
)

// Transcriber is the optional adapter port that transcribes audio. Core
// declares the slot only: an adapter that exposes a transcription
// endpoint implements it, and assembly wires it beside the chat port.
type Transcriber interface {
	Profile() ModelProfile
	Transcribe(ctx context.Context, req TranscribeRequest) (Transcript, error)
}

// TranscribeRequest carries the audio to transcribe. Audio is the
// messages audio block carrying exactly one source, inline Data or a
// Blob ref. Language is a hint; empty means the provider auto-detects.
// Prompt guides the transcription's style. Metadata carries the run
// attributes the provider may map onto the request, the same record the
// chat path forwards.
type TranscribeRequest struct {
	Audio    Audio
	Language string
	Prompt   string
	Metadata RequestMetadata
}

// Transcript returns the provider's text for the audio. Duration and
// Usage fill when the provider reports them.
type Transcript struct {
	Text     string
	Language string
	Duration time.Duration
	Usage    SpeechUsage
}

// SpeechUsage records the billable audio seconds the transcribe call
// consumed. KeyID identifies the credential that served the call and
// drops from every record that leaves the ledger. ModelVersion is the
// served model identifier, not the profile alias.
type SpeechUsage struct {
	AudioSeconds float64
	KeyID        string
	ModelVersion string
}
