package permission

import (
	"context"
	"errors"
	"testing"
	"time"

	corepermission "github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestSessionGrant(t *testing.T) {
	ctx := context.Background()
	now := func() time.Time { return time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC) }

	request := func(tool string, fp stores.Fingerprint) corepermission.ApprovalRequest {
		return corepermission.ApprovalRequest{
			Tool:        types.ToolSpec{Name: tool, Risk: types.RiskMedium},
			Fingerprint: fp,
			Risk:        types.RiskMedium,
			ExpiresAt:   now(),
			Eligible:    corepermission.Eligibility{Scopes: []string{"approve:" + tool}},
		}
	}

	t.Run("permission.grant-inherits-policy", func(t *testing.T) {
		store := NewMemoryGrantStore(now)
		suspended := request("deploy_prod", "deploy_prod:{\"env\":\"prod\"}")
		suspended.Eligible.Scopes = []string{"approve:deploy_prod"}
		_, _, err := ApproveGrant(ctx, store, "s1", suspended, types.Principal{Subject: "op", Scopes: []string{"session:write"}}, 2*time.Hour, now())
		if !errors.Is(err, corepermission.ErrApproverNotEligible) {
			t.Fatalf("ineligible high-risk grant: got %v, want ErrApproverNotEligible", err)
		}
		if _, ok, _ := store.Find(ctx, "s1", "deploy_prod", suspended.Fingerprint, "op"); ok {
			t.Fatal("grant stored despite refused approval")
		}
	})

	t.Run("permission.grant-removes-the-repeat-ask", func(t *testing.T) {
		store := NewMemoryGrantStore(now)
		suspended := request("create_booking", "create_booking:{\"room\":2}")
		g, audit, err := ApproveGrant(ctx, store, "s1", suspended, types.Principal{Subject: "op", Scopes: []string{"approve:create_booking"}}, 2*time.Hour, now())
		if err != nil {
			t.Fatalf("approve: %v", err)
		}
		if want := now().Add(2 * time.Hour); !g.ExpiresAt.Equal(want) {
			t.Fatalf("grant expiry = %v, want approval instant %v plus ttl", g.ExpiresAt, want)
		}
		if audit.Event != GrantedByScope {
			t.Fatalf("audit event: got %q, want %q", audit.Event, GrantedByScope)
		}
		inv := &corepermission.ToolInvocation{Spec: types.ToolSpec{Name: "create_booking"}}
		ok, err := HasGrant(ctx, store, "s1", inv, g.Fingerprint, "op")
		if err != nil || !ok {
			t.Fatalf("second call of same identity: ok=%v err=%v, want granted", ok, err)
		}
	})

	t.Run("permission.fingerprint-change-misses-the-grant", func(t *testing.T) {
		store := NewMemoryGrantStore(now)
		suspended := request("create_booking", "create_booking:{\"room\":2}")
		g, _, err := ApproveGrant(ctx, store, "s1", suspended, types.Principal{Subject: "op", Scopes: []string{"approve:create_booking"}}, 2*time.Hour, now())
		if err != nil {
			t.Fatalf("approve: %v", err)
		}
		changed := stores.Fingerprint(string(g.Fingerprint) + "x")
		if changed == g.Fingerprint {
			t.Fatal("changed fingerprint equals the granted one")
		}
		inv := &corepermission.ToolInvocation{Spec: types.ToolSpec{Name: "create_booking"}}
		ok, err := HasGrant(ctx, store, "s1", inv, changed, "op")
		if err != nil || ok {
			t.Fatalf("changed fingerprint: ok=%v err=%v, want miss", ok, err)
		}
	})

	t.Run("permission.grant-does-not-cross-sessions-or-principals", func(t *testing.T) {
		store := NewMemoryGrantStore(now)
		suspended := request("create_booking", "create_booking:{\"room\":2}")
		g, _, err := ApproveGrant(ctx, store, "s1", suspended, types.Principal{Subject: "op", Scopes: []string{"approve:create_booking"}}, 2*time.Hour, now())
		if err != nil {
			t.Fatalf("approve: %v", err)
		}
		inv := &corepermission.ToolInvocation{Spec: types.ToolSpec{Name: "create_booking"}}
		if ok, _ := HasGrant(ctx, store, "s2", inv, g.Fingerprint, "op"); ok {
			t.Fatal("grant crossed into another session")
		}
		if ok, _ := HasGrant(ctx, store, "s1", inv, g.Fingerprint, "mallory"); ok {
			t.Fatal("grant crossed to another subject")
		}
	})

	t.Run("grant-refused-sentinel-is-the-core-value", func(t *testing.T) {
		if ErrGrantRefused != corepermission.ErrGrantRefused {
			t.Fatalf("ErrGrantRefused = %v, want the core/permission value %v", ErrGrantRefused, corepermission.ErrGrantRefused)
		}
		if !errors.Is(ErrGrantRefused, corepermission.ErrGrantRefused) {
			t.Fatal("errors.Is does not match the core/permission value")
		}
	})

	t.Run("permission.grant-ttl-capped", func(t *testing.T) {
		store := NewMemoryGrantStore(now)
		if err := store.Put(ctx, "s1", corepermission.Grant{ExpiresAt: now().Add(72 * time.Hour)}); err != nil {
			t.Fatalf("Put 72h grant: %v", err)
		}
		g, ok, err := store.Find(ctx, "s1", "", "", "")
		if err != nil || !ok {
			t.Fatalf("Find: ok=%v err=%v, want the stored grant", ok, err)
		}
		if want := now().Add(MaxGrantTTL); !g.ExpiresAt.Equal(want) {
			t.Fatalf("stored expiry = %v, want the %v cap", g.ExpiresAt, want)
		}
	})

	t.Run("permission.expired-grants-pruned", func(t *testing.T) {
		t0 := now()
		clock := t0
		store := NewMemoryGrantStore(func() time.Time { return clock })
		g1 := corepermission.Grant{Tool: "deploy_prod", Subject: "op", ExpiresAt: t0.Add(time.Hour)}
		if err := store.Put(ctx, "s1", g1); err != nil {
			t.Fatalf("put g1: %v", err)
		}
		clock = t0.Add(2 * time.Hour)
		g2 := corepermission.Grant{Tool: "deploy_prod", Subject: "op", ExpiresAt: t0.Add(3 * time.Hour)}
		if err := store.Put(ctx, "s1", g2); err != nil {
			t.Fatalf("put g2: %v", err)
		}
		got, ok, err := store.Find(ctx, "s1", "deploy_prod", "", "op")
		if err != nil || !ok || got.ExpiresAt.Equal(g1.ExpiresAt) {
			t.Fatalf("Find = (%v, %v, %v), want the live g2 with the expired g1 pruned", got, ok, err)
		}
		if n, err := store.EraseSessions(ctx, []string{"s1"}); err != nil || n != 1 {
			t.Fatalf("erase after prune: n=%d err=%v, want 1", n, err)
		}

		if err := store.Put(ctx, "s2", g1); err != nil {
			t.Fatalf("put s2 grant: %v", err)
		}
		clock = t0.Add(2 * time.Hour)
		if _, ok, _ := store.Find(ctx, "s2", "deploy_prod", "", "op"); ok {
			t.Fatal("expired grant still matches")
		}
		if n, err := store.EraseSessions(ctx, []string{"s2"}); err != nil || n != 0 {
			t.Fatalf("erase pruned session: n=%d err=%v, want 0", n, err)
		}
	})
}

func TestMemoryGrantStoreEraseSessions(t *testing.T) {
	ctx := context.Background()
	now := func() time.Time { return time.Date(2026, 10, 4, 12, 0, 0, 0, time.UTC) }
	store := NewMemoryGrantStore(now)
	grant := func(tool string) corepermission.Grant {
		return corepermission.Grant{Tool: tool, Subject: "op", ExpiresAt: now().Add(time.Hour)}
	}
	for _, tool := range []string{"deploy_prod", "create_booking"} {
		if err := store.Put(ctx, "s1", grant(tool)); err != nil {
			t.Fatalf("put %s grant in s1: %v", tool, err)
		}
	}
	if err := store.Put(ctx, "s2", grant("deploy_prod")); err != nil {
		t.Fatalf("put grant in s2: %v", err)
	}

	n, err := store.EraseSessions(ctx, []string{"s1"})
	if err != nil {
		t.Fatalf("erase s1: %v", err)
	}
	if n != 2 {
		t.Fatalf("erased %d grants, want 2", n)
	}
	if _, ok, _ := store.Find(ctx, "s1", "deploy_prod", "", "op"); ok {
		t.Fatal("s1 grant survived erasure")
	}
	if _, ok, _ := store.Find(ctx, "s2", "deploy_prod", "", "op"); !ok {
		t.Fatal("s2 grant lost by s1 erasure")
	}
	if n, err := store.EraseSessions(ctx, []string{"unknown"}); err != nil || n != 0 {
		t.Fatalf("erase unknown session: n=%d err=%v, want 0, nil", n, err)
	}
}
