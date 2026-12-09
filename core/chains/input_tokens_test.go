package chains

import (
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestInputTokensLedger(t *testing.T) {
	pricing := types.Pricing{Input: 0.01, Output: 0.02}

	t.Run("limits.input-tokens.chat-charge", func(t *testing.T) {
		st := NewLimitsState()
		if st.InputTokens() != 0 {
			t.Fatalf("fresh ledger input tokens = %d, want 0", st.InputTokens())
		}
		st.Charge(types.Usage{InputTokens: 40, OutputTokens: 10}, pricing)
		if got := st.InputTokens(); got != 40 {
			t.Fatalf("input tokens = %d, want 40", got)
		}
		if got := st.Tokens(); got != 50 {
			t.Fatalf("total tokens = %d, want 50", got)
		}
		if got := st.Snapshot().InputTokens; got != 40 {
			t.Fatalf("snapshot input tokens = %d, want 40", got)
		}
	})

	t.Run("limits.input-tokens.branch-starts-zero", func(t *testing.T) {
		st := NewLimitsState()
		st.Charge(types.Usage{InputTokens: 40, OutputTokens: 10}, pricing)
		kid := st.Branch()
		if got := kid.InputTokens(); got != 0 {
			t.Fatalf("branch input tokens = %d, want 0", got)
		}
		if got := st.InputTokens(); got != 40 {
			t.Fatalf("parent input tokens = %d, want 40", got)
		}
		kid.Charge(types.Usage{InputTokens: 25, OutputTokens: 5}, pricing)
		if got := kid.InputTokens(); got != 25 {
			t.Fatalf("branch input tokens after charge = %d, want 25", got)
		}
		if got := kid.Tokens(); got != 30 {
			t.Fatalf("branch total tokens after charge = %d, want 30", got)
		}
		if got := st.InputTokens(); got != 40 {
			t.Fatalf("parent input tokens after branch charge = %d, want 40", got)
		}
	})

	t.Run("limits.input-tokens.accumulate", func(t *testing.T) {
		st := NewLimitsState()
		st.Charge(types.Usage{InputTokens: 40, OutputTokens: 10}, pricing)
		st.Charge(types.Usage{InputTokens: 8}, pricing)
		if got := st.InputTokens(); got != 48 {
			t.Fatalf("input tokens = %d, want 48", got)
		}
		if got := st.Tokens(); got != 58 {
			t.Fatalf("total tokens = %d, want 58", got)
		}
		if got := st.Snapshot().InputTokens; got != 48 {
			t.Fatalf("snapshot input tokens = %d, want 48", got)
		}
	})
}
