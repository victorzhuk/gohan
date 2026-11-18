package httpapi

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/victorzhuk/gohan/adapter/httpapi/gen"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func (a *api) resolveSessionFlow(ctx context.Context, sessionID, body string) (string, error) {
	meta, err := a.stack.Session(ctx, sessionID)
	if err != nil {
		if !errors.Is(err, stores.ErrSessionNotFound) {
			return "", err
		}
		if body == "" {
			return "", types.ErrInputInvalid
		}
		return body, nil
	}
	if meta.Flow != "" {
		if body != "" && body != meta.Flow {
			return "", types.ErrInputInvalid
		}
		return meta.Flow, nil
	}
	if body == "" {
		return "", types.ErrInputInvalid
	}
	return body, nil
}

func (a *api) ListSessions(ctx context.Context, params gen.ListSessionsParams) (gen.ListSessionsRes, error) {
	q := stores.SessionQuery{
		After: params.After.Or(""),
		Limit: params.Limit.Or(25),
	}
	if params.Archived.IsSet() {
		v := params.Archived.Or(false)
		q.Archived = &v
	}
	if params.Control.IsSet() {
		var c stores.SessionControl
		switch params.Control.Or(gen.ListSessionsControlAgent) {
		case gen.ListSessionsControlHandoffRequested:
			c = stores.ControlHandoffRequested
		case gen.ListSessionsControlHuman:
			c = stores.ControlHuman
		default:
			c = stores.ControlAgent
		}
		q.Control = &c
	}
	items, cursor, err := a.stack.Sessions(ctx, q)
	if err != nil {
		return nil, err
	}
	out := make([]gen.SessionMeta, 0, len(items))
	for _, m := range items {
		out = append(out, sessionMetaToGen(m))
	}
	return &gen.SessionList{Sessions: out, NextCursor: cursor}, nil
}

func (a *api) UpdateSession(ctx context.Context, req *gen.SessionPatch, params gen.UpdateSessionParams) (gen.UpdateSessionRes, error) {
	var patch stores.SessionPatch
	if v, ok := req.Title.Get(); ok {
		patch.Title = &v
	}
	if v, ok := req.Archived.Get(); ok {
		patch.Archived = &v
	}
	if v, ok := req.Pinned.Get(); ok {
		patch.Pinned = &v
	}
	if h, ok := req.Handoff.Get(); ok {
		var fields map[string]string
		if err := json.Unmarshal(h.Fields, &fields); err != nil {
			return nil, types.ErrInputInvalid
		}
		patch.Handoff = &types.HandoffContext{Reason: h.Reason, Skill: h.Skill, Fields: fields}
	}
	if err := a.stack.UpdateSession(ctx, params.ID, patch); err != nil {
		return nil, err
	}
	meta, err := a.stack.Session(ctx, params.ID)
	if err != nil {
		return nil, err
	}
	metaOut := sessionMetaToGen(meta)
	return &metaOut, nil
}

func (a *api) DeleteSession(ctx context.Context, params gen.DeleteSessionParams) (gen.DeleteSessionRes, error) {
	if err := a.stack.DeleteSession(ctx, params.ID); err != nil {
		return nil, err
	}
	return &gen.DeleteSessionNoContent{}, nil
}

func (a *api) ForkSession(ctx context.Context, req *gen.ForkSessionReq, params gen.ForkSessionParams) (gen.ForkSessionRes, error) {
	id, err := a.stack.ForkSession(ctx, params.ID, req.UpTo)
	if err != nil {
		return nil, err
	}
	return &gen.ForkSessionCreated{SessionID: id}, nil
}

func (a *api) SetHold(ctx context.Context, req *gen.SetHoldReq, params gen.SetHoldParams) (gen.SetHoldRes, error) {
	hold := req.HoldID
	if err := a.stack.UpdateSession(ctx, params.ID, stores.SessionPatch{Hold: &hold}); err != nil {
		return nil, err
	}
	return &gen.SetHoldNoContent{}, nil
}

func (a *api) ClearHold(ctx context.Context, params gen.ClearHoldParams) (gen.ClearHoldRes, error) {
	empty := ""
	if err := a.stack.UpdateSession(ctx, params.ID, stores.SessionPatch{Hold: &empty}); err != nil {
		return nil, err
	}
	return &gen.ClearHoldNoContent{}, nil
}

func (a *api) PostFeedback(ctx context.Context, req *gen.PostFeedbackReq) (gen.PostFeedbackRes, error) {
	var value any
	if err := json.Unmarshal(req.Value, &value); err != nil {
		return nil, types.ErrInputInvalid
	}
	correction, err := decodeBlocks(req.Correction)
	if err != nil {
		return nil, err
	}
	source := types.Explicit
	if req.Source.Or("") == gen.PostFeedbackReqSourceImplicit {
		source = types.Implicit
	}
	f := stores.Feedback{
		Target: types.FeedbackTarget{
			SessionID: req.SessionID,
			RunID:     req.RunID.Or(""),
			MessageID: req.MessageID.Or(""),
		},
		Name:       req.Name,
		Value:      value,
		Comment:    req.Comment.Or(""),
		Correction: correction,
		Source:     source,
	}
	if err := a.stack.Feedback(ctx, req.SessionID, f); err != nil {
		return nil, err
	}
	return &gen.PostFeedbackNoContent{}, nil
}
