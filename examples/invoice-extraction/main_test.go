package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
)

func TestInvoiceExtractionOffline(t *testing.T) {
	ctx := context.Background()

	t.Run("fidelity-matrix-allowdrop", func(t *testing.T) {
		spec := func(allowDrop bool) gohan.NativeSpec {
			req := gohan.FlowRequest{
				Name:   flowName,
				Blocks: []types.BlockKind{types.KindFile},
			}
			if allowDrop {
				req.AllowDrop = []types.BlockKind{types.KindFile}
			}
			return gohan.NativeSpec{
				Request:  req,
				Profile:  "paper",
				Assemble: assembleHistory,
			}
		}
		dropper := answerModel(fixtureProfile("paper", types.Dropped), types.DeltaText, fixtureInvoiceText)
		_, err := gohan.Build(append(std.Defaults(),
			gohan.WithModels(dropper),
			gohan.WithLimitBaseline(types.BatchLimits),
			gohan.WithNativeAgent(spec(false)),
		)...)
		if !errors.Is(err, gohan.ErrFidelityDropped) {
			t.Fatalf("build with a Dropped File and no AllowDrop = %v, want ErrFidelityDropped", err)
		}
		if !strings.Contains(err.Error(), `"file"`) {
			t.Fatalf("build error %q does not name the dropped kind", err)
		}
		if _, err := gohan.Build(append(std.Defaults(),
			gohan.WithModels(dropper),
			gohan.WithLimitBaseline(types.BatchLimits),
			gohan.WithNativeAgent(spec(true)),
		)...); err != nil {
			t.Fatalf("build with AllowDrop(File) = %v, want the flow admitted", err)
		}
		carrier := answerModel(fixtureProfile("paper", types.Preserved), types.DeltaText, fixtureInvoiceText)
		if _, err := gohan.Build(append(std.Defaults(),
			gohan.WithModels(carrier),
			gohan.WithLimitBaseline(types.BatchLimits),
			gohan.WithNativeAgent(spec(false)),
		)...); err != nil {
			t.Fatalf("build with File Preserved = %v, want the flow admitted", err)
		}
	})

	t.Run("structured-output-modes", func(t *testing.T) {
		cm := answerModel(constrainedProfile(), types.DeltaText, fixtureInvoiceText)
		inv, err := extractInvoice(ctx, cm)
		if err != nil {
			t.Fatalf("constrained Invoke: %v", err)
		}
		if inv.ID != fixtureInvoiceID || inv.Total != 1495 || len(inv.Lines) != 1 || inv.Lines[0].Qty != 40 {
			t.Fatalf("constrained result = %+v, want the fixture invoice", inv)
		}
		if len(cm.requests) != 1 {
			t.Fatalf("constrained model calls = %d, want one call with no repair turn", len(cm.requests))
		}
		req := cm.requests[0]
		if len(req.Options.ResponseSchema) == 0 {
			t.Error("the constrained request carried no derived schema")
		}
		if !bytes.Contains(req.Options.ResponseSchema, []byte(`"strict":true`)) {
			t.Errorf("the constrained schema %s carries no strict marker", req.Options.ResponseSchema)
		}
		if len(req.Tools) != 0 {
			t.Errorf("the constrained request offered %d tools, want none", len(req.Tools))
		}

		fm := answerModel(fallbackProfile(), types.DeltaToolArgs,
			`{"invoice_id":"INV-2026-0042"`, fixtureInvoiceText)
		inv, err = extractInvoice(ctx, fm)
		if err != nil {
			t.Fatalf("fallback Invoke: %v", err)
		}
		if inv.ID != fixtureInvoiceID || inv.Total != 1495 {
			t.Fatalf("fallback result = %+v, want the repaired fixture invoice", inv)
		}
		if len(fm.requests) != 2 {
			t.Fatalf("fallback model calls = %d, want the one repair turn", len(fm.requests))
		}
		first := fm.requests[0]
		if len(first.Tools) != 1 || first.Tools[0].Name != "gohan_respond" || len(first.Tools[0].Schema) == 0 {
			t.Fatalf("fallback tools = %+v, want gohan_respond carrying the derived schema", first.Tools)
		}
		if len(first.Options.ResponseSchema) != 0 {
			t.Errorf("the fallback request carried ResponseSchema, want none")
		}
		sawUse, sawFailedResult := false, false
		for _, m := range fm.requests[1].Messages {
			for _, b := range m.Blocks {
				switch v := b.(type) {
				case types.ToolUse:
					if v.Name == "gohan_respond" {
						sawUse = true
					}
				case types.ToolResult:
					if v.Error != nil && v.Error.Kind == types.Retryable {
						sawFailedResult = true
					}
				}
			}
		}
		if !sawUse || !sawFailedResult {
			t.Fatalf("repair request lacks the gohan_respond use (%v) or its retryable failure result (%v)", sawUse, sawFailedResult)
		}

		xm := answerModel(fallbackProfile(), types.DeltaToolArgs,
			`{"invoice_id":"INV-2026-0042"`, `{"invoice_id":"INV-2026-0042"`)
		inv, err = extractInvoice(ctx, xm)
		if !errors.Is(err, types.ErrStructuredOutput) {
			t.Fatalf("unrepaired Invoke = %v, want ErrStructuredOutput", err)
		}
		if inv.ID != "" {
			t.Fatalf("unrepaired result = %+v, want the zero value refused", inv)
		}
	})

	t.Run("journal-reserve-complete-replay", func(t *testing.T) {
		rep, err := composeBatchReplay(ctx)
		if err != nil {
			t.Fatalf("composeBatchReplay: %v", err)
		}
		if rep.ERPWrites != 1 {
			t.Fatalf("ERP writes = %d, want the booking applied once", rep.ERPWrites)
		}
		if rep.FirstBooking == "" || rep.FirstBooking != rep.ReplayBooking {
			t.Fatalf("replay booking %q differs from the recorded booking %q", rep.ReplayBooking, rep.FirstBooking)
		}
		if len(rep.Entries) != 1 {
			t.Fatalf("journal holds %d entries for the booking fingerprint, want the one completed entry", len(rep.Entries))
		}
		if rep.Entries[0].State != stores.Completed {
			t.Fatalf("journal entry state %v, want Completed", rep.Entries[0].State)
		}
	})

	t.Run("awaiting-batch-suspension", func(t *testing.T) {
		rep, err := composeNightlyBatch(ctx)
		if err != nil {
			t.Fatalf("composeNightlyBatch: %v", err)
		}
		if rep.Suspension.Reason != types.AwaitingBatch || rep.Suspension.Token == "" {
			t.Fatalf("suspension = %+v, want AwaitingBatch with a resume token", rep.Suspension)
		}
		if rep.Checkpoint.SessionID != batchSession || rep.Checkpoint.Flow != flowName || rep.Checkpoint.Reason != types.AwaitingBatch {
			t.Fatalf("checkpoint = %+v, want the suspended batch run persisted", rep.Checkpoint)
		}
		if rep.ERPWrites != 1 || rep.Booking == "" {
			t.Fatalf("resumed run wrote the ERP %d times with booking %q, want one post-resume booking", rep.ERPWrites, rep.Booking)
		}
		if rep.Booked.Ref == "" || rep.Booked.Cents != invoiceCents(fixtureInvoice().Total) {
			t.Fatalf("ERP booked %+v for %s: want the fixture invoice total of %d cents", rep.Booked, fixtureInvoiceID, invoiceCents(fixtureInvoice().Total))
		}
		if want := readBackText(fixtureInvoiceID, rep.Booked); rep.ReadBack != want {
			t.Fatalf("ERP read-back %q: want the booked reference and total in %q", rep.ReadBack, want)
		}
		if !rep.TokenConsumed {
			t.Fatal("the resume token stayed pending: want it consumed after the resume")
		}
	})
}
