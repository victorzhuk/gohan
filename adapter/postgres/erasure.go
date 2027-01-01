package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"strings"

	"github.com/jackc/pgx/v5"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// Stores bundles the store set one stack wires, so a service that depends
// on the adapter directly can run a subject erasure across all of them.
// Audit records are never touched: they remain as checksums.
type Stores struct {
	Sessions    *SessionLog
	Runs        *Runs
	Events      *EventLog
	Checkpoints *Checkpoints
	Journal     *Journal
	Outputs     *Outputs
	Notes       *Notes
	Redaction   *RedactionMaps
	Audit       *AuditLog
	DB          *DB
}

// EraseSubject removes every record the subject owns: its sessions with
// their dependent records, the sessions' runs, events, checkpoints,
// journal entries, outputs, notes and redaction maps. It returns the
// report of what was removed and which sessions a legal hold kept.
func (s *Stores) EraseSubject(ctx context.Context, tenant, subject string) (gohan.EraseReport, error) {
	report := gohan.EraseReport{}
	if s.Sessions == nil {
		return report, errors.New("erase subject: no session log wired")
	}
	erased, err := s.Sessions.EraseSessions(ctx, tenant, subject)
	if err != nil {
		return report, err
	}
	report.Sessions = len(erased.Deleted)
	report.Held = erased.Held
	report.BlobRefs = erased.BlobRefs
	if s.Audit != nil {
		for _, id := range erased.Deleted {
			if err := s.Audit.Append(ctx, stores.AuditRecord{Kind: stores.AuditErasure, SessionID: id, Tenant: tenant, Subject: subject, Reason: "erased"}); err != nil {
				return report, fmt.Errorf("audit erasure for session %s: %w", id, err)
			}
		}
		for _, id := range erased.Held {
			if err := s.Audit.Append(ctx, stores.AuditRecord{Kind: stores.AuditErasure, SessionID: id, Tenant: tenant, Subject: subject, Reason: "held"}); err != nil {
				return report, fmt.Errorf("audit erasure for session %s: %w", id, err)
			}
		}
	}

	if s.Runs != nil {
		runIDs, err := s.Runs.EraseSessions(ctx, erased.Deleted)
		if err != nil {
			return report, fmt.Errorf("erase runs: %w", err)
		}
		if s.Events != nil {
			if _, err := s.Events.EraseRuns(ctx, runIDs); err != nil {
				return report, fmt.Errorf("erase events: %w", err)
			}
		}
		// The run record clears when the event log released the ids, so a
		// retry replays only the ids an interrupted call still owes.
		if err := s.Runs.CompleteRunErasure(ctx, runIDs); err != nil {
			return report, fmt.Errorf("complete run erasure: %w", err)
		}
	}
	if s.Checkpoints != nil {
		cps, err := s.Checkpoints.EraseSessions(ctx, erased.Deleted)
		if err != nil {
			return report, fmt.Errorf("erase checkpoints: %w", err)
		}
		report.BlobRefs = mergeRefs(report.BlobRefs, stores.CheckpointBlobRefs(cps))
	}
	if s.Journal != nil {
		n, err := s.Journal.EraseSessions(ctx, erased.Deleted)
		if err != nil {
			return report, fmt.Errorf("erase journal: %w", err)
		}
		report.Entries += n
	}
	if s.Outputs != nil {
		n, err := s.Outputs.EraseSubject(ctx, tenant, subject)
		if err != nil {
			return report, fmt.Errorf("erase outputs: %w", err)
		}
		report.Outputs = n
	}
	if s.Notes != nil {
		ids, err := s.Notes.EraseSubject(ctx, tenant, subject, erased.Deleted)
		if err != nil {
			return report, fmt.Errorf("erase notes: %w", err)
		}
		report.Memory = ids
	}
	if s.Redaction != nil {
		n, err := s.Redaction.EraseSessions(ctx, tenant, erased.Deleted)
		if err != nil {
			return report, fmt.Errorf("erase redaction maps: %w", err)
		}
		report.Entries += n
	}
	if err := s.Sessions.CompleteErasure(ctx, tenant, subject, erased.Deleted); err != nil {
		return report, fmt.Errorf("complete erasure: %w", err)
	}
	return report, nil
}

// erasedSessionRecord is one row of the durable erased-session record: the
// removed session id and the history blob refs its retry must report.
type erasedSessionRecord struct {
	SessionID string   `json:"session_id"`
	BlobRefs  []string `json:"blob_refs"`
}

// EraseSessions removes every session owned by the subject except the ones
// under a legal hold, which it reports untouched. A live run lease on an
// owned session fails the erasure with types.ErrRunActive. Every removal
// writes the session into the erased-session record with its history blob
// refs inside the same transaction, and the record replays as Deleted
// until CompleteErasure clears the completed ids, so an interrupted
// erasure resumes instead of stranding the id-keyed records.
func (s *SessionLog) EraseSessions(ctx context.Context, tenant, subject string) (stores.ErasedSessions, error) {
	return s.eraseSessions(ctx, tenant, subject, "")
}

// EraseSessionsWithGeneration implements GenerationSessionEraser: every
// pending entry the call reports carries the fresh generation it returns, so
// an earlier attempt's completion cannot clear a newer erasure record.
func (s *SessionLog) EraseSessionsWithGeneration(ctx context.Context, tenant, subject string) (stores.ErasedSessions, stores.ErasureGeneration, error) {
	if s.db.schemaVersion < erasureFenceSchemaVersion {
		return stores.ErasedSessions{}, "", fmt.Errorf("erase sessions: migration %d required: %w", erasureFenceSchemaVersion, types.ErrSchemaTooOld)
	}
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return stores.ErasedSessions{}, "", fmt.Errorf("erase generation: %w", err)
	}
	generation := stores.ErasureGeneration(hex.EncodeToString(b[:]))
	out, err := s.eraseSessions(ctx, tenant, subject, generation)
	if err != nil {
		return stores.ErasedSessions{}, "", err
	}
	return out, generation, nil
}

// leaseHeldTx reports whether the wired lease holder keeps a live lease on
// sessionID, reading through q so an open transaction does not acquire a
// second connection.
func (s *SessionLog) leaseHeldTx(ctx context.Context, q executor, sessionID string) (bool, error) {
	if r, ok := s.leases.(*Runs); ok {
		owner, err := r.liveSessionOwner(ctx, q, sessionID)
		if err != nil {
			return false, err
		}
		return owner != "", nil
	}
	return s.leaseHeld(ctx, sessionID)
}

func (s *SessionLog) eraseSessions(ctx context.Context, tenant, subject string, generation stores.ErasureGeneration) (stores.ErasedSessions, error) {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return stores.ErasedSessions{}, fmt.Errorf("erase sessions: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	out := stores.ErasedSessions{}
	deleted := make(map[string]struct{})
	genAware := s.db.schemaVersion >= erasureFenceSchemaVersion
	// The record seeds the result first: a retry resumes the ids an
	// earlier interrupted call still owes the id-keyed stores. Every
	// pending entry rides in this call's batch, so it takes this call's
	// generation and a stale completion cannot clear it.
	if genAware {
		if _, err := tx.Exec(ctx,
			`UPDATE session_erased SET generation = $3 WHERE tenant = $1 AND subject = $2`,
			tenant, subject, string(generation)); err != nil {
			return stores.ErasedSessions{}, fmt.Errorf("erase sessions: %w", err)
		}
	}
	seedRows, err := tx.Query(ctx,
		`SELECT session_id, blob_refs FROM session_erased WHERE tenant = $1 AND subject = $2`, tenant, subject)
	if err != nil {
		return stores.ErasedSessions{}, fmt.Errorf("erase sessions: %w", err)
	}
	for seedRows.Next() {
		var id string
		var refs []string
		if err := seedRows.Scan(&id, &refs); err != nil {
			return stores.ErasedSessions{}, fmt.Errorf("erase sessions: %w", err)
		}
		out.Deleted = append(out.Deleted, id)
		deleted[id] = struct{}{}
		out.BlobRefs = append(out.BlobRefs, refs...)
	}
	if err := seedRows.Err(); err != nil {
		return stores.ErasedSessions{}, fmt.Errorf("erase sessions: %w", err)
	}

	idRows, err := tx.Query(ctx,
		`SELECT session_id, owner FROM session_record
		 WHERE owner->>'Tenant' = $1 AND owner->>'Subject' = $2
		 ORDER BY session_id`, tenant, subject)
	if err != nil {
		return stores.ErasedSessions{}, fmt.Errorf("erase sessions: %w", err)
	}
	var candidates []string
	for idRows.Next() {
		var id string
		var owner types.SessionOwner
		if err := idRows.Scan(&id, &owner); err != nil {
			idRows.Close()
			return stores.ErasedSessions{}, fmt.Errorf("erase sessions: %w", err)
		}
		candidates = append(candidates, id)
	}
	if err := idRows.Err(); err != nil {
		idRows.Close()
		return stores.ErasedSessions{}, fmt.Errorf("erase sessions: %w", err)
	}
	idRows.Close()
	for _, id := range candidates {
		if err := lockSession(ctx, txConn{tx}, id); err != nil {
			return stores.ErasedSessions{}, fmt.Errorf("erase sessions: %w", err)
		}
	}

	var live []string
	versions := make(map[string]int64)
	if len(candidates) > 0 {
		rows, err := tx.Query(ctx,
			`SELECT session_id, version, payload FROM session_record
			 WHERE session_id = ANY($1) ORDER BY session_id FOR UPDATE`, candidates)
		if err != nil {
			return stores.ErasedSessions{}, fmt.Errorf("erase sessions: %w", err)
		}
		defer rows.Close()
		type lockedSession struct {
			id      string
			version int64
			payload []byte
		}
		locked := make([]lockedSession, 0, len(candidates))
		for rows.Next() {
			var row lockedSession
			if err := rows.Scan(&row.id, &row.version, &row.payload); err != nil {
				return stores.ErasedSessions{}, fmt.Errorf("erase sessions: %w", err)
			}
			locked = append(locked, row)
		}
		if err := rows.Err(); err != nil {
			return stores.ErasedSessions{}, fmt.Errorf("erase sessions: %w", err)
		}
		rows.Close()
		for _, row := range locked {
			meta, err := s.meta(ctx, &sessionRow{payload: row.payload})
			if err != nil {
				return stores.ErasedSessions{}, fmt.Errorf("erase session %s: %w", row.id, err)
			}
			if meta.Hold != "" {
				out.Held = append(out.Held, row.id)
				continue
			}
			held, err := s.leaseHeldTx(ctx, txConn{tx}, row.id)
			if err != nil {
				return stores.ErasedSessions{}, fmt.Errorf("erase session %s: %w", row.id, err)
			}
			if held {
				return stores.ErasedSessions{}, fmt.Errorf("erase session %s: %w", row.id, types.ErrRunActive)
			}
			live = append(live, row.id)
			versions[row.id] = row.version
			if _, seen := deleted[row.id]; !seen {
				out.Deleted = append(out.Deleted, row.id)
				deleted[row.id] = struct{}{}
			}
		}
	}
	slices.Sort(out.Deleted)
	slices.Sort(out.Held)
	slices.Sort(live)

	for _, id := range live {
		subtree, err := sessionSubtree(ctx, tx, id)
		if err != nil {
			return stores.ErasedSessions{}, fmt.Errorf("erase session %s: %w", id, err)
		}
		if err := s.subtreeRefusal(ctx, txConn{tx}, subtree, id); err != nil {
			return stores.ErasedSessions{}, fmt.Errorf("erase session %s: %w", id, err)
		}
	}

	hist, err := s.historyRefs(ctx, tx, versions)
	if err != nil {
		return stores.ErasedSessions{}, err
	}
	blob, err := blobRefs(ctx, tx, live)
	if err != nil {
		return stores.ErasedSessions{}, fmt.Errorf("erase sessions: %w", err)
	}
	refs := make(map[string][]string, len(live))
	for _, id := range live {
		refs[id] = mergeRefs(hist[id], blob[id])
		out.BlobRefs = append(out.BlobRefs, refs[id]...)
	}
	if len(live) > 0 {
		entries := make([]erasedSessionRecord, 0, len(live))
		for _, id := range live {
			list := refs[id]
			if list == nil {
				list = []string{}
			}
			entries = append(entries, erasedSessionRecord{SessionID: id, BlobRefs: list})
		}
		raw, err := json.Marshal(entries)
		if err != nil {
			return stores.ErasedSessions{}, fmt.Errorf("erase sessions: %w", err)
		}
		// The upsert covers a removed id that was re-created and erased
		// again before its earlier record entry was completed.
		insertSQL := `INSERT INTO session_erased (tenant, subject, session_id, blob_refs)
			 SELECT $1, $2, r.session_id, r.blob_refs FROM jsonb_to_recordset($3::jsonb) AS r(session_id text, blob_refs jsonb)
			 ON CONFLICT (tenant, subject, session_id) DO UPDATE SET blob_refs = EXCLUDED.blob_refs`
		args := []any{tenant, subject, raw}
		if genAware {
			insertSQL = `INSERT INTO session_erased (tenant, subject, session_id, blob_refs, generation)
			 SELECT $1, $2, r.session_id, r.blob_refs, $4 FROM jsonb_to_recordset($3::jsonb) AS r(session_id text, blob_refs jsonb)
			 ON CONFLICT (tenant, subject, session_id) DO UPDATE SET blob_refs = EXCLUDED.blob_refs, generation = EXCLUDED.generation`
			args = append(args, string(generation))
		}
		if _, err := tx.Exec(ctx, insertSQL, args...); err != nil {
			return stores.ErasedSessions{}, fmt.Errorf("erase sessions: %w", err)
		}
	}
	erasing := make(map[string]bool, len(live))
	for _, id := range live {
		erasing[id] = true
	}
	for _, id := range live {
		if err := s.removeSession(ctx, tx, id, erasing, false); err != nil {
			return stores.ErasedSessions{}, fmt.Errorf("erase session %s: %w", id, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return stores.ErasedSessions{}, fmt.Errorf("erase sessions: %w", err)
	}
	out.BlobRefs = mergeRefs(out.BlobRefs)
	return out, nil
}

// historyRefs collects the blob refs of the live sessions' histories for
// the erasure record. A schema past the cutover barrier reads the row
// mirror with the load refusals; an older one reads the legacy history
// column the same way Load does, so a corrupted history refuses the
// erasure instead of yielding a partial list.
func (s *SessionLog) historyRefs(ctx context.Context, tx pgx.Tx, versions map[string]int64) (map[string][]string, error) {
	refs := make(map[string][]string, len(versions))
	if len(versions) == 0 {
		return refs, nil
	}
	ids := make([]string, 0, len(versions))
	for id := range versions {
		ids = append(ids, id)
	}
	slices.Sort(ids)

	present, err := historyBarrierPresent(ctx, txConn{tx})
	if err != nil {
		return nil, fmt.Errorf("erase sessions: %w", err)
	}
	if !present {
		rows, err := tx.Query(ctx,
			`SELECT session_id, history FROM session_record WHERE session_id = ANY($1)`, ids)
		if err != nil {
			return nil, fmt.Errorf("erase sessions: %w", err)
		}
		for rows.Next() {
			var id string
			var raw []byte
			if err := rows.Scan(&id, &raw); err != nil {
				return nil, fmt.Errorf("erase sessions: %w", err)
			}
			var envelopes []stores.RecordEnvelope
			if err := json.Unmarshal(raw, &envelopes); err != nil {
				return nil, fmt.Errorf("erase session %s: decode history: %w", id, err)
			}
			if len(envelopes) != int(versions[id]) {
				return nil, fmt.Errorf("erase session %s: history holds %d messages for version %d", id, len(envelopes), versions[id])
			}
			msgs := make([]types.Message, len(envelopes))
			for i, env := range envelopes {
				msg, err := stores.DecodeRecord[types.Message](ctx, s.reg, env)
				if err != nil {
					return nil, fmt.Errorf("erase session %s: %w", id, err)
				}
				msgs[i] = msg
			}
			refs[id] = stores.HistoryBlobRefs(msgs)
		}
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("erase sessions: %w", err)
		}
		return refs, nil
	}

	rows, err := tx.Query(ctx,
		`SELECT session_id, ordinal, envelope FROM session_message WHERE session_id = ANY($1) ORDER BY session_id, ordinal`, ids)
	if err != nil {
		return nil, fmt.Errorf("erase sessions: %w", err)
	}
	counts := make(map[string]int, len(versions))
	for rows.Next() {
		var id string
		var ordinal int64
		var env stores.RecordEnvelope
		if err := rows.Scan(&id, &ordinal, &env); err != nil {
			return nil, fmt.Errorf("erase sessions: %w", err)
		}
		counts[id]++
		if ordinal != int64(counts[id]) {
			return nil, fmt.Errorf("erase session %s: session_message ordinal %d out of sequence, expected %d", id, ordinal, counts[id])
		}
		msg, err := stores.DecodeRecord[types.Message](ctx, s.reg, env)
		if err != nil {
			return nil, fmt.Errorf("erase session %s: %w", id, err)
		}
		refs[id] = append(refs[id], stores.HistoryBlobRefs([]types.Message{msg})...)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("erase sessions: %w", err)
	}
	for _, id := range ids {
		if counts[id] != int(versions[id]) {
			return nil, fmt.Errorf("erase session %s: session_message holds %d rows for version %d", id, counts[id], versions[id])
		}
	}
	return refs, nil
}

// CompleteErasure clears the erased-session record rows of the completed
// session ids. Ids left out keep their row, so one batch finishing its own
// sessions cannot clear the record another batch still owes.
func (s *SessionLog) CompleteErasure(ctx context.Context, tenant, subject string, sessionIDs []string) error {
	return s.CompleteErasureIf(ctx, tenant, subject, "", sessionIDs)
}

// CompleteErasureIf clears only completed entries stamped with generation; an
// entry another generation stamped stays pending.
func (s *SessionLog) CompleteErasureIf(ctx context.Context, tenant, subject string, generation stores.ErasureGeneration, sessionIDs []string) error {
	if generation != "" && s.db.schemaVersion < erasureFenceSchemaVersion {
		return fmt.Errorf("complete erasure %s/%s: migration %d required: %w", tenant, subject, erasureFenceSchemaVersion, types.ErrSchemaTooOld)
	}
	var err error
	if s.db.schemaVersion >= erasureFenceSchemaVersion {
		_, err = s.db.pool.Exec(ctx,
			`DELETE FROM session_erased WHERE tenant = $1 AND subject = $2 AND generation = $3 AND session_id = ANY($4)`,
			tenant, subject, string(generation), sessionIDs)
	} else {
		_, err = s.db.pool.Exec(ctx,
			`DELETE FROM session_erased WHERE tenant = $1 AND subject = $2 AND session_id = ANY($3)`,
			tenant, subject, sessionIDs)
	}
	if err != nil {
		return fmt.Errorf("complete erasure %s/%s: %w", tenant, subject, err)
	}
	return nil
}

var (
	_ stores.ErasureCompleter           = (*SessionLog)(nil)
	_ stores.GenerationSessionEraser    = (*SessionLog)(nil)
	_ stores.GenerationErasureCompleter = (*SessionLog)(nil)
)

// EraseSessions removes the sessions' run rows with their signals and
// notices, and reports the removed run ids. The removal records every run
// in run_erased in the statement that deletes it, so an interrupted
// erasure reports the same ids again until CompleteRunErasure clears the
// ones the event log released.
func (s *Runs) EraseSessions(ctx context.Context, sessionIDs []string) ([]string, error) {
	if len(sessionIDs) == 0 {
		return nil, nil
	}
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("erase runs: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	if _, err := tx.Exec(ctx,
		`WITH removed AS (
			DELETE FROM run_record WHERE session_id = ANY($1)
			RETURNING run_id, session_id, tenant
		)
		INSERT INTO run_erased (run_id, session_id, tenant)
		SELECT run_id, session_id, tenant FROM removed
		ON CONFLICT (run_id) DO NOTHING`, sessionIDs); err != nil {
		return nil, fmt.Errorf("erase runs: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM run_signal WHERE run_id IN (SELECT run_id FROM run_erased WHERE session_id = ANY($1))`, sessionIDs); err != nil {
		return nil, fmt.Errorf("erase run signals: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM run_notice WHERE run_id IN (SELECT run_id FROM run_erased WHERE session_id = ANY($1))`, sessionIDs); err != nil {
		return nil, fmt.Errorf("erase run notices: %w", err)
	}
	rows, err := tx.Query(ctx,
		`SELECT run_id FROM run_erased WHERE session_id = ANY($1) ORDER BY run_id`, sessionIDs)
	if err != nil {
		return nil, fmt.Errorf("erase runs: %w", err)
	}
	var runIDs []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("erase runs: %w", err)
		}
		runIDs = append(runIDs, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("erase runs: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("erase runs: %w", err)
	}
	return runIDs, nil
}

// EraseRuns removes every event of the named runs and reports how many
// were removed.
func (s *EventLog) EraseRuns(ctx context.Context, runIDs []string) (int, error) {
	if len(runIDs) == 0 {
		return 0, nil
	}
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("erase events: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	tag, err := tx.Exec(ctx, `DELETE FROM event_record WHERE run_id = ANY($1)`, runIDs)
	if err != nil {
		return 0, fmt.Errorf("erase events: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM event_compaction_publication WHERE run_id = ANY($1)`, runIDs); err != nil {
		return 0, fmt.Errorf("erase events: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM event_seq WHERE run_id = ANY($1)`, runIDs); err != nil {
		return 0, fmt.Errorf("erase event sequences: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("erase events: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// EraseSessions removes every checkpoint left for the named sessions and
// returns the removed checkpoints, so blob refs can be reported.
func (s *Checkpoints) EraseSessions(ctx context.Context, sessionIDs []string) ([]stores.Checkpoint, error) {
	if len(sessionIDs) == 0 {
		return nil, nil
	}
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("erase checkpoints: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	rows, err := tx.Query(ctx,
		`SELECT payload FROM checkpoint_record WHERE session_id = ANY($1)`, sessionIDs)
	if err != nil {
		return nil, fmt.Errorf("erase checkpoints: %w", err)
	}
	var erased []stores.Checkpoint
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return nil, fmt.Errorf("erase checkpoints: %w", err)
		}
		cp, err := s.decode(ctx, &checkpointRow{payload: payload})
		if err != nil {
			return nil, fmt.Errorf("erase checkpoints: %w", err)
		}
		erased = append(erased, cp)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("erase checkpoints: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM checkpoint_record WHERE session_id = ANY($1)`, sessionIDs); err != nil {
		return nil, fmt.Errorf("erase checkpoints: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("erase checkpoints: %w", err)
	}
	slices.SortFunc(erased, func(a, b stores.Checkpoint) int { return strings.Compare(a.RunID, b.RunID) })
	return erased, nil
}

// EraseSessions removes the journal entries recorded for the named
// sessions and reports how many were removed.
func (j *Journal) EraseSessions(ctx context.Context, sessionIDs []string) (int, error) {
	if len(sessionIDs) == 0 {
		return 0, nil
	}
	tag, err := j.db.pool.Exec(ctx, `DELETE FROM journal_record WHERE session_id = ANY($1)`, sessionIDs)
	if err != nil {
		return 0, fmt.Errorf("erase journal: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

// EraseSubject also removes the subject's orphaned notes after a retention purge.
func (s *Notes) EraseSubject(ctx context.Context, tenant, subject string, _ []string) ([]string, error) {
	if _, err := s.db.pool.Exec(ctx,
		`DELETE FROM notes_record n WHERE n.tenant = $1 AND n.subject = $2 AND (
		    n.scope = $3
		    OR (n.scope = $4 AND NOT EXISTS (
			SELECT 1 FROM session_record s
			WHERE s.session_id = n.session
			  AND s.owner->>'Tenant' = n.tenant AND s.owner->>'Subject' = n.subject
		    ))
		)`,
		tenant, subject, int(stores.ScopeSubject), int(stores.ScopeSession)); err != nil {
		return nil, fmt.Errorf("erase notes: %w", err)
	}
	return nil, nil
}

// DeleteSessionDependents drops notes owned by the session's current owner.
func (s *Notes) DeleteSessionDependents(ctx context.Context, sessionID string) error {
	if _, err := s.db.pool.Exec(ctx,
		`DELETE FROM notes_record n USING session_record s
		 WHERE n.scope = $1 AND n.session = $2 AND s.session_id = n.session
		   AND s.owner->>'Tenant' = n.tenant AND s.owner->>'Subject' = n.subject`,
		int(stores.ScopeSession), sessionID); err != nil {
		return fmt.Errorf("delete notes of session %s: %w", sessionID, err)
	}
	return nil
}

func (s *Notes) deleteOwnedSessionNotes(ctx context.Context, tx pgx.Tx, sessionID string, owner types.SessionOwner) error {
	if _, err := tx.Exec(ctx,
		`DELETE FROM notes_record WHERE scope = $1 AND session = $2 AND tenant = $3 AND subject = $4`,
		int(stores.ScopeSession), sessionID, owner.Tenant, owner.Subject); err != nil {
		return fmt.Errorf("delete notes of session %s: %w", sessionID, err)
	}
	return nil
}

// CopySessionDependents carries nothing: session-scope notes belong to the
// session that wrote them, so a fork starts with an empty notes map.
func (s *Notes) CopySessionDependents(ctx context.Context, from, to string) error {
	return nil
}

// Delete removes one tenant/session map; a missing map is already erased.
func (s *RedactionMaps) Delete(ctx context.Context, tenant, session string) error {
	if _, err := s.db.pool.Exec(ctx,
		`DELETE FROM redaction_map WHERE tenant = $1 AND session = $2`, tenant, session); err != nil {
		return fmt.Errorf("delete redaction map %s/%s: %w", tenant, session, err)
	}
	return nil
}

// EraseSessions implements RedactionMapBatchEraser: one statement drops the
// named sessions' maps and reports their entry counts.
func (s *RedactionMaps) EraseSessions(ctx context.Context, tenant string, sessions []string) (int, error) {
	if len(sessions) == 0 {
		return 0, nil
	}
	rows, err := s.db.pool.Query(ctx,
		`DELETE FROM redaction_map WHERE tenant = $1 AND session = ANY($2) RETURNING payload`, tenant, sessions)
	if err != nil {
		return 0, fmt.Errorf("erase redaction maps: %w", err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return n, fmt.Errorf("erase redaction maps: %w", err)
		}
		m, err := decode[types.RedactionMap](ctx, s.schemas, payload)
		if err != nil {
			return n, fmt.Errorf("erase redaction maps: %w", err)
		}
		n += len(m.Entries)
	}
	if err := rows.Err(); err != nil {
		return n, fmt.Errorf("erase redaction maps: %w", err)
	}
	return n, nil
}

var _ stores.RedactionMapBatchEraser = (*RedactionMaps)(nil)

func blobRefs(ctx context.Context, tx pgx.Tx, sessionIDs []string) (map[string][]string, error) {
	if len(sessionIDs) == 0 {
		return nil, nil
	}
	rows, err := tx.Query(ctx,
		`SELECT session_id, blob_ref FROM session_blob
		 WHERE session_id = ANY($1) ORDER BY session_id, blob_ref`, sessionIDs)
	if err != nil {
		return nil, fmt.Errorf("list blob refs: %w", err)
	}
	defer rows.Close()
	refs := make(map[string][]string)
	for rows.Next() {
		var id, ref string
		if err := rows.Scan(&id, &ref); err != nil {
			return nil, fmt.Errorf("list blob refs: %w", err)
		}
		refs[id] = append(refs[id], ref)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("list blob refs: %w", err)
	}
	return refs, nil
}

// mergeRefs concatenates blob-ref lists, then sorts and compacts once.
func mergeRefs(lists ...[]string) []string {
	var out []string
	for _, list := range lists {
		out = append(out, list...)
	}
	slices.Sort(out)
	return slices.Compact(out)
}
