package gohan

import (
	"context"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// titleCostFeature is the cost tag the title child run carries. The bound
// generator repeats it on the request metadata it sends, so the run row and
// the model request agree on the feature.
const titleCostFeature = "title"

// titleSessionSuffix names the child session the title run records. Session
// ids may not carry a slash, so the suffix stands in for one.
const titleSessionSuffix = "#title"

// TitleFunc generates one session title over the flattened conversation
// blocks. It owns the model-facing request; core only times the call inside
// the title child run.
type TitleFunc func(ctx context.Context, blocks []types.Block) (string, error)

// TitleHook resolves the title profile and binds the generator at Build:
// requested is the explicit WithTitleProfile choice (empty when unset) and
// profiles is the borrowed, read-only set of configured profiles. It returns
// the profile the title runs on together with the bound generator, stored
// separately on the stack, or ("", nil) when no profile applies. An explicit
// name wins even when the profile set does not know it, so an unknown choice
// never fails Build. Without a hook no title child run starts.
type TitleHook func(stack *Stack, requested string, profiles map[string]types.ModelProfile) (profile string, generate TitleFunc)

// maybeTitle starts the title child run after the first Done of a
// session's first primary run. The claim and eligibility checks run in the
// caller's context; the generation runs detached, so it never delays the
// primary Done.
func (c *conversation) maybeTitle(ctx context.Context, sessionID string) {
	if c.titleGenerate == nil {
		return
	}
	if !c.claimTitle(sessionID) {
		return
	}
	pending, err := c.titlePending(ctx, sessionID)
	if err != nil || !pending {
		c.releaseTitle(sessionID)
		return
	}
	go c.generateTitle(context.WithoutCancel(ctx), sessionID)
}

// claimTitle atomically claims this process's one title attempt for the
// session: a separate pending check and mark could both win.
func (c *conversation) claimTitle(sessionID string) bool {
	c.titleMu.Lock()
	defer c.titleMu.Unlock()
	if c.titled[sessionID] {
		return false
	}
	if c.titled == nil {
		c.titled = map[string]bool{}
	}
	c.titled[sessionID] = true
	return true
}

// releaseTitle gives back a claim whose eligibility check refused it, so a
// later run of the same session can still title it.
func (c *conversation) releaseTitle(sessionID string) {
	c.titleMu.Lock()
	defer c.titleMu.Unlock()
	delete(c.titled, sessionID)
}

// titlePending reports whether the session is a primary still awaiting its
// first title: no title, not locked, and never generated here.
func (c *conversation) titlePending(ctx context.Context, sessionID string) (bool, error) {
	idx, ok := c.log.(stores.SessionIndex)
	if !ok {
		return false, nil
	}
	ownerFinder, ok := c.log.(interface {
		Owner(ctx context.Context, sessionID string) (types.SessionOwner, error)
	})
	if !ok {
		return false, nil
	}
	owner, err := ownerFinder.Owner(ctx, sessionID)
	if err != nil {
		return false, err
	}
	metas, _, err := idx.Sessions(ctx, owner, stores.SessionQuery{Kinds: []stores.SessionKind{stores.SessionPrimary}})
	if err != nil {
		return false, err
	}
	for _, m := range metas {
		if m.ID != sessionID {
			continue
		}
		return m.Title == "" && !m.TitleLocked && m.Kind == stores.SessionPrimary, nil
	}
	return false, nil
}

// generateTitle runs one governed child run of the primary run it titles
// and writes the result through the log's conditional generated-title
// surface: the write locks the title only while it is still empty and
// unlocked, so a rename always wins and a session is titled at most once.
// The claim is released on every exit, so a later run of the same session
// can attempt the title again.
func (c *conversation) generateTitle(ctx context.Context, sessionID string) {
	defer c.releaseTitle(sessionID)
	runID, err := newRunID()
	if err != nil {
		return
	}
	info := ChildRunInfo(ctx, runID)
	info.SessionID = sessionID + titleSessionSuffix
	info.CostTags = types.CostTags{Feature: titleCostFeature}
	ctx = types.WithRunInfo(ctx, info)
	var lease stores.Lease
	if c.runs != nil {
		if lease, err = c.runs.Start(ctx, RunRow(info), stores.LeaseTTL); err != nil {
			return
		}
	}
	c.linkTitleSession(ctx, sessionID)
	h, err := c.load(ctx, sessionID)
	if err != nil {
		c.finishTitleRun(ctx, lease, stores.Failed)
		return
	}
	blocks := titleInput(h.Messages)
	if len(blocks) == 0 {
		c.finishTitleRun(ctx, lease, stores.Finished)
		return
	}
	title, err := c.titleGenerate(ctx, blocks)
	if err != nil || title == "" {
		c.finishTitleRun(ctx, lease, stores.Failed)
		return
	}
	// A refused write records nothing: the rename that committed during
	// generation stays. A log without the surface keeps no generated title.
	if setter, ok := c.log.(stores.SessionTitleSetter); ok {
		if _, err := setter.SetGeneratedTitle(ctx, sessionID, title); err != nil {
			recordDroppedWrite(ctx, c.telemetry, "title write", runID, sessionID, err)
		}
	}
	c.finishTitleRun(ctx, lease, stores.Finished)
}

// linkTitleSession records the title run's child session and links it to
// the session it titles, so the child hides from the default listing and
// follows the parent's delete cascade.
func (c *conversation) linkTitleSession(ctx context.Context, parentID string) {
	childID := parentID + titleSessionSuffix
	if _, err := c.log.Append(ctx, childID, 0); err != nil {
		recordDroppedWrite(ctx, c.telemetry, "title session append", "", childID, err)
		return
	}
	linker, ok := c.log.(interface {
		Link(ctx context.Context, parentID, childID string, kind stores.SessionKind) error
	})
	if !ok {
		return
	}
	if err := linker.Link(ctx, parentID, childID, stores.SessionChild); err != nil {
		recordDroppedWrite(ctx, c.telemetry, "title session link", "", childID, err)
	}
}

// finishTitleRun closes the title run's row when the conversation drives a
// runs store; a test conversation without one has nothing to close.
func (c *conversation) finishTitleRun(ctx context.Context, lease stores.Lease, state stores.RunState) {
	if c.runs == nil {
		return
	}
	if err := c.runs.Finish(ctx, lease, state, nil, ""); err != nil {
		recordDroppedWrite(ctx, c.telemetry, "title run finish", lease.RunID, "", err)
	}
}

// titleInput flattens the conversation into the blocks the generator reads.
func titleInput(msgs []types.Message) []types.Block {
	var out []types.Block
	for _, m := range msgs {
		out = append(out, m.Blocks...)
	}
	return out
}
