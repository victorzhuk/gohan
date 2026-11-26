//go:build full

package postgres_test

import (
	"context"
	"errors"
	"testing"

	"github.com/victorzhuk/gohan/adapter/postgres"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

var _ gohan.SessionOwnerReader = (*postgres.SessionLog)(nil)

func principalCtx(p types.Principal) context.Context {
	return types.WithPrincipal(context.Background(), p)
}

func TestSessionLogOwner(t *testing.T) {
	db := newDB(t, bindSchema("sessionowner"))
	log := postgres.NewSessionLog(db, postgres.WithSessionPrincipals(types.PrincipalFrom))
	if _, err := log.Append(principalCtx(bindPrincipal), "s1", 0, types.Message{Role: types.RoleUser}); err != nil {
		t.Fatalf("seed session: %v", err)
	}

	owner := types.SessionOwner{Tenant: "t1", Subject: "u1"}

	cases := []struct {
		name    string
		p       types.Principal
		session string
		want    types.SessionOwner
		err     error
		wantErr bool
	}{
		{"owner", bindPrincipal, "s1", owner, nil, false},
		{"read scope", types.Principal{Tenant: "t1", Subject: "u2", Scopes: []string{types.ScopeSessionRead}}, "s1", owner, nil, false},
		{"write scope", types.Principal{Tenant: "t1", Subject: "u2", Scopes: []string{types.ScopeSessionWrite}}, "s1", owner, nil, false},
		{"control scope", types.Principal{Tenant: "t1", Subject: "u2", Scopes: []string{types.ScopeSessionControl}}, "s1", owner, nil, false},
		{"same tenant unscoped", types.Principal{Tenant: "t1", Subject: "u2"}, "s1", types.SessionOwner{}, types.ErrSessionForbidden, true},
		{"cross tenant", types.Principal{Tenant: "t2", Subject: "u1"}, "s1", types.SessionOwner{}, types.ErrSessionForbidden, true},
		{"unknown session", bindPrincipal, "nope", types.SessionOwner{}, stores.ErrSessionNotFound, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := log.Owner(principalCtx(tc.p), tc.session)
			if tc.err != nil {
				if !errors.Is(err, tc.err) {
					t.Fatalf("Owner err = %v, want %v", err, tc.err)
				}
				return
			}
			if err != nil {
				t.Fatalf("Owner: %v", err)
			}
			if got != tc.want {
				t.Errorf("Owner = %v, want %v", got, tc.want)
			}
		})
	}

	t.Run("missing principal", func(t *testing.T) {
		if _, err := log.Owner(context.Background(), "s1"); err == nil {
			t.Fatal("Owner without a principal succeeded")
		}
	})
}
