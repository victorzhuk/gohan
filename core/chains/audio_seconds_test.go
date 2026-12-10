package chains

import (
	"context"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestAudioSecondsLedger(t *testing.T) {
	price := 0.001
	pricing := types.Pricing{Input: 0.01, Output: 0.02, AudioSecond: price}

	st := NewLimitsState()
	if got := st.Snapshot().AudioSeconds; got != 0 {
		t.Fatalf("fresh ledger audio seconds = %v, want 0", got)
	}

	st.Charge(types.Usage{AudioSeconds: 12.5}, pricing)
	st.Charge(types.Usage{AudioSeconds: 3.5}, pricing)
	if got := st.Snapshot().AudioSeconds; got != 16 {
		t.Fatalf("audio seconds = %v, want 16", got)
	}
	want := 12.5*price + 3.5*price
	if got := st.Snapshot().Cost; got != want {
		t.Fatalf("cost = %v, want %v", got, want)
	}

	st.SettleUsage(context.Background(), "speech-1", types.Usage{AudioSeconds: 2}, pricing, true)
	if got := st.Snapshot().AudioSeconds; got != 18 {
		t.Fatalf("audio seconds after settlement = %v, want 18", got)
	}
	want += 2 * price
	if got := st.Snapshot().Cost; got != want {
		t.Fatalf("cost after settlement = %v, want %v", got, want)
	}

	silent := NewLimitsState()
	silent.Charge(types.Usage{InputTokens: 10, OutputTokens: 5}, pricing)
	if got := silent.Snapshot().AudioSeconds; got != 0 {
		t.Fatalf("audio seconds without audio usage = %v, want 0", got)
	}
	if got := silent.Snapshot().Cost; got != 10*0.01+5*0.02 {
		t.Fatalf("cost without audio usage = %v, want %v", got, 10*0.01+5*0.02)
	}
}
