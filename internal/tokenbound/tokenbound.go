// Package tokenbound holds the context seam under which the subflow call
// boundary carries the root's tree token bound. core sets it on a child
// call's context; the limit steps and the run builders read it and raise
// only RunLimits.MaxTotalTokens, so no other field of a calling flow's
// limits crosses the boundary. A context without the seam leaves the
// resolved limits alone.
package tokenbound

import "context"

// key identifies the tree token bound in a context.
type key struct{}

// With returns ctx carrying the tree token bound. A bound at or below
// zero adds nothing: zero stays unbounded and never inherits.
func With(ctx context.Context, bound int) context.Context {
	if bound <= 0 {
		return ctx
	}
	return context.WithValue(ctx, key{}, bound)
}

// Bound reports the tree token bound the context carries and whether a
// positive one is set.
func Bound(ctx context.Context) (int, bool) {
	bound, ok := ctx.Value(key{}).(int)
	return bound, ok && bound > 0
}
