package gohan

import (
	"testing"

	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
)

// The zero ApprovalVerdict is an approval, so an empty continuation
// consumed on a HumanApproval checkpoint must not release the ask on
// recovery: an undecided input only re-suspends, while a decided approval
// still completes the ask headlessly.
func TestRecoveryUndecidedApprovalStaysSuspended(t *testing.T) {
	t.Run("empty continue reopens the ask", func(t *testing.T) {
		model := &nrrModel{}
		book := &bookTool{}
		note := &nrrNoteTool{}
		stack, conv := nrrStack(t, model, book, note, nil, nil,
			WithRecoveryRuntime("chat", runtime.NewNative()),
			WithApprovalPolicySource(nrrAllowPolicy{}),
		)
		model.reset(nrrBook("c1"))

		token := suspendToken(t, conv)
		consumed, err := stack.stores.Checkpoints.Consume(nrrCtx(), token, stores.ResumeInput{})
		if err != nil {
			t.Fatalf("consume empty continuation: %v", err)
		}
		if err := stack.Recover(nrrCtx(), 10); err != nil {
			t.Fatalf("recover: %v", err)
		}
		if ran := book.ran(); len(ran) != 0 {
			t.Fatalf("undecided continuation executed %v", ran)
		}
		if st := runState(t, stack.stores.Runs, consumed.RunID); st != stores.Suspended {
			t.Fatalf("recovered run state = %v, want Suspended on the reopened ask", st)
		}
	})

	t.Run("decided approval completes the run", func(t *testing.T) {
		model := &nrrModel{}
		book := &bookTool{}
		note := &nrrNoteTool{}
		stack, conv := nrrStack(t, model, book, note, nil, nil,
			WithRecoveryRuntime("chat", runtime.NewNative()),
			WithApprovalPolicySource(nrrAllowPolicy{}),
		)
		model.reset(nrrBook("c1"))

		token := suspendToken(t, conv)
		decided := stores.ResumeInput{Verdict: stores.VerdictApprove, Approver: &nrrOwner}
		consumed, err := stack.stores.Checkpoints.Consume(nrrCtx(), token, decided)
		if err != nil {
			t.Fatalf("consume approval: %v", err)
		}
		if err := stack.Recover(nrrCtx(), 10); err != nil {
			t.Fatalf("recover: %v", err)
		}
		if ran := book.ran(); len(ran) != 1 || ran[0] != "c1" {
			t.Fatalf("book executions after decided approval: %v, want [c1] once", ran)
		}
		if st := runState(t, stack.stores.Runs, consumed.RunID); st != stores.Finished {
			t.Fatalf("recovered run state = %v, want Finished", st)
		}
	})
}
