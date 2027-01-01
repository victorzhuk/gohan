package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

const (
	notesRetentionSchemaVersion = 12
	notesClockSchemaVersion     = 13
)

type notesRetentionPurger interface {
	PurgeNotes(ctx context.Context, tenant string, cutoff time.Time, protected []string) (int, error)
}

// Notes is the versioned notes primitive on Postgres. Read is
// unconditional; Write is a compare-and-swap on the stored version.
type Notes struct {
	db *DB
}

// NewNotes builds the notes store on db.
func NewNotes(db *DB) *Notes {
	return &Notes{db: db}
}

// Read returns the notes and their version for the key; a missing record
// reads as empty at version 0.
func (s *Notes) Read(ctx context.Context, key stores.NotesKey) (string, int64, error) {
	var notes string
	var version int64
	err := s.db.pool.QueryRow(ctx,
		`SELECT notes, version FROM notes_record WHERE scope = $1 AND tenant = $2 AND subject = $3 AND session = $4`,
		int(key.Scope), key.Tenant, key.Subject, key.Session).Scan(&notes, &version)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", 0, nil
	}
	if err != nil {
		return "", 0, fmt.Errorf("read notes %v: %w", key, err)
	}
	return notes, version, nil
}

// Write swaps the notes when expectedVersion still matches the stored one;
// the loser of a race fails with types.ErrVersionConflict.
func (s *Notes) Write(ctx context.Context, key stores.NotesKey, expectedVersion int64, notes string) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, fmt.Errorf("write notes %v: %w", key, err)
	}
	if s.db.schemaVersion < notesClockSchemaVersion {
		if expectedVersion == 0 {
			return s.insert(ctx, poolConn{s.db.pool}, key, notes, nil)
		}
		return s.update(ctx, poolConn{s.db.pool}, key, expectedVersion, notes, nil)
	}
	now, err := s.db.now(ctx, poolConn{s.db.pool})
	if err != nil {
		return 0, fmt.Errorf("write notes %v: %w", key, err)
	}
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("write notes %v: %w", key, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	q := txConn{tx}
	if _, err := q.Exec(ctx, `SELECT set_config('gohan.notes_written_at', $1, true)`, now.UTC().Format(time.RFC3339Nano)); err != nil {
		return 0, fmt.Errorf("write notes %v: %w", key, err)
	}
	var version int64
	if expectedVersion == 0 {
		version, err = s.insert(ctx, q, key, notes, &now)
	} else {
		version, err = s.update(ctx, q, key, expectedVersion, notes, &now)
	}
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("write notes %v: %w", key, err)
	}
	return version, nil
}

// PurgeNotes expires the tenant's notes at or before cutoff, excluding
// protected sessions. Session row locks order expiry against hold updates.
func (s *Notes) PurgeNotes(ctx context.Context, tenant string, cutoff time.Time, protected []string) (int, error) {
	if s.db.schemaVersion < notesRetentionSchemaVersion {
		return 0, fmt.Errorf("purge notes: migration %d required: %w", notesRetentionSchemaVersion, types.ErrSchemaTooOld)
	}
	tag, err := s.db.pool.Exec(ctx, `
		WITH candidate_sessions AS MATERIALIZED (
			SELECT s.session_id, s.owner, s.payload
			FROM session_record s
			WHERE s.owner->>'Tenant' = $1 AND EXISTS (
				SELECT 1 FROM notes_record n
				WHERE n.tenant = $1 AND n.written_at <= $2 AND n.scope = $4 AND n.session = s.session_id
			)
			ORDER BY s.session_id FOR SHARE
		)
		DELETE FROM notes_record n
		WHERE n.tenant = $1 AND n.written_at <= $2
		  AND (n.scope <> $4 OR (
			NOT COALESCE(n.session = ANY($3::text[]), false)
			AND NOT EXISTS (
				SELECT 1 FROM candidate_sessions s
				WHERE s.session_id = n.session
				  AND s.owner->>'Subject' = n.subject
				  AND COALESCE(convert_from(s.payload, 'UTF8')::jsonb->'payload'->>'hold', '') <> ''
			)
		  ))`, tenant, cutoff, protected, int(stores.ScopeSession))
	if err != nil {
		return 0, fmt.Errorf("purge notes: %w", err)
	}
	return int(tag.RowsAffected()), nil
}

func (s *Notes) insert(ctx context.Context, q executor, key stores.NotesKey, notes string, writtenAt *time.Time) (int64, error) {
	var version int64
	var err error
	if writtenAt == nil {
		err = q.QueryRow(ctx,
			`INSERT INTO notes_record (scope, tenant, subject, session, notes, version)
			 VALUES ($1, $2, $3, $4, $5, 1)
			 ON CONFLICT (scope, tenant, subject, session)
			 DO UPDATE SET notes = $5, version = 1
			 WHERE notes_record.version = 0
			 RETURNING version`,
			int(key.Scope), key.Tenant, key.Subject, key.Session, notes).Scan(&version)
	} else {
		err = q.QueryRow(ctx,
			`INSERT INTO notes_record (scope, tenant, subject, session, notes, version, written_at)
			 VALUES ($1, $2, $3, $4, $5, 1, $6)
			 ON CONFLICT (scope, tenant, subject, session)
			 DO UPDATE SET notes = $5, version = 1, written_at = $6
			 WHERE notes_record.version = 0
			 RETURNING version`,
			int(key.Scope), key.Tenant, key.Subject, key.Session, notes, *writtenAt).Scan(&version)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, conflict(key, 0)
	}
	if err != nil {
		return 0, fmt.Errorf("write notes %v: %w", key, err)
	}
	return version, nil
}

func (s *Notes) update(ctx context.Context, q executor, key stores.NotesKey, expected int64, notes string, writtenAt *time.Time) (int64, error) {
	var tag commandTag
	var err error
	if writtenAt == nil {
		tag, err = q.Exec(ctx,
			`UPDATE notes_record SET notes = $5, version = $6
			 WHERE scope = $1 AND tenant = $2 AND subject = $3 AND session = $4 AND version = $6 - 1`,
			int(key.Scope), key.Tenant, key.Subject, key.Session, notes, expected+1)
	} else {
		tag, err = q.Exec(ctx,
			`UPDATE notes_record SET notes = $5, version = $6, written_at = $7
			 WHERE scope = $1 AND tenant = $2 AND subject = $3 AND session = $4 AND version = $6 - 1`,
			int(key.Scope), key.Tenant, key.Subject, key.Session, notes, expected+1, *writtenAt)
	}
	if err != nil {
		return 0, fmt.Errorf("write notes %v: %w", key, err)
	}
	if tag.RowsAffected() == 0 {
		return 0, conflict(key, expected)
	}
	return expected + 1, nil
}

func conflict(key stores.NotesKey, expected int64) error {
	return fmt.Errorf("write notes %v at version %d: %w", key, expected, types.ErrVersionConflict)
}
