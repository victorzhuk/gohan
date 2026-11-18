package httpapi

import (
	"context"
	"errors"

	"github.com/victorzhuk/gohan/adapter/httpapi/gen"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
)

func (a *api) sessionController(ctx context.Context, sessionID string) (gohan.SessionController, error) {
	meta, err := a.stack.Session(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	conv, err := a.stack.Conversation(meta.Flow)
	if err != nil {
		return nil, err
	}
	sc, ok := conv.(gohan.SessionController)
	if !ok {
		return nil, errors.New("httpapi: flow does not support session control")
	}
	return sc, nil
}

func (a *api) TakeOver(ctx context.Context, req *gen.TakeOverReq, params gen.TakeOverParams) (gen.TakeOverRes, error) {
	sc, err := a.sessionController(ctx, params.ID)
	if err != nil {
		return nil, err
	}
	p, _ := gohan.PrincipalFrom(ctx)
	if err := sc.TakeOver(ctx, params.ID, types.ResumeToken(req.Token.Or("")), p); err != nil {
		return nil, err
	}
	return &gen.TakeOverNoContent{}, nil
}

func (a *api) HandBack(ctx context.Context, params gen.HandBackParams) (gen.HandBackRes, error) {
	sc, err := a.sessionController(ctx, params.ID)
	if err != nil {
		return nil, err
	}
	p, _ := gohan.PrincipalFrom(ctx)
	if err := sc.HandBack(ctx, params.ID, p); err != nil {
		return nil, err
	}
	return &gen.HandBackNoContent{}, nil
}

func (a *api) OperatorMessage(ctx context.Context, req *gen.OperatorMessageReq, params gen.OperatorMessageParams) (gen.OperatorMessageRes, error) {
	sc, err := a.sessionController(ctx, params.ID)
	if err != nil {
		return nil, err
	}
	msg, err := decodeMessage(req.Message)
	if err != nil {
		return nil, err
	}
	p, _ := gohan.PrincipalFrom(ctx)
	ev, err := sc.OperatorSend(ctx, params.ID, p, msg)
	if err != nil {
		return nil, err
	}
	var id string
	if am, ok := ev.(types.AssistantMessage); ok {
		id = am.MessageID
	}
	return &gen.OperatorMessageOK{MessageID: id}, nil
}
