package route

import (
	"context"
	"sync"
)

type hedgeClaimKey struct{}

// hedgeSide distinguishes the two branches of one hedged call.
type hedgeSide int

const (
	hedgePrimary hedgeSide = iota + 1
	hedgeSecondary
)

// hedgeClaims is one hedged call's shared ownership state: for each
// endpoint name, the branch that holds the live claim. A branch claims an
// endpoint before its provider entry and keeps the claim until the
// endpoint's iterator exits, so a same-endpoint claim is never live in
// both branches at once.
type hedgeClaims struct {
	mu     sync.Mutex
	heldBy map[string]hedgeSide
}

// hedgeBranch is one branch's view of its call's ownership state.
type hedgeBranch struct {
	claims *hedgeClaims
	side   hedgeSide
}

// HedgeBranches returns the primary's and the secondary's contexts for one
// hedged call. They share one ownership state, so ClaimHedgeEndpoint on
// one branch refuses an endpoint any branch — the other one or its own —
// holds live. Calls outside these contexts are unaffected.
func HedgeBranches(ctx context.Context) (primary, secondary context.Context) {
	claims := &hedgeClaims{heldBy: make(map[string]hedgeSide)}
	primary = context.WithValue(ctx, hedgeClaimKey{}, &hedgeBranch{claims: claims, side: hedgePrimary})
	secondary = context.WithValue(ctx, hedgeClaimKey{}, &hedgeBranch{claims: claims, side: hedgeSecondary})
	return primary, secondary
}

// ClaimHedgeEndpoint claims exclusive provider entry for one endpoint on
// the caller's branch. The check and the set are atomic: when any branch
// holds a live claim for the name — including the caller's own — it
// reports (nil, false), and the caller skips the endpoint without
// recording a failure; the claimant stays eligible to win. Without a
// hedge coordination context it returns (nil, true): there is nothing to
// coordinate and nothing to release. When ok is true the release function
// is never nil; it frees the caller's own claim and may be called more
// than once.
func ClaimHedgeEndpoint(ctx context.Context, name string) (release func(), ok bool) {
	b, _ := ctx.Value(hedgeClaimKey{}).(*hedgeBranch)
	if b == nil {
		return nil, true
	}
	b.claims.mu.Lock()
	defer b.claims.mu.Unlock()
	if _, live := b.claims.heldBy[name]; live {
		return nil, false
	}
	b.claims.heldBy[name] = b.side
	var done bool
	return func() {
		b.claims.mu.Lock()
		defer b.claims.mu.Unlock()
		if done {
			return
		}
		done = true
		if holder, live := b.claims.heldBy[name]; live && holder == b.side {
			delete(b.claims.heldBy, name)
		}
	}, true
}
