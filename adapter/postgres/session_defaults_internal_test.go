package postgres

import (
	"context"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestNewSessionLogDefaultsPrincipalFrom(t *testing.T) {
	s := NewSessionLog(nil)
	ctx := types.WithPrincipal(context.Background(), types.Principal{Tenant: "acme", Subject: "u1"})
	got, err := s.principal(ctx)
	if err != nil {
		t.Fatalf("principal from default source: %v", err)
	}
	if got.Tenant != "acme" || got.Subject != "u1" {
		t.Fatalf("principal = %+v, want acme/u1", got)
	}
}

func TestNewSessionLogOptionOverridesDefault(t *testing.T) {
	want := types.Principal{Tenant: "override", Subject: "u2"}
	s := NewSessionLog(nil, WithSessionPrincipals(func(context.Context) (types.Principal, bool) {
		return want, true
	}))
	got, err := s.principal(context.Background())
	if err != nil {
		t.Fatalf("principal from injected source: %v", err)
	}
	if got.Tenant != want.Tenant || got.Subject != want.Subject {
		t.Fatalf("principal = %+v, want %+v", got, want)
	}
}
