package stores_test

import (
	"context"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/testkit/storetest"
)

// TestCompactionRefusalSentinels pins the shared refusal sentinels on the
// memory stores through the shared conformance suite. The internal package
// cannot import testkit/storetest, so this file lives in the external test
// package.
func TestCompactionRefusalSentinels(t *testing.T) {
	ctx := context.Background()

	t.Run("context.compaction-refusal-sentinels", func(t *testing.T) {
		t.Run("session memory", func(t *testing.T) {
			s := stores.NewMemorySessionLog(stores.WithSessionPrincipals(
				func(context.Context) (types.Principal, bool) {
					return types.Principal{Tenant: "t1", Subject: "u1", Scopes: []string{types.ScopeSessionWrite}}, true
				}))
			version, err := s.Append(ctx, "s-1", 0, types.Message{Role: types.RoleUser, Blocks: []types.Block{types.Text{Text: "seed"}}})
			if err != nil {
				t.Fatal(err)
			}
			storetest.SessionCompactionRefusals(t, ctx, s, "s-1", version)
		})

		t.Run("audit memory", func(t *testing.T) {
			storetest.AuditCompactionRefusals(t, ctx, stores.NewMemoryAuditLog(), "s-1")
		})

		t.Run("event memory", func(t *testing.T) {
			storetest.EventCompactionRefusals(t, ctx, stores.NewMemoryEventLog(), "r-1")
		})
	})
}
