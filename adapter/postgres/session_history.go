package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// HistoryBarrier records the instant the bridge took ownership of the row
// mirror and how much of the backfill verification proved. One row exists
// per schema under the fixed singleton key.
type HistoryBarrier struct {
	CutoverAt        time.Time
	RowsVerified     int64
	SessionsVerified int64
}

// ReadHistoryBarrier reports the schema's bridge cutover record. A schema
// without the barrier table or the barrier row reads as absent, so callers
// below migration 10 and callers before the cutover share one answer.
func ReadHistoryBarrier(ctx context.Context, pool *pgxpool.Pool, schema string) (HistoryBarrier, bool, error) {
	schema = historySchema(schema)
	var b HistoryBarrier
	err := pool.QueryRow(ctx,
		`SELECT cutover_at, rows_verified, sessions_verified FROM `+quoteIdent(schema)+`.session_message_barrier WHERE singleton`).
		Scan(&b.CutoverAt, &b.RowsVerified, &b.SessionsVerified)
	switch {
	case errors.Is(err, pgx.ErrNoRows), errUndefinedTable(err):
		return HistoryBarrier{}, false, nil
	case err != nil:
		return HistoryBarrier{}, false, fmt.Errorf("read history barrier in %s: %w", schema, err)
	}
	return b, true, nil
}

// WriteHistoryBarrier upserts the single bridge cutover record.
func WriteHistoryBarrier(ctx context.Context, pool *pgxpool.Pool, schema string, b HistoryBarrier) error {
	schema = historySchema(schema)
	if _, err := pool.Exec(ctx, `
INSERT INTO `+quoteIdent(schema)+`.session_message_barrier (singleton, cutover_at, rows_verified, sessions_verified)
VALUES (true, $1, $2, $3)
ON CONFLICT (singleton) DO UPDATE
SET cutover_at = EXCLUDED.cutover_at,
    rows_verified = EXCLUDED.rows_verified,
    sessions_verified = EXCLUDED.sessions_verified`,
		b.CutoverAt, b.RowsVerified, b.SessionsVerified); err != nil {
		return fmt.Errorf("write history barrier in %s: %w", schema, err)
	}
	return nil
}

// ErrHistoryCutoverRequired refuses a row-only write against a schema the
// bridge has not cut over yet.
var ErrHistoryCutoverRequired = errors.New("history cutover barrier missing: run CutoverHistory before row-only writes")

// historyBarrierPresent reports the caller's transaction-visible cutover
// record. A schema without the barrier table or the barrier row reads as
// absent, matching ReadHistoryBarrier.
func historyBarrierPresent(ctx context.Context, q executor) (bool, error) {
	var present bool
	if err := q.QueryRow(ctx, `SELECT to_regclass('session_message_barrier') IS NOT NULL`).Scan(&present); err != nil {
		return false, fmt.Errorf("read history barrier: %w", err)
	}
	if !present {
		return false, nil
	}
	err := q.QueryRow(ctx, `SELECT true FROM session_message_barrier WHERE singleton`).Scan(&present)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("read history barrier: %w", err)
	}
	return present, nil
}

// loadSessionRows reads a session's mirrored messages in ordinal order and
// refuses any gap, duplicate or surplus against the session version, so a
// corrupted mirror never yields a partial history.
func loadSessionRows(ctx context.Context, tx pgx.Tx, sessionID string, version int64) ([]stores.RecordEnvelope, error) {
	rows, err := tx.Query(ctx,
		`SELECT ordinal, envelope FROM session_message WHERE session_id = $1 ORDER BY ordinal`, sessionID)
	if err != nil {
		return nil, fmt.Errorf("read session %s messages: %w", sessionID, err)
	}
	defer rows.Close()
	var out []stores.RecordEnvelope
	for i := int64(1); rows.Next(); i++ {
		var ordinal int64
		var env stores.RecordEnvelope
		if err := rows.Scan(&ordinal, &env); err != nil {
			return nil, fmt.Errorf("scan session %s message: %w", sessionID, err)
		}
		if ordinal != i {
			return nil, fmt.Errorf("session %s: session_message ordinal %d out of sequence, expected %d", sessionID, ordinal, i)
		}
		out = append(out, env)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read session %s messages: %w", sessionID, err)
	}
	if int64(len(out)) != version {
		return nil, fmt.Errorf("session %s: session_message holds %d rows for version %d", sessionID, len(out), version)
	}
	return out, nil
}

func errUndefinedTable(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "42P01"
	}
	return false
}

// historyLength counts the record envelopes stored in one session history.
func historyLength(raw json.RawMessage) (int64, error) {
	var envs []stores.RecordEnvelope
	if err := json.Unmarshal(raw, &envs); err != nil {
		return 0, fmt.Errorf("decode history: %w", err)
	}
	return int64(len(envs)), nil
}

// checkBridgeHistory refuses a session whose stored history length no
// longer matches its version, so a bridge write never anchors row ordinals
// to a history the row mirror cannot reproduce.
func checkBridgeHistory(sessionID string, history json.RawMessage, version int64) error {
	n, err := historyLength(history)
	if err != nil {
		return fmt.Errorf("session %s: %w", sessionID, err)
	}
	if n != version {
		return fmt.Errorf("session %s: history holds %d messages for version %d: bridge skew", sessionID, n, version)
	}
	return nil
}

// envelopeList assigns ids and wraps every message in a record envelope.
func envelopeList(ctx context.Context, msgs []types.Message) ([]stores.RecordEnvelope, error) {
	out := make([]stores.RecordEnvelope, len(msgs))
	for i := range msgs {
		id, err := messageID()
		if err != nil {
			return nil, err
		}
		msgs[i].ID = id
		raw, err := json.Marshal(msgs[i])
		if err != nil {
			return nil, fmt.Errorf("append message: %w", err)
		}
		out[i] = stores.RecordEnvelope{Shape: "Message", SchemaVersion: int(stores.CurrentSchemaVersion), Payload: raw}
	}
	return out, nil
}

// historyJSON encodes record envelopes as one history document.
func historyJSON(envs []stores.RecordEnvelope) (json.RawMessage, error) {
	raw, err := json.Marshal(envs)
	if err != nil {
		return nil, fmt.Errorf("encode history: %w", err)
	}
	return raw, nil
}

// envelopeMessageID reads the message identity an envelope carries;
// types.Message has no json tags, so the payload field stays uppercase ID.
func envelopeMessageID(env stores.RecordEnvelope) (string, error) {
	var msg types.Message
	if err := json.Unmarshal(env.Payload, &msg); err != nil {
		return "", fmt.Errorf("decode message: %w", err)
	}
	return msg.ID, nil
}

// jsonEqual compares two JSON documents by value, so jsonb's key
// reordering never fails a byte-level comparison.
func jsonEqual(a, b []byte) bool {
	var av, bv any
	if json.Unmarshal(a, &av) != nil || json.Unmarshal(b, &bv) != nil {
		return false
	}
	return reflect.DeepEqual(av, bv)
}

// insertSessionMessageRows mirrors the appended envelopes into
// session_message at consecutive ordinals inside the session write
// transaction. A conflicting row is re-read and compared by value: an
// identical stored envelope is an idempotent replay, a divergent one is
// mirror corruption the append refuses.
func insertSessionMessageRows(ctx context.Context, tx pgx.Tx, sessionID string, first int64, envs []stores.RecordEnvelope) error {
	for i, env := range envs {
		ordinal := first + int64(i)
		id, err := envelopeMessageID(env)
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `
INSERT INTO session_message (session_id, ordinal, message_id, envelope)
VALUES ($1, $2, $3, $4)
ON CONFLICT (session_id, ordinal) DO NOTHING`,
			sessionID, ordinal, id, env)
		if err != nil {
			return fmt.Errorf("insert session message %s/%d: %w", sessionID, ordinal, err)
		}
		if tag.RowsAffected() > 0 {
			continue
		}
		var stored json.RawMessage
		if err := tx.QueryRow(ctx,
			`SELECT envelope FROM session_message WHERE session_id = $1 AND ordinal = $2`,
			sessionID, ordinal).Scan(&stored); err != nil {
			return fmt.Errorf("read stored session message %s/%d: %w", sessionID, ordinal, err)
		}
		fresh, err := json.Marshal(env)
		if err != nil {
			return fmt.Errorf("encode session message %s/%d: %w", sessionID, ordinal, err)
		}
		if !jsonEqual(stored, fresh) {
			return fmt.Errorf("session %s ordinal %d: stored message diverges from bridge envelope", sessionID, ordinal)
		}
	}
	return nil
}
