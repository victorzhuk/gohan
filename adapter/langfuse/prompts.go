package langfuse

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"github.com/victorzhuk/gohan/core/types"
)

// NewPromptSource returns the Langfuse prompt-management source. It
// implements types.PromptSource.
func NewPromptSource(opts ...Option) (types.PromptSource, error) {
	cfg, err := newConfig(opts...)
	if err != nil {
		return nil, err
	}
	return promptSource{client: newClient(cfg)}, nil
}

type promptSource struct {
	client *client
}

func (s promptSource) Prompt(ctx context.Context, name, label string) (types.Prompt, error) {
	if label == "" {
		label = s.client.label
	}
	path := "/v2/prompts/" + url.PathEscape(name)
	if label != "" {
		q := url.Values{}
		q.Set("label", label)
		path += "?" + q.Encode()
	}
	var res promptResponse
	if err := s.client.get(ctx, "prompt", path, &res); err != nil {
		return types.Prompt{}, err
	}
	text, err := promptText(res)
	if err != nil {
		return types.Prompt{}, err
	}
	return types.Prompt{
		Name:    res.Name,
		Label:   label,
		Version: strconv.Itoa(res.Version),
		Text:    text,
	}, nil
}

type promptResponse struct {
	Name    string          `json:"name"`
	Version int             `json:"version"`
	Type    string          `json:"type"`
	Prompt  json.RawMessage `json:"prompt"`
	Labels  []string        `json:"labels"`
}

type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// promptText maps a text prompt verbatim and renders a chat prompt as
// "role: content" lines joined by newlines in declared order.
func promptText(res promptResponse) (string, error) {
	if res.Type == "chat" {
		var msgs []chatMessage
		if err := json.Unmarshal(res.Prompt, &msgs); err != nil {
			return "", fmt.Errorf("gohan/langfuse: prompt %q: chat payload: %w", res.Name, err)
		}
		lines := make([]string, 0, len(msgs))
		for _, m := range msgs {
			lines = append(lines, m.Role+": "+m.Content)
		}
		return strings.Join(lines, "\n"), nil
	}
	var text string
	if err := json.Unmarshal(res.Prompt, &text); err != nil {
		return "", fmt.Errorf("gohan/langfuse: prompt %q: text payload: %w", res.Name, err)
	}
	return text, nil
}
