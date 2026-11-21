package permission

import (
	"sync"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func quorumApprover(subject string) types.Principal {
	return types.Principal{Tenant: "t1", Subject: subject, Scopes: []string{"approve:deploy"}}
}

func highQuorumEvaluator() *Evaluator {
	policy := TierPolicy(types.RiskHigh, "deploy", true)
	return NewEvaluator(policy, types.RiskHigh, "owner", "requester")
}

func TestQuorumNeedsEveryDistinctVote(t *testing.T) {
	e := highQuorumEvaluator()
	if e.Satisfied() {
		t.Fatal("empty approvals must not satisfy quorum 2")
	}
	if err := e.Approve(quorumApprover("alice")); err != nil {
		t.Fatalf("first approval: %v", err)
	}
	if e.Satisfied() {
		t.Fatal("one approval must not satisfy quorum 2")
	}
	if err := e.Approve(quorumApprover("alice")); err == nil {
		t.Fatal("a repeated vote must refuse as already counted")
	}
	if e.Satisfied() {
		t.Fatal("the refused repeat vote must not count toward the quorum")
	}
	if err := e.Approve(quorumApprover("bob")); err != nil {
		t.Fatalf("second approval: %v", err)
	}
	if !e.Satisfied() {
		t.Fatal("two distinct approvals must satisfy quorum 2")
	}
}

func TestConcurrentApprovalsMeetQuorum(t *testing.T) {
	for attempt := range 50 {
		e := highQuorumEvaluator()
		var wg sync.WaitGroup
		wg.Add(3)
		errs := make([]error, 2)
		for i, subject := range []string{"alice", "bob"} {
			go func(i int, subject string) {
				defer wg.Done()
				errs[i] = e.Approve(quorumApprover(subject))
			}(i, subject)
		}
		go func() {
			defer wg.Done()
			for range 20 {
				_ = e.Satisfied()
			}
		}()
		wg.Wait()
		for i, err := range errs {
			if err != nil {
				t.Fatalf("attempt %d: approver %d refused: %v", attempt, i, err)
			}
		}
		if !e.Satisfied() {
			t.Fatalf("attempt %d: quorum 2 unmet with both votes recorded (lost update)", attempt)
		}
	}
}
