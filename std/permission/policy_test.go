package permission

import (
	"errors"
	"sync"
	"testing"

	corepermission "github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/types"
)

func quorumApprover(subject string) types.Principal {
	return types.Principal{Tenant: "t1", Subject: subject, Scopes: []string{"approve:deploy"}}
}

func highQuorumEvaluator() *Evaluator {
	policy := TierPolicy(types.RiskHigh, "deploy", true)
	return NewEvaluator(policy, types.RiskHigh, "owner", "requester")
}

func TestApprovalPolicy(t *testing.T) {
	t.Run("permission.approve-scope-required-medium", func(t *testing.T) {
		p := TierPolicy(types.RiskMedium, "send_refund", false)
		ev := NewEvaluator(p, types.RiskMedium, "owner", "op")
		if err := ev.Approve(types.Principal{Subject: "clerk", Scopes: []string{"session:write"}}); !errors.Is(err, corepermission.ErrApproverNotEligible) {
			t.Fatalf("session:write-only approver: got %v, want ErrApproverNotEligible", err)
		}
		if err := ev.Approve(types.Principal{Subject: "owner", Scopes: nil}); err != nil {
			t.Fatalf("owner refused: %v", err)
		}
		other := NewEvaluator(p, types.RiskMedium, "someone_else", "op")
		if err := other.Approve(types.Principal{Subject: "fin", Scopes: []string{"approve:send_refund"}}); err != nil {
			t.Fatalf("approve-scope holder refused: %v", err)
		}
	})

	t.Run("permission.separation-all-tiers", func(t *testing.T) {
		for _, tier := range []types.RiskTier{types.RiskLow, types.RiskMedium, types.RiskHigh} {
			p := corepermission.ApprovalPolicy{Scope: "approve:deploy", SeparateFromOriginator: true}
			ev := NewEvaluator(p, tier, "owner", "requester")
			err := ev.Approve(types.Principal{Subject: "requester", Scopes: []string{"approve:deploy"}})
			if !errors.Is(err, corepermission.ErrApproverNotEligible) {
				t.Fatalf("tier %v: originator approval: got %v, want ErrApproverNotEligible", tier, err)
			}
			if err := ev.Approve(types.Principal{Subject: "other", Scopes: []string{"approve:deploy"}}); err != nil {
				t.Fatalf("tier %v: separate approver refused: %v", tier, err)
			}
			emptyOriginator := NewEvaluator(p, tier, "owner", "")
			err = emptyOriginator.Approve(types.Principal{Subject: "", Scopes: []string{"approve:deploy"}})
			if !errors.Is(err, corepermission.ErrApproverNotEligible) {
				t.Fatalf("tier %v: empty originator and approver: got %v, want ErrApproverNotEligible", tier, err)
			}
		}
	})

	t.Run("permission.quorum-two-approvers", func(t *testing.T) {
		p := TierPolicy(types.RiskHigh, "deploy", true)
		if p.Quorum != 2 {
			t.Fatalf("irreversible high-risk quorum: got %d, want 2", p.Quorum)
		}
		e := NewEvaluator(p, types.RiskHigh, "owner", "op")
		if e.Satisfied() {
			t.Fatal("empty approvals must not satisfy quorum 2")
		}
		first := quorumApprover("alice")
		if err := e.Approve(first); err != nil {
			t.Fatalf("first approval: %v", err)
		}
		if e.Satisfied() {
			t.Fatal("one approval must not satisfy quorum 2")
		}
		if err := e.Approve(first); !errors.Is(err, corepermission.ErrApproverNotEligible) {
			t.Fatalf("repeat approval by same subject: got %v, want ErrApproverNotEligible", err)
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
	})
}

func TestEvaluatorOwnerFallbackRequiresNonEmptySubjects(t *testing.T) {
	p := TierPolicy(types.RiskMedium, "deploy", false)
	emptyOwner := NewEvaluator(p, types.RiskMedium, "", "op")
	if err := emptyOwner.Approve(types.Principal{Subject: ""}); !errors.Is(err, corepermission.ErrApproverNotEligible) {
		t.Fatalf("empty owner and subject: got %v, want ErrApproverNotEligible", err)
	}
	owner := NewEvaluator(p, types.RiskMedium, "owner", "op")
	if err := owner.Approve(types.Principal{Subject: ""}); !errors.Is(err, corepermission.ErrApproverNotEligible) {
		t.Fatalf("empty approver subject: got %v, want ErrApproverNotEligible", err)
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
