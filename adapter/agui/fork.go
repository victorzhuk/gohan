package agui

import (
	"context"
	"errors"
	"fmt"

	"github.com/victorzhuk/gohan/core/types"
)

// forkPlan is one detected fork: the new thread, whether the run continues
// the forked history or sends an edited message, and that message.
type forkPlan struct {
	threadID string
	cont     bool
	msg      types.Message
}

// planFork compares the input messages with the session history. It forks
// when the input rewinds to a strict prefix that ends before the last
// assistant message (continue the forked thread) or when the first
// difference is a changed final user message (send the edit to the forked
// thread). Anything else keeps the plain steer-or-send path.
func (s *Server) planFork(ctx context.Context, in RunAgentInput) (forkPlan, bool, error) {
	if s.sessions == nil || len(in.Messages) == 0 {
		return forkPlan{}, false, nil
	}
	hist, err := s.sessions.Load(ctx, in.ThreadID)
	if err != nil {
		// A session the log does not know yet is a plain first turn; the
		// send path surfaces real store failures.
		return forkPlan{}, false, nil
	}
	prior := make([]Message, len(hist.Messages))
	for i, m := range hist.Messages {
		prior[i] = Message{ID: m.ID, Role: Role(m.Role), Content: concatText(m.Blocks)}
	}

	n := commonPrefix(prior, in.Messages)
	if n == len(in.Messages) && n == len(hist.Messages) {
		return forkPlan{}, false, nil
	}
	if s.forker == nil {
		return forkPlan{}, false, errors.New("agui: fork needs a session log with fork support")
	}

	if n == len(in.Messages) && n < len(hist.Messages) && endsBeforeLastAssistant(prior, n) {
		newThread, err := s.forker.Fork(ctx, in.ThreadID, hist.Messages[n-1].ID)
		if err != nil {
			return forkPlan{}, false, fmt.Errorf("agui: fork session: %w", err)
		}
		return forkPlan{threadID: newThread, cont: true}, true, nil
	}

	if n == len(in.Messages)-1 && n < len(hist.Messages) && n > 0 && in.Messages[n].Role == RoleUser {
		newThread, err := s.forker.Fork(ctx, in.ThreadID, hist.Messages[n-1].ID)
		if err != nil {
			return forkPlan{}, false, fmt.Errorf("agui: fork session: %w", err)
		}
		return forkPlan{threadID: newThread, msg: coreUserMessage(in.Messages[n])}, true, nil
	}

	return forkPlan{}, false, nil
}

// commonPrefix returns the length of the shared prefix of the history and
// the input, matching by message id when both sides carry one and by role
// and content otherwise.
func commonPrefix(hist, in []Message) int {
	n := 0
	for n < len(hist) && n < len(in) && sameMessage(hist[n], in[n]) {
		n++
	}
	return n
}

func sameMessage(a, b Message) bool {
	if a.ID != "" && b.ID != "" {
		return a.ID == b.ID && a.Role == b.Role && a.Content == b.Content
	}
	return a.Role == b.Role && a.Content == b.Content
}

// endsBeforeLastAssistant reports whether the history tail after the cut
// still holds the last assistant message.
func endsBeforeLastAssistant(hist []Message, n int) bool {
	for i := len(hist) - 1; i >= 0; i-- {
		if hist[i].Role == RoleAssistant {
			return i >= n
		}
	}
	return false
}
