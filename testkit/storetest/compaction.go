// Compaction refusal conformance: every session, audit and event compaction
// sink refuses a malformed publication with stores.ErrCompactionPayload and
// an accepted identity replayed with different producer fields with
// stores.ErrCompactionConflict, and neither refusal ever wraps
// types.ErrVersionConflict.
package storetest

import (
	"context"
	"errors"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// SessionCompactionRefusals runs the session publication refusal suite
// against log. The session must already exist at version, and the log's
// principal source must yield tenant t1, subject u1 carrying the session
// write scope, matching the fixture records below.
func SessionCompactionRefusals(t *testing.T, ctx context.Context, log stores.SessionCompactionAppender, sessionID string, version int64) {
	t.Helper()
	bare := compactionMessage(t, sessionID, version, "policy-1")
	bare.Meta = nil
	_, err := log.AppendCompaction(ctx, sessionID, version, bare)
	refuseAs(t, err, stores.ErrCompactionPayload)

	first, err := log.AppendCompaction(ctx, sessionID, version, compactionMessage(t, sessionID, version, "policy-1"))
	if err != nil || first != version+1 {
		t.Fatalf("first append = (%d, %v), want (%d, nil)", first, err, version+1)
	}
	retry, err := log.AppendCompaction(ctx, sessionID, version, compactionMessage(t, sessionID, version, "policy-1"))
	if err != nil || retry != version+1 {
		t.Fatalf("identical retry at a stale version = (%d, %v), want (%d, nil)", retry, err, version+1)
	}
	_, err = log.AppendCompaction(ctx, sessionID, version+1, compactionMessage(t, sessionID, version, "policy-2"))
	refuseAs(t, err, stores.ErrCompactionConflict)
}

// AuditCompactionRefusals runs the audit record refusal suite against audit.
func AuditCompactionRefusals(t *testing.T, ctx context.Context, audit stores.CompactionAuditAppender, sessionID string) {
	t.Helper()
	publicationID := stores.CompactionPublicationID(sessionID, "run-storetest", 3)

	_, err := audit.AppendCompactionAudit(ctx, stores.AuditRecord{Kind: stores.AuditCompacted, SessionID: sessionID})
	refuseAs(t, err, stores.ErrCompactionPayload)

	inserted, err := audit.AppendCompactionAudit(ctx, compactionAuditRecord(sessionID, publicationID, "policy-1"))
	if err != nil || !inserted {
		t.Fatalf("first audit append = (%v, %v), want (true, nil)", inserted, err)
	}
	duplicate, err := audit.AppendCompactionAudit(ctx, compactionAuditRecord(sessionID, publicationID, "policy-1"))
	if err != nil || duplicate {
		t.Fatalf("identical audit append = (%v, %v), want (false, nil)", duplicate, err)
	}
	_, err = audit.AppendCompactionAudit(ctx, compactionAuditRecord(sessionID, publicationID, "policy-2"))
	refuseAs(t, err, stores.ErrCompactionConflict)
}

// EventCompactionRefusals runs the compaction event refusal suite against
// log.
func EventCompactionRefusals(t *testing.T, ctx context.Context, log stores.CompactionEventAppender, runID string) {
	t.Helper()
	publicationID := stores.CompactionPublicationID("s-storetest", runID, 3)

	_, err := log.AppendCompactionEvent(ctx, "", runID, compactionEvent("s-storetest", "", "policy-1"))
	refuseAs(t, err, stores.ErrCompactionPayload)

	mismatched := compactionEvent("s-storetest", publicationID, "policy-1")
	mismatched.Payload = types.Compacted{FromVersion: 3, ToVersion: 4, Policy: "policy-1", PublicationID: "other-publication"}
	_, err = log.AppendCompactionEvent(ctx, publicationID, runID, mismatched)
	refuseAs(t, err, stores.ErrCompactionPayload)

	inserted, err := log.AppendCompactionEvent(ctx, publicationID, runID, compactionEvent("s-storetest", publicationID, "policy-1"))
	if err != nil || !inserted {
		t.Fatalf("first event append = (%v, %v), want (true, nil)", inserted, err)
	}
	duplicate, err := log.AppendCompactionEvent(ctx, publicationID, runID, compactionEvent("s-storetest", publicationID, "policy-1"))
	if err != nil || duplicate {
		t.Fatalf("identical event append = (%v, %v), want (false, nil)", duplicate, err)
	}
	_, err = log.AppendCompactionEvent(ctx, publicationID, runID, compactionEvent("s-storetest", publicationID, "policy-2"))
	refuseAs(t, err, stores.ErrCompactionConflict)
}

// refuseAs fails unless err matches want through errors.Is and never
// matches types.ErrVersionConflict.
func refuseAs(t *testing.T, err error, want error) {
	t.Helper()
	if err == nil {
		t.Fatalf("publication accepted, want %v", want)
	}
	if !errors.Is(err, want) {
		t.Fatalf("refusal %v, want %v", err, want)
	}
	if errors.Is(err, types.ErrVersionConflict) {
		t.Fatalf("refusal %v wraps types.ErrVersionConflict, want a standalone sentinel", err)
	}
}

// compactionMessage builds the publication fixture: summary
// []types.Block{types.Text{Text: "summary"}}, run run-storetest, root
// root-1, flow flow-1, tenant t1, subject u1, publication identity derived
// from the session, run and fromVersion, ToVersion version+1.
func compactionMessage(t *testing.T, sessionID string, version int64, policy string) types.Message {
	t.Helper()
	summary := []types.Block{types.Text{Text: "summary"}}
	checksum, err := stores.CompactionSummarySHA(summary)
	if err != nil {
		t.Fatal(err)
	}
	payload := stores.CompactionPublication{
		SessionID:   sessionID,
		RunID:       "run-storetest",
		RootRunID:   "root-1",
		Flow:        "flow-1",
		Tenant:      "t1",
		Subject:     "u1",
		FromVersion: version,
		ToVersion:   version + 1,
		Policy:      policy,
		SummarySHA:  checksum,
	}
	payload.PublicationID = stores.CompactionPublicationID(sessionID, payload.RunID, version)
	return types.Message{
		ID:   payload.PublicationID,
		Role: types.RoleSystem,
		Blocks: []types.Block{
			types.Compaction{
				Kind:       types.CompactionText,
				CoversUpTo: version,
				Summary:    summary,
			},
		},
		Meta: map[string]any{stores.MetadataPayloadKey: payload},
	}
}

// compactionAuditRecord copies the record shape of the PostgreSQL
// TestCompactionSinkAppend fixture.
func compactionAuditRecord(sessionID, publicationID, policy string) stores.AuditRecord {
	return stores.AuditRecord{
		Kind:      stores.AuditCompacted,
		SessionID: sessionID,
		RunID:     "run-1",
		RootRunID: "root-1",
		Flow:      "flow-1",
		Tenant:    "t1",
		Subject:   "u1",
		Compaction: &stores.CompactionAudit{
			PublicationID: publicationID,
			FromVersion:   3,
			ToVersion:     4,
			TokensBefore:  900,
			TokensAfter:   40,
			Policy:        policy,
			SummarySHA:    "abc",
		},
	}
}

// compactionEvent copies the event shape of the PostgreSQL
// TestCompactionSinkAppend fixture.
func compactionEvent(sessionID, publicationID, policy string) stores.Event {
	return stores.Event{
		Payload: types.Compacted{
			FromVersion:   3,
			ToVersion:     4,
			Policy:        policy,
			PublicationID: publicationID,
		},
		Meta: types.EventMeta{SessionID: sessionID, RootRunID: "root-1", Flow: "flow-1"},
	}
}
