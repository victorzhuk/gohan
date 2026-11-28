package redact

import (
	"context"
	"errors"
)

// KeySource resolves the tenant key pseudonyms derive from. Only the
// redactor consumes it, so it is declared here and not in the type floor.
type KeySource interface {
	Key(ctx context.Context, tenant string) ([]byte, error)
}

type KeyFunc func(ctx context.Context, tenant string) ([]byte, error)

func (f KeyFunc) Key(ctx context.Context, tenant string) ([]byte, error) {
	if f == nil {
		return nil, errors.New("key source is nil")
	}
	return f(ctx, tenant)
}
