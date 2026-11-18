package gohan

import (
	"context"
	"fmt"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// Session reads one row of the session index. The store enforces the
// owner/scope rule; a log without the metadata read cannot answer.
func (s *Stack) Session(ctx context.Context, sessionID string) (stores.SessionMeta, error) {
	if err := requirePrincipal(ctx, s.allowAnonymous); err != nil {
		return stores.SessionMeta{}, err
	}
	reader, ok := s.stores.SessionLog.(stores.SessionMetaReader)
	if !ok {
		return stores.SessionMeta{}, fmt.Errorf("get session %s: %w", sessionID, types.ErrSessionIndexRequired)
	}
	meta, err := reader.Meta(ctx, sessionID)
	if err != nil {
		return stores.SessionMeta{}, fmt.Errorf("get session %s: %w", sessionID, err)
	}
	return meta, nil
}

// UpdateSession applies the metadata patch through the index surface.
func (s *Stack) UpdateSession(ctx context.Context, sessionID string, p stores.SessionPatch) error {
	if err := requirePrincipal(ctx, s.allowAnonymous); err != nil {
		return err
	}
	index, ok := s.stores.SessionLog.(stores.SessionIndex)
	if !ok {
		return fmt.Errorf("update session %s: %w", sessionID, types.ErrSessionIndexRequired)
	}
	if err := index.UpdateSession(ctx, sessionID, p); err != nil {
		return fmt.Errorf("update session %s: %w", sessionID, err)
	}
	return nil
}

// DeleteSession removes the session through the log; the store enforces the
// owner, hold and lease rules.
func (s *Stack) DeleteSession(ctx context.Context, sessionID string) error {
	if err := requirePrincipal(ctx, s.allowAnonymous); err != nil {
		return err
	}
	if err := s.stores.SessionLog.Delete(ctx, sessionID); err != nil {
		return fmt.Errorf("delete session %s: %w", sessionID, err)
	}
	return nil
}

// ForkSession copies a session prefix through the fork surface.
func (s *Stack) ForkSession(ctx context.Context, from, upTo string) (string, error) {
	if err := requirePrincipal(ctx, s.allowAnonymous); err != nil {
		return "", err
	}
	forker, ok := s.stores.SessionLog.(stores.SessionForker)
	if !ok {
		return "", fmt.Errorf("fork session %s: %w", from, types.ErrSessionIndexRequired)
	}
	id, err := forker.Fork(ctx, from, upTo)
	if err != nil {
		return "", fmt.Errorf("fork session %s: %w", from, err)
	}
	return id, nil
}
