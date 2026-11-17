package types

import "context"

// PromptSource is the port a flow's prompt reference resolves through at
// run start: versioned prompt text by name and label. The std/telemetry
// resolver and prompt adapters implement it.
type PromptSource interface {
	Prompt(ctx context.Context, name, label string) (Prompt, error)
}

// Prompt is one resolved prompt: its identity and the instruction text.
type Prompt struct {
	Name    string
	Label   string
	Version string
	Text    string
}
