package permission

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	corepermission "github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/types"
)

type fakeWaker struct {
	schedules []schedule
}

type schedule struct {
	token string
	at    time.Time
}

func (w *fakeWaker) Schedule(token string, at time.Time) {
	w.schedules = append(w.schedules, schedule{token, at})
}

func expiryRequest(action corepermission.ExpiryAction) corepermission.ApprovalRequest {
	return corepermission.ApprovalRequest{
		Tool:      types.ToolSpec{Name: "send_refund", Risk: types.RiskMedium},
		Risk:      types.RiskMedium,
		ExpiresAt: time.Now().Add(time.Hour),
		OnExpiry:  action,
	}
}

func TestApprovalQueue(t *testing.T) {
	t.Run("permission.expiry-default", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := &fakeWaker{}
			q := NewExpiryQueue(w)
			req := expiryRequest(corepermission.RejectOnExpiry)
			q.Track("tok1", req, corepermission.ApprovalPolicy{})
			if len(w.schedules) != 1 || !w.schedules[0].at.Equal(req.ExpiresAt) {
				t.Fatalf("waker schedule: %+v, want token tok1 at %v", w.schedules, req.ExpiresAt)
			}
			time.Sleep(time.Hour)
			verdict, _, ok := q.Expire("tok1")
			if !ok || verdict != Reject {
				t.Fatalf("expired RejectOnExpiry token: verdict=%v ok=%v, want Reject", verdict, ok)
			}
		})
	})

	t.Run("permission.escalation-targets", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := &fakeWaker{}
			q := NewExpiryQueue(w)
			req := expiryRequest(corepermission.EscalateOnExpiry)
			policy := corepermission.ApprovalPolicy{Escalation: []string{"approve:refunds", "approve:finance-lead"}}
			q.Track("tok1", req, policy)

			verdict, target, ok := q.Expire("tok1")
			if !ok || verdict != Escalate {
				t.Fatalf("escalating token: verdict=%v ok=%v, want Escalate", verdict, ok)
			}
			if len(target.Eligible) != 1 || target.Eligible[0] != "approve:refunds" {
				t.Fatalf("first target: %+v, want [approve:refunds]", target.Eligible)
			}
			if n := len(w.schedules); n != 2 {
				t.Fatalf("waker heard %d schedules, want 2", n)
			}

			verdict, target, _ = q.Expire("tok1")
			if verdict != Escalate || target.Eligible[0] != "approve:finance-lead" {
				t.Fatalf("second target: verdict=%v eligible=%v, want approve:finance-lead", verdict, target.Eligible)
			}

			verdict, _, _ = q.Expire("tok1")
			if verdict != Reject {
				t.Fatalf("exhausted escalation list: verdict=%v, want Reject", verdict)
			}
		})
	})

	t.Run("permission.queue-flood", func(t *testing.T) {
		l := NewPendingLimiter(2)
		if err := l.Add("op", "acme"); err != nil {
			t.Fatalf("first pending: %v", err)
		}
		if err := l.Add("op", "acme"); err != nil {
			t.Fatalf("second pending: %v", err)
		}
		err := l.Add("op", "acme")
		var limit *types.LimitExceededError
		if !errors.As(err, &limit) || limit.Limit != "pending_approvals" {
			t.Fatalf("further ask: got %v, want *LimitExceededError{pending_approvals}", err)
		}
		if err := l.Add("peer", "acme"); err != nil {
			t.Fatalf("other subject capped too: %v", err)
		}
		if err := l.Add("op", "globex"); err != nil {
			t.Fatalf("other tenant capped too: %v", err)
		}
		l.Release("op", "acme")
		if err := l.Add("op", "acme"); err != nil {
			t.Fatalf("released slot not reusable: %v", err)
		}
	})
}

type lockedWaker struct {
	mu        sync.Mutex
	schedules []schedule
}

func (w *lockedWaker) Schedule(token string, at time.Time) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.schedules = append(w.schedules, schedule{token, at})
}

func TestExpiryQueueEscalationStep(t *testing.T) {
	policy := corepermission.ApprovalPolicy{Escalation: []string{"approve:refunds", "approve:finance-lead"}}

	t.Run("default", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := &fakeWaker{}
			q := NewExpiryQueue(w)
			req := expiryRequest(corepermission.EscalateOnExpiry)
			q.Track("tok", req, policy)
			verdict, target, ok := q.Expire("tok")
			if !ok || verdict != Escalate {
				t.Fatalf("verdict=%v ok=%v, want Escalate", verdict, ok)
			}
			wantAt := req.ExpiresAt.Add(defaultEscalationStep)
			if !target.At.Equal(wantAt) || !w.schedules[1].at.Equal(wantAt) {
				t.Fatalf("next schedule: target=%v waker=%v, want %v", target.At, w.schedules[1].at, wantAt)
			}
		})
	})

	t.Run("late-fire", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := &fakeWaker{}
			q := NewExpiryQueue(w)
			req := expiryRequest(corepermission.EscalateOnExpiry)
			req.ExpiresAt = time.Now().Add(-time.Minute)
			q.Track("tok", req, policy)
			_, target, ok := q.Expire("tok")
			if !ok {
				t.Fatal("late expiry not found")
			}
			wantAt := time.Now().Add(defaultEscalationStep)
			if !target.At.Equal(wantAt) || !target.At.After(time.Now()) {
				t.Fatalf("late-fire target at %v, want %v strictly after now", target.At, wantAt)
			}
		})
	})

	t.Run("custom", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := &fakeWaker{}
			q := NewExpiryQueue(w, WithEscalationStep(30*time.Second))
			req := expiryRequest(corepermission.EscalateOnExpiry)
			q.Track("tok", req, policy)
			_, target, _ := q.Expire("tok")
			wantAt := req.ExpiresAt.Add(30 * time.Second)
			if !target.At.Equal(wantAt) {
				t.Fatalf("custom step target at %v, want %v", target.At, wantAt)
			}
		})
	})

	t.Run("non-positive", func(t *testing.T) {
		for _, step := range []time.Duration{0, -time.Second} {
			synctest.Test(t, func(t *testing.T) {
				w := &fakeWaker{}
				q := NewExpiryQueue(w, WithEscalationStep(step))
				req := expiryRequest(corepermission.EscalateOnExpiry)
				q.Track("tok", req, policy)
				_, target, _ := q.Expire("tok")
				wantAt := req.ExpiresAt.Add(defaultEscalationStep)
				if !target.At.Equal(wantAt) {
					t.Fatalf("step %v: target at %v, want default %v", step, target.At, wantAt)
				}
			})
		}
	})

	t.Run("advances", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := &fakeWaker{}
			q := NewExpiryQueue(w)
			req := expiryRequest(corepermission.EscalateOnExpiry)
			q.Track("tok", req, policy)
			_, first, ok := q.Expire("tok")
			if !ok {
				t.Fatal("first escalation missing")
			}
			_, second, ok := q.Expire("tok")
			if !ok {
				t.Fatal("second escalation missing")
			}
			wantAt := first.At.Add(defaultEscalationStep)
			if !second.At.Equal(wantAt) {
				t.Fatalf("second escalation at %v, want %v", second.At, wantAt)
			}
		})
	})
}

func TestExpiryQueueConcurrentAccess(t *testing.T) {
	w := &lockedWaker{}
	q := NewExpiryQueue(w)
	req := expiryRequest(corepermission.EscalateOnExpiry)
	policy := corepermission.ApprovalPolicy{Escalation: []string{"approve:refunds", "approve:finance-lead"}}
	var wg sync.WaitGroup
	for i := range 16 {
		token := fmt.Sprintf("tok-%d", i)
		wg.Add(4)
		go func() { defer wg.Done(); q.Track(token, req, policy) }()
		go func() { defer wg.Done(); q.Expire(token) }()
		go func() { defer wg.Done(); q.Cancel(token) }()
		go func() { defer wg.Done(); q.Resolve(token) }()
	}
	wg.Wait()
}

func TestExpiryQueueDrop(t *testing.T) {
	w := &fakeWaker{}
	q := NewExpiryQueue(w)
	req := expiryRequest(corepermission.RejectOnExpiry)
	q.Track("cancel", req, corepermission.ApprovalPolicy{})
	q.Cancel("cancel")
	if _, _, ok := q.Expire("cancel"); ok {
		t.Fatal("cancelled token still expires")
	}
	q.Track("resolve", req, corepermission.ApprovalPolicy{})
	q.Resolve("resolve")
	if _, _, ok := q.Expire("resolve"); ok {
		t.Fatal("resolved token still expires")
	}
	q.Cancel("missing")
	q.Resolve("missing")
	if len(q.pending) != 0 {
		t.Fatalf("pending entries left: %d", len(q.pending))
	}
	if len(w.schedules) != 2 {
		t.Fatalf("waker heard %d schedules, want 2", len(w.schedules))
	}
}
