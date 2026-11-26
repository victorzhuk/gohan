package gohan

import (
	"context"
	"errors"
	"iter"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// errBoom stands for the store failure an admission path must propagate.
var errBoom = errors.New("boom")

// sessionGuard counts history reads and records the last owner lookup.
type sessionGuard struct {
	*stores.MemorySessionLog
	loads int
	owner string
}

func (g *sessionGuard) Load(ctx context.Context, sessionID string) (stores.History, error) {
	g.loads++
	return g.MemorySessionLog.Load(ctx, sessionID)
}

func (g *sessionGuard) Owner(ctx context.Context, sessionID string) (types.SessionOwner, error) {
	g.owner = sessionID
	return g.MemorySessionLog.Owner(ctx, sessionID)
}

// checkpointGuard counts checkpoint payload reads.
type checkpointGuard struct {
	*stores.MemoryCheckpoints
	pending int
}

func (g *checkpointGuard) PendingInput(ctx context.Context, runID string) (stores.Checkpoint, stores.ResumeInput, error) {
	g.pending++
	return g.MemoryCheckpoints.PendingInput(ctx, runID)
}

// eventGuard counts event log reads.
type eventGuard struct {
	*stores.MemoryEventLog
	reads int
}

func (g *eventGuard) Read(ctx context.Context, runID string, afterSeq int64) iter.Seq2[stores.Event, error] {
	g.reads++
	return g.MemoryEventLog.Read(ctx, runID, afterSeq)
}

// ownerFailLog fails every owner read and counts nothing else.
type ownerFailLog struct {
	*stores.MemorySessionLog
	err error
}

func (l ownerFailLog) Owner(context.Context, string) (types.SessionOwner, error) {
	return types.SessionOwner{}, l.err
}

// logNoOwner hides the owner read a SessionLog may carry.
type logNoOwner struct{ stores.SessionLog }

// runsNoByID hides the by-id read a Runs store may carry.
type runsNoByID struct{ stores.Runs }

// runsByIDFunc replaces the by-id read.
type runsByIDFunc struct {
	stores.Runs
	byID func(ctx context.Context, runID string) (stores.Run, error)
}

func (r runsByIDFunc) ByID(ctx context.Context, runID string) (stores.Run, error) {
	return r.byID(ctx, runID)
}

// countingFeedback counts store writes.
type countingFeedback struct {
	*stores.MemoryFeedback
	puts int
}

func (c *countingFeedback) PutFeedback(ctx context.Context, f stores.Feedback) (int64, error) {
	c.puts++
	return c.MemoryFeedback.PutFeedback(ctx, f)
}
