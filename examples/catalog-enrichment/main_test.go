package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// TestCatalogEnrichmentOffline exercises the demo against memory stores
// and the scripted model: the AwaitingBatch suspension and its resume with
// the flow.Extract, flow.MapReduce and flow.Judge quality pass, the batch
// admission classes, the frozen rollout flag per tenant, and the live kill
// switch.
func TestCatalogEnrichmentOffline(t *testing.T) {
	t.Run("awaiting-batch-suspension", func(t *testing.T) {
		t.Setenv("GOHAN_FLAG_ENRICHMENT.PUBLISH", "false")
		stack, h, err := buildStack(newCatalogScript(), types.BatchLimits)
		if err != nil {
			t.Fatalf("build stack: %v", err)
		}
		conv, err := newConversation(stack, h.Checkpoints)
		if err != nil {
			t.Fatalf("new conversation: %v", err)
		}
		ctx := types.WithPrincipal(context.Background(), fixturePrincipal())
		var susp types.Suspended
		for ev, err := range conv.Send(ctx, "catalog-suspend", userMsg("Enrich the home catalog for the spring release.")) {
			if err != nil {
				t.Fatalf("send: %v", err)
			}
			if s, ok := ev.(types.Suspended); ok {
				susp = s
			}
		}
		if susp.Reason != types.AwaitingBatch {
			t.Fatalf("suspension reason %q: want %q", susp.Reason, types.AwaitingBatch)
		}
		if susp.Token == "" {
			t.Fatal("the suspension carries an empty resume token")
		}
		if susp.Payload != batchID {
			t.Fatalf("suspension payload %v: want %q", susp.Payload, batchID)
		}
		cp, err := h.Checkpoints.Peek(ctx, susp.Token)
		if err != nil {
			t.Fatalf("peek checkpoint: %v", err)
		}
		if cp.Reason != types.AwaitingBatch || cp.SessionID != "catalog-suspend" {
			t.Fatalf("checkpoint records reason %q session %q: want %q catalog-suspend", cp.Reason, cp.SessionID, types.AwaitingBatch)
		}
		var done bool
		for ev, err := range conv.Resume(ctx, susp.Token, gohan.Deliver(json.RawMessage(batchDelivery))) {
			if err != nil {
				t.Fatalf("resume: %v", err)
			}
			if d, ok := ev.(types.Done); ok && d.Reason == types.StopCompleted {
				done = true
			}
		}
		if !done {
			t.Fatal("the resumed run recorded no completing Done")
		}
		if _, err := h.Checkpoints.Peek(ctx, susp.Token); !errors.Is(err, types.ErrTokenConsumed) {
			t.Fatalf("post-resume peek returned %v: want a consumed token", err)
		}
		var delivered batchResult
		if err := json.Unmarshal([]byte(batchDelivery), &delivered); err != nil {
			t.Fatalf("parse batch delivery: %v", err)
		}
		digest, decision, err := qualityPass(ctx, stack, delivered)
		if err != nil {
			t.Fatalf("quality pass: %v", err)
		}
		if !slices.Equal(digest.SKUs, []string{"SKU-1001", "SKU-1002"}) || digest.Claims != 2 {
			t.Fatalf("digest skus %v claims %d: want [SKU-1001 SKU-1002] in input order and 2 claims", digest.SKUs, digest.Claims)
		}
		if decision.Value != judgeScore || decision.Confidence != 1 {
			t.Fatalf("judge decision %v confidence %v: want score %v with full confidence", decision.Value, decision.Confidence, judgeScore)
		}
	})

	t.Run("batch-admission-limits", func(t *testing.T) {
		t.Setenv("GOHAN_FLAG_ENRICHMENT.PUBLISH", "false")
		ctx := types.WithPrincipal(context.Background(), fixturePrincipal())
		const rows = 120
		narrowStack, narrow, err := buildStack(newCatalogScriptBatch(rows), types.BatchLimits)
		if err != nil {
			t.Fatalf("build narrow stack: %v", err)
		}
		narrowConv, err := newConversation(narrowStack, stores.NewMemoryCheckpoints())
		if err != nil {
			t.Fatalf("new narrow conversation: %v", err)
		}
		var refusal error
		for _, err := range narrowConv.Send(ctx, "catalog-batch-narrow", userMsg("Enrich the marketplace rows.")) {
			if err != nil {
				refusal = err
				continue
			}
		}
		exceeded, hit := errors.AsType[*types.LimitExceededError](refusal)
		if !errors.Is(refusal, types.ErrBatchOverrun) && (!hit || exceeded.Limit != "MaxToolCalls") {
			t.Fatalf("refusal %v: want the MaxToolCalls batch refusal", refusal)
		}
		if got := len(narrow.Enrich.Calls()); got != 0 {
			t.Fatalf("the refused run executed %d enrich calls: want none", got)
		}
		wideStack, h, err := buildStack(newCatalogScriptBatch(rows), types.AgenticLimits)
		if err != nil {
			t.Fatalf("build wide stack: %v", err)
		}
		wideConv, err := newConversation(wideStack, stores.NewMemoryCheckpoints())
		if err != nil {
			t.Fatalf("new wide conversation: %v", err)
		}
		completed := false
		for ev, err := range wideConv.Send(ctx, "catalog-batch-wide", userMsg("Enrich the marketplace rows.")) {
			if err != nil {
				t.Fatalf("wide send: %v", err)
			}
			if d, ok := ev.(types.Done); ok && d.Reason == types.StopCompleted {
				completed = true
			}
		}
		if !completed {
			t.Fatal("the wide run recorded no completing Done")
		}
		if got := len(h.Enrich.Calls()); got != rows {
			t.Fatalf("the wide run executed %d enrich calls: want %d", got, rows)
		}
	})

	t.Run("frozen-rollout-flag-per-tenant", func(t *testing.T) {
		t.Setenv("GOHAN_FLAG_ENRICHMENT.PUBLISH", "false")
		tenants := []struct {
			name    string
			session string
			variant string
		}{
			{fixtureTenant, "catalog-rollout-marketplace", controlVariant},
			{"boutique-eu", "catalog-rollout-boutique-eu", treatmentVariant},
		}
		variants := map[string]string{}
		for _, tc := range tenants {
			stack, h, err := buildStackVariant(newCatalogScript(), types.BatchLimits, tc.variant)
			if err != nil {
				t.Fatalf("build %s stack: %v", tc.name, err)
			}
			v, fr, err := stack.Flags().String(context.Background(), "catalog.enrichment.variant", "unset-fallback", types.FlagContext{Tenant: tc.name, Flow: flowName})
			if err != nil {
				t.Fatalf("tenant %s flag: %v", tc.name, err)
			}
			if v != tc.variant || fr.FromDefault {
				t.Fatalf("tenant %s resolved variant %q fromDefault %v: want %s answered by the provider", tc.name, v, fr.FromDefault, tc.variant)
			}
			if _, ok := stack.FrozenFlags()["catalog.enrichment.variant"]; !ok {
				t.Fatal("the frozen class does not declare catalog.enrichment.variant")
			}
			conv, err := newConversation(stack, h.Checkpoints)
			if err != nil {
				t.Fatalf("new conversation: %v", err)
			}
			ctx := types.WithPrincipal(context.Background(), fixturePrincipalFor(tc.name))
			for _, err := range conv.Send(ctx, tc.session, userMsg("Enrich the home catalog for the spring release.")) {
				if err != nil {
					t.Fatalf("tenant %s send: %v", tc.name, err)
				}
			}
			started := runStarted(t, h.Audit, tc.session)
			if started.ReleaseID != releaseID || started.Variant != tc.variant || started.Tenant != tc.name {
				t.Fatalf("tenant %s run.started release %q variant %q tenant %q: want %s %s %s", tc.name, started.ReleaseID, started.Variant, started.Tenant, releaseID, tc.variant, tc.name)
			}
			if other, ok := variants[started.Variant]; ok {
				t.Fatalf("tenant %s recorded variant %q: already recorded for tenant %s, the per-tenant runs must diverge", tc.name, started.Variant, other)
			}
			variants[started.Variant] = tc.name
		}
	})

	t.Run("live-kill-switch", func(t *testing.T) {
		stack, h, err := buildStack(newCatalogScript(), types.BatchLimits)
		if err != nil {
			t.Fatalf("build stack: %v", err)
		}
		conv, err := newConversation(stack, h.Checkpoints)
		if err != nil {
			t.Fatalf("new conversation: %v", err)
		}
		ctx := types.WithPrincipal(context.Background(), fixturePrincipal())
		t.Setenv("GOHAN_FLAG_ENRICHMENT.PUBLISH", "true")
		finished := false
		for ev, err := range conv.Send(ctx, "catalog-kill-on", userMsg("Enrich the marketplace catalog for the autumn drop.")) {
			if err != nil {
				t.Fatalf("send with the kill raised: %v", err)
			}
			if _, ok := ev.(types.Done); ok {
				finished = true
			}
			if s, ok := ev.(types.Suspended); ok {
				t.Fatalf("run parked with %q: the raised kill flag must deny the submit, not suspend", s.Reason)
			}
		}
		if !finished {
			t.Fatal("the run with the kill raised recorded no Done")
		}
		denied := toolDecisions(t, h.Audit, "catalog-kill-on", submitName)
		if denied["deny"] == 0 || denied["allow"] != 0 {
			t.Fatalf("submit decisions with the kill raised %v: want deny records and no allow", denied)
		}
		t.Setenv("GOHAN_FLAG_ENRICHMENT.PUBLISH", "false")
		var susp types.Suspended
		for ev, err := range conv.Send(ctx, "catalog-kill-off", userMsg("Enrich the marketplace catalog for the autumn drop.")) {
			if err != nil {
				t.Fatalf("send after the flip back: %v", err)
			}
			if s, ok := ev.(types.Suspended); ok {
				susp = s
			}
		}
		if susp.Reason != types.AwaitingBatch {
			t.Fatalf("after the flip back the run parked with %q: want the submit to pass and suspend", susp.Reason)
		}
		allowed := toolDecisions(t, h.Audit, "catalog-kill-off", submitName)
		if allowed["allow"] == 0 || allowed["deny"] != 0 {
			t.Fatalf("submit decisions after the flip back %v: want an allow record and no deny", allowed)
		}
	})
}

// runStarted returns the run.started record one session logged.
func runStarted(t *testing.T, audit *stores.MemoryAuditLog, session string) stores.AuditRecord {
	t.Helper()
	for rec, err := range audit.Read(context.Background(), session) {
		if err != nil {
			t.Fatalf("read audit: %v", err)
		}
		if rec.Kind == stores.AuditRunStarted {
			return rec
		}
	}
	t.Fatalf("session %s logged no run.started audit record", session)
	return stores.AuditRecord{}
}

// toolDecisions counts the recorded tool.decision verdicts for one tool in
// one session.
func toolDecisions(t *testing.T, audit *stores.MemoryAuditLog, session, tool string) map[string]int {
	t.Helper()
	counts := map[string]int{}
	for rec, err := range audit.Read(context.Background(), session) {
		if err != nil {
			t.Fatalf("read audit: %v", err)
		}
		if rec.Kind == stores.AuditToolDecision && rec.Tool == tool {
			counts[rec.Decision]++
		}
	}
	return counts
}
