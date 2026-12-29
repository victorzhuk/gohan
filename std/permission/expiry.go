package permission

import (
	"sync"
	"time"

	corepermission "github.com/victorzhuk/gohan/core/permission"
)

const defaultEscalationStep = 5 * time.Minute

// ExpiryOption configures an ExpiryQueue.
type ExpiryOption func(*ExpiryQueue)

// WithEscalationStep sets the delay between escalation tiers. Non-positive
// values keep the default.
func WithEscalationStep(step time.Duration) ExpiryOption {
	return func(q *ExpiryQueue) {
		if step > 0 {
			q.step = step
		}
	}
}

// Waker schedules one expiry callback for a pending approval. The runtime
// supplies the implementation; tests inject a recording fake.
type Waker interface {
	Schedule(token string, at time.Time)
}

// ExpiryVerdict says what a fired token does to its pending call.
type ExpiryVerdict int

const (
	Reject ExpiryVerdict = iota
	Escalate
)

// ExpiryTarget is the re-suspension an escalation produces: the run asks
// again with the next escalation scope eligible.
type ExpiryTarget struct {
	Token    string
	Eligible []string
	At       time.Time
}

// ExpiryQueue tracks pending approvals and resolves each token's verdict
// when its time runs out, per the request's OnExpiry action.
type ExpiryQueue struct {
	waker   Waker
	mu      sync.Mutex
	pending map[string]*pendingExpiry
	step    time.Duration
}

type pendingExpiry struct {
	req       corepermission.ApprovalRequest
	policy    corepermission.ApprovalPolicy
	index     int
	expiresAt time.Time
}

// NewExpiryQueue builds the queue against the injected waker.
func NewExpiryQueue(w Waker, opts ...ExpiryOption) *ExpiryQueue {
	q := &ExpiryQueue{
		waker:   w,
		pending: map[string]*pendingExpiry{},
		step:    defaultEscalationStep,
	}
	for _, opt := range opts {
		opt(q)
	}
	return q
}

// Track arms one pending token; the waker hears the request's own expiry
// time.
func (q *ExpiryQueue) Track(token string, req corepermission.ApprovalRequest, policy corepermission.ApprovalPolicy) {
	q.mu.Lock()
	q.pending[token] = &pendingExpiry{req: req, policy: policy, expiresAt: req.ExpiresAt}
	q.mu.Unlock()
	q.waker.Schedule(token, req.ExpiresAt)
}

// Expire resolves one token the waker fired. RejectOnExpiry rejects the
// pending call; EscalateOnExpiry re-suspends with the next escalation scope
// eligible and arms the waker for the next escalation step. An exhausted
// escalation list rejects. Unknown tokens report false.
func (q *ExpiryQueue) Expire(token string) (ExpiryVerdict, ExpiryTarget, bool) {
	q.mu.Lock()
	p, ok := q.pending[token]
	if !ok {
		q.mu.Unlock()
		return Reject, ExpiryTarget{}, false
	}
	if p.req.OnExpiry == corepermission.EscalateOnExpiry && p.index < len(p.policy.Escalation) {
		scope := p.policy.Escalation[p.index]
		p.index++
		base := p.expiresAt
		if now := time.Now(); now.After(base) {
			base = now
		}
		next := base.Add(q.step)
		p.expiresAt = next
		q.mu.Unlock()
		q.waker.Schedule(token, next)
		return Escalate, ExpiryTarget{Token: token, Eligible: []string{scope}, At: next}, true
	}
	delete(q.pending, token)
	q.mu.Unlock()
	return Reject, ExpiryTarget{}, true
}

// Cancel drops a pending token that will no longer expire.
func (q *ExpiryQueue) Cancel(token string) {
	q.mu.Lock()
	delete(q.pending, token)
	q.mu.Unlock()
}

// Resolve drops a pending token after it settled.
func (q *ExpiryQueue) Resolve(token string) {
	q.mu.Lock()
	delete(q.pending, token)
	q.mu.Unlock()
}
