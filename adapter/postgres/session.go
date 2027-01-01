package postgres

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

const (
	scopeSessionRead  = "session:read"
	scopeSessionWrite = "session:write"
	scopeSessionHold  = "session:hold"

	defaultSessionPage = 25
	maxSessionPage     = 200
	archivedRetention  = 180 * 24 * time.Hour
)

// SessionLog persists message history per session on Postgres and carries
// the optional SessionIndex listing surface.
type SessionLog struct {
	db         *DB
	reg        *stores.SchemaRegistry
	principals stores.PrincipalSource
	dependents []stores.SessionDependent
	leases     stores.SessionLeaseHolder
	audit      stores.AuditLog

	historyRows  bool
	rowOnlyWrite bool
}

// SessionLogOption configures NewSessionLog.
type SessionLogOption func(*SessionLog)

// WithSessionPrincipals injects the principal extractor the ownership
// checks use; the harness wiring supplies the seam's extractor.
func WithSessionPrincipals(src stores.PrincipalSource) SessionLogOption {
	return func(s *SessionLog) { s.principals = src }
}

// WithSessionDependents registers stores that follow the delete cascade.
func WithSessionDependents(d ...stores.SessionDependent) SessionLogOption {
	return func(s *SessionLog) { s.dependents = append(s.dependents, d...) }
}

// WithSessionLeases injects the lease holder consulted before a delete.
func WithSessionLeases(l stores.SessionLeaseHolder) SessionLogOption {
	return func(s *SessionLog) { s.leases = l }
}

// WithSessionAudit attaches the trail that receives hold_set and
// hold_cleared records for every hold transition.
func WithSessionAudit(a stores.AuditLog) SessionLogOption {
	return func(s *SessionLog) { s.audit = a }
}

// WithHistoryRows reads session history from the session_message row
// mirror once the schema's cutover barrier exists; without a barrier the
// legacy history column stays the authority.
func WithHistoryRows() SessionLogOption {
	return func(s *SessionLog) { s.historyRows = true }
}

// WithRowOnlyWrites writes appended envelopes only to the session_message
// row mirror and the session metadata, never to the legacy history column.
// The schema's cutover barrier must exist before the first write, and
// history reads follow the row mirror once it does.
func WithRowOnlyWrites() SessionLogOption {
	return func(s *SessionLog) { s.rowOnlyWrite = true }
}

// NewSessionLog builds the session store on db.
func NewSessionLog(db *DB, opts ...SessionLogOption) *SessionLog {
	s := &SessionLog{db: db, reg: stores.NewSchemaRegistry(), principals: types.PrincipalFrom}
	for _, o := range opts {
		o(s)
	}
	return s
}

type sessionMetaRecord struct {
	Title        string                `json:"title,omitempty"`
	TitleLocked  bool                  `json:"title_locked,omitempty"`
	Pinned       bool                  `json:"pinned,omitempty"`
	Flow         string                `json:"flow,omitempty"`
	Control      stores.SessionControl `json:"control,omitempty"`
	Hold         string                `json:"hold,omitempty"`
	Handoff      *types.HandoffContext `json:"handoff,omitempty"`
	CreatedAt    time.Time             `json:"created_at"`
	LastActivity time.Time             `json:"last_activity"`
	Messages     int                   `json:"messages"`
}

type sessionRow struct {
	id       string
	owner    types.SessionOwner
	kind     stores.SessionKind
	archived bool
	version  int64
	forked   *stores.ForkPoint
	history  json.RawMessage
	payload  []byte
}

func scanSessionRow(row pgx.Row) (*sessionRow, error) {
	var r sessionRow
	var owner []byte
	err := row.Scan(&r.id, &owner, &r.kind, &r.archived, &r.version, &r.forked, &r.history, &r.payload)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(owner, &r.owner); err != nil {
		return nil, fmt.Errorf("decode session owner: %w", err)
	}
	return &r, nil
}

const sessionColumns = `session_id, owner, kind, archived, version, forked_from, history, payload`

const sessionMetaColumns = `session_id, owner, kind, archived, version, forked_from, payload`

func scanSessionMetaRow(row pgx.Row) (*sessionRow, error) {
	var r sessionRow
	var owner []byte
	err := row.Scan(&r.id, &owner, &r.kind, &r.archived, &r.version, &r.forked, &r.payload)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(owner, &r.owner); err != nil {
		return nil, fmt.Errorf("decode session owner: %w", err)
	}
	return &r, nil
}

func scanSessionMetaRowStamp(row pgx.Row) (*sessionRow, time.Time, error) {
	var r sessionRow
	var owner []byte
	var now time.Time
	err := row.Scan(&r.id, &owner, &r.kind, &r.archived, &r.version, &r.forked, &r.payload, &now)
	if err != nil {
		return nil, time.Time{}, err
	}
	if err := json.Unmarshal(owner, &r.owner); err != nil {
		return nil, time.Time{}, fmt.Errorf("decode session owner: %w", err)
	}
	return &r, now, nil
}

// scanSessionRowStamp scans the session columns plus the statement's
// trailing store-instant column, so the caller reads one clock evaluation
// with the locked row.
func scanSessionRowStamp(row pgx.Row) (*sessionRow, time.Time, error) {
	var r sessionRow
	var owner []byte
	var now time.Time
	err := row.Scan(&r.id, &owner, &r.kind, &r.archived, &r.version, &r.forked, &r.history, &r.payload, &now)
	if err != nil {
		return nil, time.Time{}, err
	}
	if err := json.Unmarshal(owner, &r.owner); err != nil {
		return nil, time.Time{}, fmt.Errorf("decode session owner: %w", err)
	}
	return &r, now, nil
}

func (s *SessionLog) principal(ctx context.Context) (types.Principal, error) {
	if s.principals == nil {
		return types.Principal{}, types.ErrNoPrincipal
	}
	p, ok := s.principals(ctx)
	if !ok {
		return types.Principal{}, types.ErrNoPrincipal
	}
	return p, nil
}

func checkSessionAccess(p types.Principal, owner types.SessionOwner, scope string) error {
	if p.Tenant != owner.Tenant {
		return fmt.Errorf("tenant %s: %w", p.Tenant, types.ErrSessionForbidden)
	}
	if p.Subject != owner.Subject && !slices.Contains(p.Scopes, scope) {
		return fmt.Errorf("subject %s: %w", p.Subject, types.ErrSessionForbidden)
	}
	return nil
}

func (s *SessionLog) getSession(ctx context.Context, q executor, sessionID, scope string) (*sessionRow, types.Principal, time.Time, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return nil, types.Principal{}, time.Time{}, err
	}
	tsExpr, tsArgs := s.db.clockExpr(2)
	r, now, err := scanSessionRowStamp(q.QueryRow(ctx,
		`SELECT `+sessionColumns+`, `+tsExpr+` FROM session_record WHERE session_id = $1 FOR UPDATE`,
		append([]any{sessionID}, tsArgs...)...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, p, time.Time{}, fmt.Errorf("session %s: %w", sessionID, stores.ErrSessionNotFound)
	}
	if err != nil {
		return nil, types.Principal{}, time.Time{}, fmt.Errorf("load session %s: %w", sessionID, err)
	}
	if err := checkSessionAccess(p, r.owner, scope); err != nil {
		return nil, types.Principal{}, time.Time{}, fmt.Errorf("session %s: %w", sessionID, err)
	}
	return r, p, now, nil
}

// getSessionMeta reads the session metadata under the row lock, so the
// writers that follow mutate the row they read.
func (s *SessionLog) getSessionMeta(ctx context.Context, q executor, sessionID, scope string) (*sessionRow, types.Principal, time.Time, error) {
	return s.readSessionMeta(ctx, q, sessionID, scope, true)
}

// readSessionMeta reads the session metadata and its store instant; the
// control read takes no lock, so an entry's control gate cannot block
// behind a writer holding the row.
func (s *SessionLog) readSessionMeta(ctx context.Context, q executor, sessionID, scope string, lock bool) (*sessionRow, types.Principal, time.Time, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return nil, types.Principal{}, time.Time{}, err
	}
	tsExpr, tsArgs := s.db.clockExpr(2)
	query := `SELECT ` + sessionMetaColumns + `, ` + tsExpr + ` FROM session_record WHERE session_id = $1`
	if lock {
		query += ` FOR UPDATE`
	}
	r, now, err := scanSessionMetaRowStamp(q.QueryRow(ctx, query,
		append([]any{sessionID}, tsArgs...)...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, p, time.Time{}, fmt.Errorf("session %s: %w", sessionID, stores.ErrSessionNotFound)
	}
	if err != nil {
		return nil, types.Principal{}, time.Time{}, fmt.Errorf("load session %s: %w", sessionID, err)
	}
	if err := checkSessionAccess(p, r.owner, scope); err != nil {
		return nil, types.Principal{}, time.Time{}, fmt.Errorf("session %s: %w", sessionID, err)
	}
	return r, p, now, nil
}

func (s *SessionLog) meta(ctx context.Context, r *sessionRow) (sessionMetaRecord, error) {
	return decodeSessionMeta(r.payload)
}

func messageID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("mint message id: %w", err)
	}
	return "m" + hex.EncodeToString(raw[:]), nil
}

// Load replays the recorded history, decoding every message envelope
// through the schema registry. A row-read mode reads the session row, the
// cutover barrier and the row mirror in one read-only repeatable-read
// transaction; a barrier makes the mirror the authority, a missing barrier
// falls back to the legacy history column.
func (s *SessionLog) Load(ctx context.Context, sessionID string) (stores.History, error) {
	if s.historyRows || s.rowOnlyWrite {
		return s.loadRows(ctx, sessionID)
	}
	r, _, _, err := s.getSession(ctx, poolConn{s.db.pool}, sessionID, scopeSessionRead)
	if err != nil {
		return stores.History{}, err
	}
	var envelopes []stores.RecordEnvelope
	if err := json.Unmarshal(r.history, &envelopes); err != nil {
		return stores.History{}, fmt.Errorf("decode session %s history: %w", sessionID, err)
	}
	return s.decodeHistory(ctx, sessionID, r, envelopes)
}

func (s *SessionLog) loadRows(ctx context.Context, sessionID string) (stores.History, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return stores.History{}, err
	}
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return stores.History{}, fmt.Errorf("load session %s: %w", sessionID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	if _, err := tx.Exec(ctx, `SET TRANSACTION ISOLATION LEVEL REPEATABLE READ READ ONLY`); err != nil {
		return stores.History{}, fmt.Errorf("load session %s: %w", sessionID, err)
	}
	present, err := historyBarrierPresent(ctx, txConn{tx})
	if err != nil {
		return stores.History{}, fmt.Errorf("load session %s: %w", sessionID, err)
	}
	columns, scan := sessionColumns, scanSessionRow
	if present {
		columns, scan = sessionMetaColumns, scanSessionMetaRow
	}
	r, err := scan(tx.QueryRow(ctx,
		`SELECT `+columns+` FROM session_record WHERE session_id = $1`, sessionID))
	if errors.Is(err, pgx.ErrNoRows) {
		return stores.History{}, fmt.Errorf("session %s: %w", sessionID, stores.ErrSessionNotFound)
	}
	if err != nil {
		return stores.History{}, fmt.Errorf("load session %s: %w", sessionID, err)
	}
	if err := checkSessionAccess(p, r.owner, scopeSessionRead); err != nil {
		return stores.History{}, fmt.Errorf("session %s: %w", sessionID, err)
	}
	if !present {
		var envelopes []stores.RecordEnvelope
		if err := json.Unmarshal(r.history, &envelopes); err != nil {
			return stores.History{}, fmt.Errorf("decode session %s history: %w", sessionID, err)
		}
		return s.decodeHistory(ctx, sessionID, r, envelopes)
	}
	rows, err := loadSessionRows(ctx, tx, sessionID, r.version)
	if err != nil {
		return stores.History{}, fmt.Errorf("load session %s: %w", sessionID, err)
	}
	return s.decodeHistory(ctx, sessionID, r, rows)
}

func (s *SessionLog) decodeHistory(ctx context.Context, sessionID string, r *sessionRow, envelopes []stores.RecordEnvelope) (stores.History, error) {
	msgs := make([]types.Message, len(envelopes))
	for i, env := range envelopes {
		msg, err := stores.DecodeRecord[types.Message](ctx, s.reg, env)
		if err != nil {
			return stores.History{}, err
		}
		msgs[i] = msg
	}
	return stores.History{Owner: r.owner, Version: r.version, ForkedFrom: r.forked, Messages: msgs}, nil
}

// Meta reads one row of the session index for an authorized principal.
func (s *SessionLog) Meta(ctx context.Context, sessionID string) (stores.SessionMeta, error) {
	r, _, _, err := s.getSessionMeta(ctx, poolConn{s.db.pool}, sessionID, scopeSessionRead)
	if err != nil {
		return stores.SessionMeta{}, err
	}
	meta, err := s.meta(ctx, r)
	if err != nil {
		return stores.SessionMeta{}, err
	}
	return sessionMetaOf(r, meta), nil
}

// sessionMetaOf maps one decoded row and its payload record to the index
// shape retention and Meta read.
func sessionMetaOf(r *sessionRow, meta sessionMetaRecord) stores.SessionMeta {
	return stores.SessionMeta{
		ID: r.id, Owner: r.owner, Title: meta.Title, TitleLocked: meta.TitleLocked,
		Archived: r.archived, Pinned: meta.Pinned, Flow: meta.Flow, Kind: r.kind,
		ForkedFrom: r.forked, Messages: meta.Messages,
		CreatedAt: meta.CreatedAt, LastActivity: meta.LastActivity,
		Control: meta.Control, Hold: meta.Hold, Handoff: derefHandoff(meta.Handoff),
	}
}

// Owner reports the session owner to a principal the session admits for
// metadata reads: the owner, or the owner's tenant with a session read,
// write or control scope. Only the owner column is read.
func (s *SessionLog) Owner(ctx context.Context, sessionID string) (types.SessionOwner, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return types.SessionOwner{}, err
	}
	var owner []byte
	err = poolConn{s.db.pool}.QueryRow(ctx,
		`SELECT owner FROM session_record WHERE session_id = $1`, sessionID).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		return types.SessionOwner{}, fmt.Errorf("session %s: %w", sessionID, stores.ErrSessionNotFound)
	}
	if err != nil {
		return types.SessionOwner{}, fmt.Errorf("load session %s: %w", sessionID, err)
	}
	var o types.SessionOwner
	if err := json.Unmarshal(owner, &o); err != nil {
		return types.SessionOwner{}, fmt.Errorf("decode session owner: %w", err)
	}
	for _, scope := range []string{scopeSessionRead, scopeSessionWrite, types.ScopeSessionControl} {
		if checkSessionAccess(p, o, scope) == nil {
			return o, nil
		}
	}
	return types.SessionOwner{}, fmt.Errorf("session %s: %w", sessionID, types.ErrSessionForbidden)
}

var (
	_ stores.SessionMetaReader   = (*SessionLog)(nil)
	_ gohan.SessionControlReader = (*SessionLog)(nil)
	_ gohan.SessionControlWriter = (*SessionLog)(nil)
)

// Control reports the stored control state. A session that has no first
// append yet runs under agent control, so an absent row is not an error.
// The read takes no row lock.
func (s *SessionLog) Control(ctx context.Context, sessionID string) (stores.SessionControl, error) {
	r, _, _, err := s.readSessionMeta(ctx, poolConn{s.db.pool}, sessionID, scopeSessionRead, false)
	if errors.Is(err, stores.ErrSessionNotFound) {
		return stores.ControlAgent, nil
	}
	if err != nil {
		return stores.ControlAgent, err
	}
	meta, err := s.meta(ctx, r)
	if err != nil {
		return stores.ControlAgent, err
	}
	return meta.Control, nil
}

// SetControl moves the session between agent and human control under the
// locked row, so a concurrent append cannot drop the write.
func (s *SessionLog) SetControl(ctx context.Context, sessionID string, control stores.SessionControl) error {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("set session %s control: %w", sessionID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	// Admission follows the target value: ControlHandoffRequested is the
	// outcome of a run the principal was already admitted to, so it
	// admits the owner or session:write; every other value moves control
	// and admits only the owner or session:control.
	scope := types.ScopeSessionControl
	if control == stores.ControlHandoffRequested {
		scope = types.ScopeSessionWrite
	}
	r, _, _, err := s.getSessionMeta(ctx, txConn{tx}, sessionID, scope)
	if err != nil {
		return fmt.Errorf("set session %s control: %w", sessionID, err)
	}
	meta, err := s.meta(ctx, r)
	if err != nil {
		return fmt.Errorf("set session %s control: %w", sessionID, err)
	}
	meta.Control = control
	payload, err := encodeRecord("SessionMeta", meta)
	if err != nil {
		return fmt.Errorf("set session %s control: %w", sessionID, err)
	}
	updatedAt, err := s.db.now(ctx, txConn{tx})
	if err != nil {
		return fmt.Errorf("set session %s control: %w", sessionID, err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE session_record SET payload = $1, updated_at = $2 WHERE session_id = $3`,
		payload, updatedAt, sessionID); err != nil {
		return fmt.Errorf("set session %s control: %w", sessionID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("set session %s control: %w", sessionID, err)
	}
	return nil
}

// SetControlIf moves the control state from one value to another under the
// locked row: it reports false and writes nothing when the stored value is
// not from. Admission follows the target value, matching SetControl.
func (s *SessionLog) SetControlIf(ctx context.Context, sessionID string, from, to stores.SessionControl) (bool, error) {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("set session %s control: %w", sessionID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	scope := types.ScopeSessionControl
	if to == stores.ControlHandoffRequested {
		scope = types.ScopeSessionWrite
	}
	r, _, _, err := s.getSessionMeta(ctx, txConn{tx}, sessionID, scope)
	if err != nil {
		return false, fmt.Errorf("set session %s control: %w", sessionID, err)
	}
	meta, err := s.meta(ctx, r)
	if err != nil {
		return false, fmt.Errorf("set session %s control: %w", sessionID, err)
	}
	if meta.Control != from {
		return false, nil
	}
	meta.Control = to
	payload, err := encodeRecord("SessionMeta", meta)
	if err != nil {
		return false, fmt.Errorf("set session %s control: %w", sessionID, err)
	}
	updatedAt, err := s.db.now(ctx, txConn{tx})
	if err != nil {
		return false, fmt.Errorf("set session %s control: %w", sessionID, err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE session_record SET payload = $1, updated_at = $2 WHERE session_id = $3`,
		payload, updatedAt, sessionID); err != nil {
		return false, fmt.Errorf("set session %s control: %w", sessionID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("set session %s control: %w", sessionID, err)
	}
	return true, nil
}

var _ stores.ConditionalSessionControlWriter = (*SessionLog)(nil)

// Append assigns message ids, wraps every message in a record envelope and
// advances the version only when the caller held the expected one.
func (s *SessionLog) Append(ctx context.Context, sessionID string, expectedVersion int64, msgs ...types.Message) (int64, error) {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("append session %s: %w", sessionID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	plan, err := s.appendLocked(ctx, tx, sessionID, expectedVersion, msgs)
	if err != nil {
		return 0, err
	}
	payload, err := encodeRecord("SessionMeta", plan.meta)
	if err != nil {
		return 0, fmt.Errorf("append session %s: %w", sessionID, err)
	}
	var ownerRaw []byte
	if plan.owner != nil {
		if ownerRaw, err = json.Marshal(*plan.owner); err != nil {
			return 0, fmt.Errorf("append session %s: %w", sessionID, err)
		}
	}
	if plan.owner == nil {
		if plan.rowsOnly {
			_, err = tx.Exec(ctx,
				`UPDATE session_record SET version = $1, payload = $2, updated_at = $3 WHERE session_id = $4`,
				plan.version, payload, plan.now, sessionID)
		} else {
			_, err = tx.Exec(ctx,
				`UPDATE session_record SET version = $1, history = $2, payload = $3, updated_at = $4 WHERE session_id = $5`,
				plan.version, plan.history, payload, plan.now, sessionID)
		}
	} else if plan.rowsOnly {
		_, err = tx.Exec(ctx,
			`INSERT INTO session_record (session_id, owner, kind, archived, version, history, payload, updated_at)
			 VALUES ($1, $2, 0, false, $3, '[]'::jsonb, $4, $5)`,
			sessionID, ownerRaw, plan.version, payload, plan.now)
	} else {
		_, err = tx.Exec(ctx,
			`INSERT INTO session_record (session_id, owner, kind, archived, version, history, payload, updated_at)
			 VALUES ($1, $2, 0, false, $3, $4, $5, $6)`,
			sessionID, ownerRaw, plan.version, plan.history, payload, plan.now)
	}
	if err != nil {
		return 0, fmt.Errorf("append session %s: %w", sessionID, err)
	}
	if err := insertSessionMessageRows(ctx, tx, sessionID, plan.firstRow, plan.rows); err != nil {
		return 0, fmt.Errorf("append session %s: %w", sessionID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("append session %s: %w", sessionID, err)
	}
	return plan.version, nil
}

// compactionPublicationPayload validates the durable payload, the message
// identity and the summary checksum of an incoming publication. It mirrors
// the memory store's validator so both stores accept and refuse the same
// requests. It runs no store lookup.
func compactionPublicationPayload(message types.Message, sessionID string) (stores.CompactionPublication, error) {
	raw, ok := message.Meta[stores.MetadataPayloadKey]
	if !ok {
		return stores.CompactionPublication{}, fmt.Errorf("metadata %s: %w", stores.MetadataPayloadKey, stores.ErrCompactionPayload)
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return stores.CompactionPublication{}, fmt.Errorf("metadata %s: %w", stores.MetadataPayloadKey, stores.ErrCompactionPayload)
	}
	var payload stores.CompactionPublication
	if err := json.Unmarshal(encoded, &payload); err != nil {
		return stores.CompactionPublication{}, fmt.Errorf("metadata %s: %w", stores.MetadataPayloadKey, stores.ErrCompactionPayload)
	}
	if payload.SessionID != sessionID {
		return stores.CompactionPublication{}, fmt.Errorf("payload session %s: %w", payload.SessionID, stores.ErrCompactionPayload)
	}
	if payload.RunID == "" || payload.FromVersion < 0 || payload.ToVersion != payload.FromVersion+1 {
		return stores.CompactionPublication{}, fmt.Errorf("payload versions %d..%d: %w", payload.FromVersion, payload.ToVersion, stores.ErrCompactionPayload)
	}
	identity := stores.CompactionPublicationID(sessionID, payload.RunID, payload.FromVersion)
	if payload.PublicationID != "" && payload.PublicationID != identity {
		return stores.CompactionPublication{}, fmt.Errorf("payload publication %s: %w", payload.PublicationID, stores.ErrCompactionPayload)
	}
	if message.ID != "" && message.ID != identity {
		return stores.CompactionPublication{}, fmt.Errorf("message id %s: %w", message.ID, stores.ErrCompactionPayload)
	}
	summary, err := compactionMessageSummary(message)
	if err != nil {
		return stores.CompactionPublication{}, err
	}
	checksum, err := stores.CompactionSummarySHA(summary)
	if err != nil {
		return stores.CompactionPublication{}, fmt.Errorf("summary checksum: %w", stores.ErrCompactionPayload)
	}
	if payload.SummarySHA != checksum {
		return stores.CompactionPublication{}, fmt.Errorf("summary sha %s: %w", payload.SummarySHA, stores.ErrCompactionPayload)
	}
	payload.PublicationID = identity
	return payload, nil
}

// compactionMessageSummary returns the summary of the message's single
// compaction block.
func compactionMessageSummary(message types.Message) ([]types.Block, error) {
	var summary []types.Block
	found := false
	for _, b := range message.Blocks {
		cb, ok := b.(types.Compaction)
		if !ok {
			continue
		}
		if found {
			return nil, fmt.Errorf("message blocks: multiple compaction blocks: %w", stores.ErrCompactionPayload)
		}
		summary = cb.Summary
		found = true
	}
	if !found {
		return nil, fmt.Errorf("message blocks: no compaction block: %w", stores.ErrCompactionPayload)
	}
	return summary, nil
}

// compactionPublicationEnvelope resolves a stored envelope's payload against
// the incoming publication: an identical identity reports the version its
// original append committed, a conflicting payload is refused.
func compactionPublicationEnvelope(env stores.RecordEnvelope, payload stores.CompactionPublication) (int64, bool, error) {
	var msg types.Message
	if err := json.Unmarshal(env.Payload, &msg); err != nil {
		return 0, false, fmt.Errorf("decode message: %w", err)
	}
	raw, ok := msg.Meta[stores.MetadataPayloadKey]
	if !ok {
		return 0, false, nil
	}
	encoded, err := json.Marshal(raw)
	if err != nil {
		return 0, false, fmt.Errorf("decode publication: %w", err)
	}
	var stored stores.CompactionPublication
	if err := json.Unmarshal(encoded, &stored); err != nil {
		return 0, false, fmt.Errorf("decode publication: %w", err)
	}
	if stored.PublicationID != payload.PublicationID {
		return 0, false, nil
	}
	if stored != payload {
		return 0, false, fmt.Errorf("compaction publication %s: %w", payload.PublicationID, stores.ErrCompactionConflict)
	}
	// ToVersion is FromVersion + 1, the append version the original
	// insert committed.
	return stored.ToVersion, true, nil
}

// compactionPublicationVersion resolves payload's identity against the
// session's stored history inside the caller's transaction. An existing
// identical identity reports the version its original append committed; a
// conflicting payload is refused without mutation.
func compactionPublicationVersion(ctx context.Context, tx pgx.Tx, history json.RawMessage, payload stores.CompactionPublication) (int64, bool, error) {
	var envelopes []stores.RecordEnvelope
	if err := json.Unmarshal(history, &envelopes); err != nil {
		return 0, false, fmt.Errorf("decode history: %w", err)
	}
	for _, env := range envelopes {
		version, found, err := compactionPublicationEnvelope(env, payload)
		if found || err != nil {
			return version, found, err
		}
	}
	return 0, false, nil
}

// compactionPublicationRowVersion resolves payload's identity against the
// session_message mirror inside the caller's transaction, so a row-only
// store never reads the legacy history column.
func compactionPublicationRowVersion(ctx context.Context, tx pgx.Tx, sessionID string, payload stores.CompactionPublication) (int64, bool, error) {
	rows, err := tx.Query(ctx,
		`SELECT envelope FROM session_message WHERE session_id = $1 ORDER BY ordinal`, sessionID)
	if err != nil {
		return 0, false, fmt.Errorf("read session %s messages: %w", sessionID, err)
	}
	defer rows.Close()
	for rows.Next() {
		var env stores.RecordEnvelope
		if err := rows.Scan(&env); err != nil {
			return 0, false, fmt.Errorf("scan session %s message: %w", sessionID, err)
		}
		version, found, err := compactionPublicationEnvelope(env, payload)
		if found || err != nil {
			return version, found, err
		}
	}
	if err := rows.Err(); err != nil {
		return 0, false, fmt.Errorf("read session %s messages: %w", sessionID, err)
	}
	return 0, false, nil
}

// AppendCompaction accepts a compaction publication as exactly one durable
// message with a predetermined identity, under the session transaction.
// Validation and authorization run before the identity lookup, so a refused
// request never exposes a stored publication. An identical retry returns the
// originally committed append version even when expectedVersion is stale; a
// conflicting payload is refused without mutation; an absent identity with a
// stale expectedVersion is refused with types.ErrVersionConflict.
func (s *SessionLog) AppendCompaction(ctx context.Context, sessionID string, expectedVersion int64, message types.Message) (int64, error) {
	payload, err := compactionPublicationPayload(message, sessionID)
	if err != nil {
		return 0, fmt.Errorf("compaction session %s: %w", sessionID, err)
	}
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("compaction session %s: %w", sessionID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	load := s.getSession
	if s.rowOnlyWrite {
		if barrier, err := historyBarrierPresent(ctx, txConn{tx}); err != nil {
			return 0, fmt.Errorf("compaction session %s: %w", sessionID, err)
		} else if !barrier {
			return 0, fmt.Errorf("compaction session %s: %w", sessionID, ErrHistoryCutoverRequired)
		}
		load = s.getSessionMeta
	}

	r, _, _, err := load(ctx, txConn{tx}, sessionID, scopeSessionWrite)
	if err != nil {
		return 0, fmt.Errorf("compaction session %s: %w", sessionID, err)
	}
	var committed int64
	var found bool
	if s.rowOnlyWrite {
		committed, found, err = compactionPublicationRowVersion(ctx, tx, sessionID, payload)
	} else {
		committed, found, err = compactionPublicationVersion(ctx, tx, r.history, payload)
	}
	if err != nil {
		return 0, fmt.Errorf("compaction session %s: %w", sessionID, err)
	}
	if found {
		return committed, nil
	}
	if expectedVersion != r.version {
		return 0, fmt.Errorf("compaction session %s at version %d: %w", sessionID, expectedVersion, types.ErrVersionConflict)
	}
	if !s.rowOnlyWrite {
		if err := checkBridgeHistory(sessionID, r.history, r.version); err != nil {
			return 0, fmt.Errorf("compaction session %s: %w", sessionID, err)
		}
	}
	stored := message
	stored.ID = payload.PublicationID
	raw, err := json.Marshal(stored)
	if err != nil {
		return 0, fmt.Errorf("compaction message: %w", err)
	}
	// The stored history is a JSON array of envelopes, so the publication is
	// appended as a one-element array, not a bare object.
	rows := []stores.RecordEnvelope{{Shape: "Message", SchemaVersion: int(stores.CurrentSchemaVersion), Payload: raw}}
	history := r.history
	if !s.rowOnlyWrite {
		envelope, err := historyJSON(rows)
		if err != nil {
			return 0, fmt.Errorf("compaction message: %w", err)
		}
		history, err = concatHistory(r.history, envelope)
		if err != nil {
			return 0, fmt.Errorf("compaction session %s: %w", sessionID, err)
		}
	}
	meta, err := s.meta(ctx, r)
	if err != nil {
		return 0, fmt.Errorf("compaction session %s: %w", sessionID, err)
	}
	now, err := s.db.now(ctx, txConn{tx})
	if err != nil {
		return 0, err
	}
	meta.LastActivity = now
	meta.Messages++
	version := r.version + 1
	payloadBytes, err := encodeRecord("SessionMeta", meta)
	if err != nil {
		return 0, fmt.Errorf("compaction session %s: %w", sessionID, err)
	}
	if s.rowOnlyWrite {
		if _, err := tx.Exec(ctx,
			`UPDATE session_record SET version = $1, payload = $2, updated_at = $3 WHERE session_id = $4`,
			version, payloadBytes, now, sessionID); err != nil {
			return 0, fmt.Errorf("compaction session %s: %w", sessionID, err)
		}
	} else {
		if _, err := tx.Exec(ctx,
			`UPDATE session_record SET version = $1, history = $2, payload = $3, updated_at = $4 WHERE session_id = $5`,
			version, history, payloadBytes, now, sessionID); err != nil {
			return 0, fmt.Errorf("compaction session %s: %w", sessionID, err)
		}
	}
	if err := insertSessionMessageRows(ctx, tx, sessionID, version, rows); err != nil {
		return 0, fmt.Errorf("compaction session %s: %w", sessionID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("compaction session %s: %w", sessionID, err)
	}
	return version, nil
}

// sessionAppendPlan carries one computed append: the new history document,
// the record envelopes the row mirror stores and the ordinal the first new
// row lands at.
type sessionAppendPlan struct {
	version  int64
	history  json.RawMessage
	meta     sessionMetaRecord
	owner    *types.SessionOwner
	now      time.Time
	rows     []stores.RecordEnvelope
	firstRow int64
	rowsOnly bool
}

// appendLocked reads the session row and its store instant in one locked
// statement, so the append stamps the same database instant it read under
// the row lock. A missing session has no row to stamp from, so the create
// path falls back to one explicit clock read.
func (s *SessionLog) appendLocked(ctx context.Context, tx pgx.Tx, sessionID string, expectedVersion int64, msgs []types.Message) (sessionAppendPlan, error) {
	load := s.getSession
	if s.rowOnlyWrite {
		load = s.getSessionMeta
	}
	r, p, now, err := load(ctx, txConn{tx}, sessionID, scopeSessionWrite)
	switch {
	case errors.Is(err, stores.ErrSessionNotFound):
		if expectedVersion != 0 {
			return sessionAppendPlan{}, fmt.Errorf("append session %s: %w", sessionID, types.ErrVersionConflict)
		}
		if s.rowOnlyWrite {
			barrier, err := historyBarrierPresent(ctx, txConn{tx})
			if err != nil {
				return sessionAppendPlan{}, fmt.Errorf("append session %s: %w", sessionID, err)
			}
			if !barrier {
				return sessionAppendPlan{}, fmt.Errorf("append session %s: %w", sessionID, ErrHistoryCutoverRequired)
			}
		}
		if now.IsZero() {
			now, err = s.db.now(ctx, txConn{tx})
			if err != nil {
				return sessionAppendPlan{}, err
			}
		}
		rows, err := envelopeList(ctx, msgs)
		if err != nil {
			return sessionAppendPlan{}, err
		}
		history, err := historyJSON(rows)
		if err != nil {
			return sessionAppendPlan{}, err
		}
		rowsOnly := s.rowOnlyWrite
		if rowsOnly {
			history = json.RawMessage("[]")
		}
		meta := sessionMetaRecord{CreatedAt: now, LastActivity: now, Messages: len(msgs)}
		if meta.Flow == "" {
			if info, ok := types.RunInfoFrom(ctx); ok && info.Flow != "" {
				meta.Flow = info.Flow
			}
		}
		owner := types.SessionOwner{Tenant: p.Tenant, Subject: p.Subject}
		return sessionAppendPlan{
			version:  int64(len(msgs)),
			history:  history,
			meta:     meta,
			owner:    &owner,
			now:      now,
			rows:     rows,
			firstRow: 1,
			rowsOnly: rowsOnly,
		}, nil
	case err != nil:
		return sessionAppendPlan{}, err
	}
	if s.rowOnlyWrite {
		barrier, err := historyBarrierPresent(ctx, txConn{tx})
		if err != nil {
			return sessionAppendPlan{}, fmt.Errorf("append session %s: %w", sessionID, err)
		}
		if !barrier {
			return sessionAppendPlan{}, fmt.Errorf("append session %s: %w", sessionID, ErrHistoryCutoverRequired)
		}
	}
	if expectedVersion != r.version {
		return sessionAppendPlan{}, fmt.Errorf("append session %s at version %d: %w", sessionID, expectedVersion, types.ErrVersionConflict)
	}
	if !s.rowOnlyWrite {
		if err := checkBridgeHistory(sessionID, r.history, r.version); err != nil {
			return sessionAppendPlan{}, fmt.Errorf("append session %s: %w", sessionID, err)
		}
	}
	meta, err := s.meta(ctx, r)
	if err != nil {
		return sessionAppendPlan{}, err
	}
	rows, err := envelopeList(ctx, msgs)
	if err != nil {
		return sessionAppendPlan{}, err
	}
	meta.LastActivity = now
	meta.Messages += len(msgs)
	if s.rowOnlyWrite {
		return sessionAppendPlan{
			version:  r.version + int64(len(msgs)),
			meta:     meta,
			now:      now,
			rows:     rows,
			firstRow: r.version + 1,
			rowsOnly: true,
		}, nil
	}
	fresh, err := historyJSON(rows)
	if err != nil {
		return sessionAppendPlan{}, err
	}
	history, err := concatHistory(r.history, fresh)
	if err != nil {
		return sessionAppendPlan{}, err
	}
	return sessionAppendPlan{
		version:  r.version + int64(len(msgs)),
		history:  history,
		meta:     meta,
		now:      now,
		rows:     rows,
		firstRow: r.version + 1,
	}, nil
}

func concatHistory(existing json.RawMessage, fresh json.RawMessage) (json.RawMessage, error) {
	if string(existing) == "null" || len(existing) == 0 {
		return fresh, nil
	}
	var all []stores.RecordEnvelope
	if err := json.Unmarshal(existing, &all); err != nil {
		return nil, fmt.Errorf("decode history: %w", err)
	}
	var add []stores.RecordEnvelope
	if err := json.Unmarshal(fresh, &add); err != nil {
		return nil, fmt.Errorf("decode history: %w", err)
	}
	out, err := json.Marshal(append(all, add...))
	if err != nil {
		return nil, fmt.Errorf("encode history: %w", err)
	}
	return out, nil
}

// leaseHeld reports whether the wired lease holder keeps a live lease on
// sessionID. A holder that also implements SessionLeaseProbe takes
// precedence: a probe failure aborts the calling operation.
func (s *SessionLog) leaseHeld(ctx context.Context, sessionID string) (bool, error) {
	if s.leases == nil {
		return false, nil
	}
	if probe, ok := s.leases.(stores.SessionLeaseProbe); ok {
		return probe.SessionLease(ctx, sessionID)
	}
	return s.leases.SessionLeaseActive(ctx, sessionID), nil
}

// Delete removes the session, its blob ledger rows and the dependents,
// refusing a held session or a live run lease first.
func (s *SessionLog) Delete(ctx context.Context, sessionID string) error {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("delete session %s: %w", sessionID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	if err := lockSession(ctx, txConn{tx}, sessionID); err != nil {
		return fmt.Errorf("delete session %s: %w", sessionID, err)
	}

	r, _, _, err := s.getSessionMeta(ctx, txConn{tx}, sessionID, scopeSessionWrite)
	if err != nil {
		return fmt.Errorf("delete session: %w", err)
	}
	meta, err := s.meta(ctx, r)
	if err != nil {
		return fmt.Errorf("delete session %s: %w", sessionID, err)
	}
	if meta.Hold != "" {
		return fmt.Errorf("delete session %s: %w", sessionID, types.ErrSessionHeld)
	}
	held, err := s.leaseHeld(ctx, sessionID)
	if err != nil {
		return fmt.Errorf("delete session %s: %w", sessionID, err)
	}
	if held {
		return fmt.Errorf("delete session %s: %w", sessionID, types.ErrRunActive)
	}
	subtree, err := sessionSubtree(ctx, tx, sessionID)
	if err != nil {
		return fmt.Errorf("delete session %s: %w", sessionID, err)
	}
	if err := s.subtreeRefusal(ctx, txConn{tx}, subtree, sessionID); err != nil {
		return fmt.Errorf("delete session %s: %w", sessionID, err)
	}
	if err := s.removeSession(ctx, tx, sessionID, nil, false); err != nil {
		return fmt.Errorf("delete session %s: %w", sessionID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("delete session %s: %w", sessionID, err)
	}
	return nil
}

// sessionDependentTx is the package-local seam every concrete dependent in
// this package supplies: the cascade deletes its rows inside the session
// delete's own transaction. A third-party stores.SessionDependent without
// the transaction entry falls back to its pool method and stays outside the
// bounded atomicity guarantee.
type sessionDependentTx interface {
	deleteSessionDependentsTx(ctx context.Context, tx pgx.Tx, sessionID string) error
}

type sessionNotesDependentTx interface {
	deleteOwnedSessionNotes(context.Context, pgx.Tx, string, types.SessionOwner) error
}

// sessionSubtree returns the session and every linked child and shadow
// descendant: the forked_from walk the cascade follows.
func sessionSubtree(ctx context.Context, q pgx.Tx, sessionID string) ([]string, error) {
	rows, err := q.Query(ctx,
		`WITH RECURSIVE tree AS (
			SELECT session_id FROM session_record WHERE session_id = $1
			UNION
			SELECT r.session_id FROM session_record r
			JOIN tree t ON r.forked_from->>'SessionID' = t.session_id
			WHERE r.kind IN (2, 3)
		)
		SELECT session_id FROM tree ORDER BY session_id`, sessionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ids, nil
}

// subtreeRefusal fails when any session of the subtree outside skip is held
// or carries a live run lease. The target's own checks ran already.
func (s *SessionLog) subtreeRefusal(ctx context.Context, q executor, ids []string, skip string) error {
	for _, id := range ids {
		if id == skip {
			continue
		}
		var payload []byte
		err := q.QueryRow(ctx,
			`SELECT payload FROM session_record WHERE session_id = $1`, id).Scan(&payload)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("load session %s: %w", id, err)
		}
		meta, err := decodeSessionMeta(payload)
		if err != nil {
			return fmt.Errorf("load session %s: %w", id, err)
		}
		if meta.Hold != "" {
			return fmt.Errorf("session %s: %w", id, types.ErrSessionHeld)
		}
		held, err := s.leaseHeldTx(ctx, q, id)
		if err != nil {
			return fmt.Errorf("session %s: %w", id, err)
		}
		if held {
			return fmt.Errorf("session %s: %w", id, types.ErrRunActive)
		}
	}
	return nil
}

func (s *SessionLog) removeSession(ctx context.Context, tx pgx.Tx, sessionID string, erasing map[string]bool, keepWorking bool) error {
	removed, err := sessionSubtree(ctx, tx, sessionID)
	if err != nil {
		return err
	}
	// Run-owned event state goes with the runs, inside this transaction:
	// the dependents below only delete run rows.
	if _, err := tx.Exec(ctx,
		`DELETE FROM event_record WHERE run_id IN (SELECT run_id FROM run_record WHERE session_id = ANY($1))`,
		removed); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`DELETE FROM event_seq WHERE run_id IN (SELECT run_id FROM run_record WHERE session_id = ANY($1))`,
		removed); err != nil {
		return err
	}
	rows, err := tx.Query(ctx,
		`DELETE FROM session_record WHERE session_id = ANY($1) RETURNING session_id, owner`, removed)
	if err != nil {
		return err
	}
	owners := make(map[string]types.SessionOwner, len(removed))
	for rows.Next() {
		var id string
		var owner types.SessionOwner
		if err := rows.Scan(&id, &owner); err != nil {
			rows.Close()
			return err
		}
		owners[id] = owner
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range removed {
		owner, haveOwner := owners[id]
		if _, err := tx.Exec(ctx, `DELETE FROM session_blob WHERE session_id = $1`, id); err != nil {
			return err
		}
		// Publication tombstones are owned by their publishing session, so
		// they go with it regardless of any run_record discovery.
		if _, err := tx.Exec(ctx, `DELETE FROM event_compaction_publication WHERE session_id = $1`, id); err != nil {
			return err
		}
		for _, d := range s.dependents {
			if _, notes := d.(notesRetentionPurger); keepWorking && notes {
				continue
			}
			if notes, ok := d.(sessionNotesDependentTx); ok {
				if haveOwner {
					if err := notes.deleteOwnedSessionNotes(ctx, tx, id, owner); err != nil {
						return err
					}
				}
				continue
			}
			// A subject erasure runs the recording entry for every session
			// it names; the sessions the tree cascade removes beside them
			// follow the ordinary entry, so a delete or purge records
			// nothing.
			if erasing[id] {
				if et, ok := d.(sessionErasureDependentTx); ok {
					if err := et.eraseSessionDependentsTx(ctx, tx, id); err != nil {
						return err
					}
					continue
				}
				if e, ok := d.(stores.SessionErasureDependent); ok {
					if err := e.EraseSessionDependents(ctx, id); err != nil {
						return err
					}
					continue
				}
			}
			if dt, ok := d.(sessionDependentTx); ok {
				if err := dt.deleteSessionDependentsTx(ctx, tx, id); err != nil {
					return err
				}
				continue
			}
			if err := d.DeleteSessionDependents(ctx, id); err != nil {
				return err
			}
		}
	}
	return nil
}

// Purge removes unpinned sessions past their age rule; a legal hold blocks
// the purge and archived sessions follow the archive retention first.
// Candidates are selected from metadata only; each candidate's row is then
// locked and its archived, activity, pin, hold and lease state is rechecked
// under that lock before deletion.
func (s *SessionLog) Purge(ctx context.Context, olderThan time.Time) (int, error) {
	now, err := s.db.now(ctx, poolConn{s.db.pool})
	if err != nil {
		return 0, fmt.Errorf("purge sessions: %w", err)
	}
	archivedCutoff := now.Add(-archivedRetention)
	if err := s.pruneSessionCursors(ctx, now); err != nil {
		return 0, fmt.Errorf("purge sessions: %w", err)
	}
	rows, err := s.db.pool.Query(ctx,
		`SELECT session_id, archived, payload FROM session_record`)
	if err != nil {
		return 0, fmt.Errorf("purge sessions: %w", err)
	}
	type candidate struct {
		id       string
		archived bool
	}
	var candidates []candidate
	for rows.Next() {
		var c candidate
		var payload []byte
		if err := rows.Scan(&c.id, &c.archived, &payload); err != nil {
			rows.Close()
			return 0, fmt.Errorf("purge sessions: %w", err)
		}
		meta, err := decodeSessionMeta(payload)
		if err != nil {
			rows.Close()
			return 0, fmt.Errorf("purge sessions: %w", err)
		}
		if meta.Pinned || meta.Hold != "" {
			continue
		}
		if c.archived {
			if meta.LastActivity.Before(archivedCutoff) {
				candidates = append(candidates, c)
			}
			continue
		}
		if meta.LastActivity.Before(olderThan) {
			candidates = append(candidates, c)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("purge sessions: %w", err)
	}
	purged := 0
	for _, c := range candidates {
		eligible, err := s.purgeCandidate(ctx, c.id, c.archived, olderThan, archivedCutoff)
		if err != nil {
			return purged, fmt.Errorf("purge session %s: %w", c.id, err)
		}
		if eligible {
			purged++
		}
	}
	return purged, nil
}

func decodeSessionMeta(payload []byte) (sessionMetaRecord, error) {
	env, err := envelope(payload)
	if err != nil {
		return sessionMetaRecord{}, err
	}
	var meta sessionMetaRecord
	if err := json.Unmarshal(env.Payload, &meta); err != nil {
		return sessionMetaRecord{}, fmt.Errorf("decode session meta: %w", err)
	}
	return meta, nil
}

func (s *SessionLog) pruneSessionCursors(ctx context.Context, now time.Time) error {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	if _, err := tx.Exec(ctx, `DELETE FROM session_cursor WHERE expires_at <= $1`, now); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// purgeCandidate locks the candidate row and rechecks its archived, activity,
// pin, hold and lease eligibility under that lock; only a still-eligible
// session is deleted, with its cursor rows and dependents, in one
// transaction.
func (s *SessionLog) purgeCandidate(ctx context.Context, id string, archived bool, olderThan, archivedCutoff time.Time) (bool, error) {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("purge session %s: %w", id, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	tsExpr, tsArgs := s.db.clockExpr(2)
	r, _, err := scanSessionMetaRowStamp(tx.QueryRow(ctx,
		`SELECT `+sessionMetaColumns+`, `+tsExpr+` FROM session_record WHERE session_id = $1 FOR UPDATE`,
		append([]any{id}, tsArgs...)...))
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("purge session %s: %w", id, err)
	}
	meta, err := s.meta(ctx, r)
	if err != nil {
		return false, fmt.Errorf("purge session %s: %w", id, err)
	}
	if meta.Pinned || meta.Hold != "" {
		return false, nil
	}
	if r.archived {
		if !meta.LastActivity.Before(archivedCutoff) {
			return false, nil
		}
	} else if !meta.LastActivity.Before(olderThan) {
		return false, nil
	}
	held, err := s.leaseHeld(ctx, id)
	if err != nil {
		return false, fmt.Errorf("purge session %s: %w", id, err)
	}
	if held {
		return false, nil
	}
	subtree, err := sessionSubtree(ctx, tx, id)
	if err != nil {
		return false, fmt.Errorf("purge session %s: %w", id, err)
	}
	if err := s.subtreeRefusal(ctx, txConn{tx}, subtree, id); err != nil {
		if errors.Is(err, types.ErrSessionHeld) || errors.Is(err, types.ErrRunActive) {
			return false, nil
		}
		return false, fmt.Errorf("purge session %s: %w", id, err)
	}
	if err := s.removeSession(ctx, tx, id, nil, false); err != nil {
		return false, err
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("purge session %s: %w", id, err)
	}
	return true, nil
}

var _ stores.SessionRetentionLister = (*SessionLog)(nil)

var _ stores.SessionRetentionPurger = (*SessionLog)(nil)

var _ stores.SessionRetentionReader = (*SessionLog)(nil)

// RetentionSessions lists the tenant's sessions in id order. No caller
// principal is checked: retention runs on the stack's own behalf.
func (s *SessionLog) RetentionSessions(ctx context.Context, tenant string) ([]stores.SessionMeta, error) {
	rows, err := s.db.pool.Query(ctx,
		`SELECT `+sessionMetaColumns+` FROM session_record WHERE owner->>'Tenant' = $1 ORDER BY session_id`,
		tenant)
	if err != nil {
		return nil, fmt.Errorf("retention sessions of tenant %s: %w", tenant, err)
	}
	defer rows.Close()
	var out []stores.SessionMeta
	for rows.Next() {
		r, err := scanSessionMetaRow(rows)
		if err != nil {
			return nil, fmt.Errorf("retention sessions of tenant %s: %w", tenant, err)
		}
		meta, err := s.meta(ctx, r)
		if err != nil {
			return nil, fmt.Errorf("retention session %s: %w", r.id, err)
		}
		out = append(out, sessionMetaOf(r, meta))
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("retention sessions of tenant %s: %w", tenant, err)
	}
	return out, nil
}

// RetentionSession reads one session's metadata for retention. A context
// bound with withTx reads through that transaction, so a predicate inside
// the eviction transaction sees the locked, mutation-time row.
func (s *SessionLog) RetentionSession(ctx context.Context, sessionID string) (stores.SessionMeta, error) {
	r, err := scanSessionMetaRow(readerOf(ctx, s.db.pool).QueryRow(ctx,
		`SELECT `+sessionMetaColumns+` FROM session_record WHERE session_id = $1`, sessionID))
	if errors.Is(err, pgx.ErrNoRows) {
		return stores.SessionMeta{}, fmt.Errorf("session %s: %w", sessionID, stores.ErrSessionNotFound)
	}
	if err != nil {
		return stores.SessionMeta{}, fmt.Errorf("retention session %s: %w", sessionID, err)
	}
	meta, err := s.meta(ctx, r)
	if err != nil {
		return stores.SessionMeta{}, fmt.Errorf("retention session %s: %w", sessionID, err)
	}
	return sessionMetaOf(r, meta), nil
}

// PurgeSession removes one session and its dependents through the ordinary
// cascade while keeping Working-tier notes. A held or leased
// session, a session another tenant owns and a session whose subtree holds
// or leases one of its descendants is kept and reports zero.
func (s *SessionLog) PurgeSession(ctx context.Context, tenant, sessionID string) (int, error) {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("purge session %s: %w", sessionID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	if err := lockSession(ctx, txConn{tx}, sessionID); err != nil {
		return 0, fmt.Errorf("purge session %s: %w", sessionID, err)
	}
	r, err := scanSessionMetaRow(tx.QueryRow(ctx,
		`SELECT `+sessionMetaColumns+` FROM session_record WHERE session_id = $1 FOR UPDATE`, sessionID))
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("purge session %s: %w", sessionID, err)
	}
	meta, err := s.meta(ctx, r)
	if err != nil {
		return 0, fmt.Errorf("purge session %s: %w", sessionID, err)
	}
	if r.owner.Tenant != tenant || meta.Hold != "" {
		return 0, nil
	}
	held, err := s.leaseHeld(ctx, sessionID)
	if err != nil {
		return 0, fmt.Errorf("purge session %s: %w", sessionID, err)
	}
	if held {
		return 0, nil
	}
	subtree, err := sessionSubtree(ctx, tx, sessionID)
	if err != nil {
		return 0, fmt.Errorf("purge session %s: %w", sessionID, err)
	}
	if err := s.subtreeRefusal(ctx, txConn{tx}, subtree, sessionID); err != nil {
		if errors.Is(err, types.ErrSessionHeld) || errors.Is(err, types.ErrRunActive) {
			return 0, nil
		}
		return 0, fmt.Errorf("purge session %s: %w", sessionID, err)
	}
	if err := s.removeSession(ctx, tx, sessionID, nil, true); err != nil {
		return 0, fmt.Errorf("purge session %s: %w", sessionID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("purge session %s: %w", sessionID, err)
	}
	return 1, nil
}

// errInvalidSessionCursor refuses a malformed, missing, expired or
// filter-mismatched continuation cursor. Its message is part of the
// adapter's cursor contract.
var errInvalidSessionCursor = fmt.Errorf("list sessions: invalid cursor: %w", types.ErrInputInvalid)

// sessionCursorFilters is the filter fingerprint stored on a session_cursor
// header; a continuation carrying different filters is refused.
type sessionCursorFilters struct {
	Archived *bool                  `json:"archived,omitempty"`
	Control  *stores.SessionControl `json:"control,omitempty"`
	Kinds    []stores.SessionKind   `json:"kinds,omitempty"`
}

// Sessions lists a page of the session index for an owner.
//
// The listing is a materialized snapshot: the first page freezes the
// complete matching membership, ordered by LastActivity descending then
// session_id ascending, into a session_cursor in SQL. Continuations walk
// the frozen ordinal range and resolve every surviving member against its
// live row, so returned metadata is current while membership and order stay
// frozen; deleted members leave gaps the scan continues past.
//
// The cursor is opaque, owner-scoped and expires a fixed stores.LeaseTTL
// after materialization; reading a page never extends it. A malformed,
// missing, expired or filter-mismatched cursor is refused with an error
// whose message begins "list sessions: invalid cursor"; a cursor another
// owner submits is refused with types.ErrSessionForbidden. Expired cursors
// are pruned before either a first page or a continuation is processed;
// Purge prunes them inside its own transaction. Limit defaults to 25 and is
// capped at 200.
func (s *SessionLog) Sessions(ctx context.Context, owner types.SessionOwner, q stores.SessionQuery) ([]stores.SessionMeta, string, error) {
	p, err := s.principal(ctx)
	if err != nil {
		return nil, "", err
	}
	if p.Tenant != owner.Tenant {
		return nil, "", fmt.Errorf("tenant %s: %w", p.Tenant, types.ErrSessionForbidden)
	}
	if p.Subject != owner.Subject && !slices.Contains(p.Scopes, scopeSessionRead) {
		owner.Subject = p.Subject
	}
	limit := q.Limit
	if limit <= 0 {
		limit = defaultSessionPage
	}
	if limit > maxSessionPage {
		limit = maxSessionPage
	}
	archived := false
	if q.Archived != nil {
		archived = *q.Archived
	}
	kinds := q.Kinds
	if len(kinds) == 0 {
		kinds = []stores.SessionKind{stores.SessionPrimary, stores.SessionFork}
	}
	filters, err := json.Marshal(sessionCursorFilters{Archived: &archived, Control: q.Control, Kinds: kinds})
	if err != nil {
		return nil, "", fmt.Errorf("list sessions: %w", err)
	}
	sweepNow, err := s.db.now(ctx, poolConn{s.db.pool})
	if err != nil {
		return nil, "", fmt.Errorf("list sessions: %w", err)
	}
	if _, err := s.db.pool.Exec(ctx, `DELETE FROM session_cursor WHERE expires_at <= $1`, sweepNow); err != nil {
		return nil, "", fmt.Errorf("list sessions: %w", err)
	}
	if q.After == "" {
		cursorID, err := newSessionCursorID()
		if err != nil {
			return nil, "", fmt.Errorf("list sessions: %w", err)
		}
		if err := s.materializeSessionCursor(ctx, cursorID, owner, string(filters), q); err != nil {
			return nil, "", err
		}
		return s.readSessionCursorPage(ctx, cursorID, owner, string(filters), 0, int64(limit))
	}
	cursorID, last, err := decodeSessionCursor(q.After)
	if err != nil {
		return nil, "", err
	}
	return s.readSessionCursorPage(ctx, cursorID, owner, string(filters), last, int64(limit))
}

// materializeSessionCursor inserts the cursor header and the complete
// ordered membership in one transaction. Membership, filters and order are
// selected entirely in SQL: the application never loads the id list. The
// default listing covers primaries and forks only, excludes archived
// sessions and narrows to the filters the caller set, matching the memory
// index.
func (s *SessionLog) materializeSessionCursor(ctx context.Context, cursorID string, owner types.SessionOwner, filters string, q stores.SessionQuery) error {
	archived := false
	if q.Archived != nil {
		archived = *q.Archived
	}
	kinds := q.Kinds
	if len(kinds) == 0 {
		kinds = []stores.SessionKind{stores.SessionPrimary, stores.SessionFork}
	}
	where := `owner->>'Tenant' = $2 AND owner->>'Subject' = $3 AND archived = $4 AND kind = ANY($5)`
	args := []any{owner.Tenant, owner.Subject, archived, kinds}
	addArg := func(v any) string {
		args = append(args, v)
		// The cursor id is prepended as $1 at the insert.
		return fmt.Sprintf("$%d", len(args)+1)
	}
	if q.Control != nil {
		where += ` AND COALESCE(convert_from(payload, 'utf8')::jsonb->'payload'->>'control', '0') = ` + addArg(strconv.Itoa(int(*q.Control)))
	}
	now, err := s.db.now(ctx, poolConn{s.db.pool})
	if err != nil {
		return fmt.Errorf("list sessions: %w", err)
	}
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("list sessions: %w", err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	if _, err := tx.Exec(ctx,
		`INSERT INTO session_cursor (cursor_id, tenant, subject, filters, created_at, expires_at)
		 VALUES ($1, $2, $3, $4, $5, $6)`,
		cursorID, owner.Tenant, owner.Subject, filters, now, now.Add(stores.LeaseTTL)); err != nil {
		return fmt.Errorf("list sessions: %w", err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO session_cursor_item (cursor_id, ordinal, session_id)
		 SELECT $1, row_number() OVER (ORDER BY act DESC, session_id ASC), session_id
		 FROM (
		   SELECT session_id,
		          COALESCE((convert_from(payload, 'utf8')::jsonb->'payload'->>'last_activity')::timestamptz, '-infinity'::timestamptz) AS act
		   FROM session_record WHERE `+where+`
		 ) m`, append([]any{cursorID}, args...)...); err != nil {
		return fmt.Errorf("list sessions: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("list sessions: %w", err)
	}
	return nil
}

// readSessionCursorPage reads one ordinal range of the frozen membership,
// refuses a foreign, expired or filter-mismatched cursor, and resolves the
// surviving members against their live rows so metadata is current.
func (s *SessionLog) readSessionCursorPage(ctx context.Context, cursorID string, owner types.SessionOwner, filters string, after, limit int64) ([]stores.SessionMeta, string, error) {
	var tenant, subject, stored string
	var expires time.Time
	err := s.db.pool.QueryRow(ctx,
		`SELECT tenant, subject, filters, expires_at FROM session_cursor WHERE cursor_id = $1`, cursorID).
		Scan(&tenant, &subject, &stored, &expires)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", fmt.Errorf("%w: cursor not found", errInvalidSessionCursor)
	}
	if err != nil {
		return nil, "", fmt.Errorf("list sessions: %w", err)
	}
	if tenant != owner.Tenant || subject != owner.Subject {
		return nil, "", fmt.Errorf("list sessions: %w", types.ErrSessionForbidden)
	}
	if stored != filters {
		return nil, "", fmt.Errorf("%w: filters changed", errInvalidSessionCursor)
	}
	cursorNow, cerr := s.db.now(ctx, poolConn{s.db.pool})
	if cerr != nil {
		return nil, "", fmt.Errorf("list sessions: %w", cerr)
	}
	if !cursorNow.Before(expires) {
		return nil, "", fmt.Errorf("%w: cursor expired", errInvalidSessionCursor)
	}
	rows, err := s.db.pool.Query(ctx,
		`SELECT ordinal, session_id FROM session_cursor_item
		 WHERE cursor_id = $1 AND ordinal > $2 ORDER BY ordinal LIMIT $3`,
		cursorID, after, limit+1)
	if err != nil {
		return nil, "", fmt.Errorf("list sessions: %w", err)
	}
	type item struct {
		ordinal int64
		id      string
	}
	var items []item
	for rows.Next() {
		var it item
		if err := rows.Scan(&it.ordinal, &it.id); err != nil {
			rows.Close()
			return nil, "", fmt.Errorf("list sessions: %w", err)
		}
		items = append(items, it)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, "", fmt.Errorf("list sessions: %w", err)
	}
	// One row beyond the page is read only to learn whether the frozen
	// membership holds another member past this page. A full page whose
	// look-ahead is empty is the terminal page and yields no cursor.
	more := len(items) > int(limit)
	if more {
		items = items[:limit]
	}
	if len(items) == 0 {
		return nil, "", nil
	}
	ids := make([]string, len(items))
	for i, it := range items {
		ids[i] = it.id
	}
	live := make(map[string]*sessionRow, len(ids))
	rrows, err := s.db.pool.Query(ctx,
		`SELECT `+sessionMetaColumns+` FROM session_record
		 WHERE session_id = ANY($1) AND owner->>'Tenant' = $2 AND owner->>'Subject' = $3`,
		ids, owner.Tenant, owner.Subject)
	if err != nil {
		return nil, "", fmt.Errorf("list sessions: %w", err)
	}
	defer rrows.Close()
	for rrows.Next() {
		r, err := scanSessionMetaRow(rrows)
		if err != nil {
			return nil, "", fmt.Errorf("list sessions: %w", err)
		}
		live[r.id] = r
	}
	if err := rrows.Err(); err != nil {
		return nil, "", fmt.Errorf("list sessions: %w", err)
	}
	out := make([]stores.SessionMeta, 0, len(items))
	for _, it := range items {
		r, ok := live[it.id]
		if !ok {
			continue
		}
		meta, err := s.meta(ctx, r)
		if err != nil {
			return nil, "", err
		}
		out = append(out, stores.SessionMeta{
			ID: r.id, Owner: r.owner, Title: meta.Title, TitleLocked: meta.TitleLocked,
			Archived: r.archived, Pinned: meta.Pinned, Flow: meta.Flow, Kind: r.kind,
			ForkedFrom: r.forked, Messages: meta.Messages,
			CreatedAt: meta.CreatedAt, LastActivity: meta.LastActivity,
			Control: meta.Control, Hold: meta.Hold, Handoff: derefHandoff(meta.Handoff),
		})
	}
	cursor := ""
	if more {
		cursor = encodeSessionCursor(cursorID, items[len(items)-1].ordinal)
	}
	return out, cursor, nil
}

// encodeSessionCursor makes the opaque continuation token from the cursor
// id and the last consumed ordinal.
func encodeSessionCursor(cursorID string, ordinal int64) string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%s:%d", cursorID, ordinal)))
}

func decodeSessionCursor(cursor string) (string, int64, error) {
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", 0, errInvalidSessionCursor
	}
	id, ord, ok := strings.Cut(string(raw), ":")
	if !ok {
		return "", 0, errInvalidSessionCursor
	}
	ordinal, err := strconv.ParseInt(ord, 10, 64)
	if err != nil || ordinal < 0 {
		return "", 0, errInvalidSessionCursor
	}
	return id, ordinal, nil
}

func newSessionCursorID() (string, error) {
	var raw [8]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("mint session cursor id: %w", err)
	}
	return "c" + hex.EncodeToString(raw[:]), nil
}

func derefHandoff(h *types.HandoffContext) types.HandoffContext {
	if h == nil {
		return types.HandoffContext{}
	}
	return *h
}

// UpdateSession applies the patch fields the caller set.
func (s *SessionLog) UpdateSession(ctx context.Context, sessionID string, p stores.SessionPatch) error {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("update session %s: %w", sessionID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck

	r, _, _, err := s.getSessionMeta(ctx, txConn{tx}, sessionID, scopeSessionWrite)
	if err != nil {
		return fmt.Errorf("update session %s: %w", sessionID, err)
	}
	meta, err := s.meta(ctx, r)
	if err != nil {
		return fmt.Errorf("update session %s: %w", sessionID, err)
	}
	if p.Title != nil {
		meta.Title = *p.Title
		meta.TitleLocked = true
	}
	if p.Archived != nil {
		r.archived = *p.Archived
	}
	if p.Pinned != nil {
		meta.Pinned = *p.Pinned
	}
	if p.Hold != nil {
		pr, err := s.principal(ctx)
		if err != nil {
			return fmt.Errorf("update session %s: %w", sessionID, err)
		}
		if !slices.Contains(pr.Scopes, scopeSessionHold) {
			return fmt.Errorf("update session %s: %w", sessionID, stores.ErrHoldScopeMissing)
		}
		prev := meta.Hold
		meta.Hold = *p.Hold
		if err := s.auditHold(ctx, stores.SessionMeta{ID: r.id, Owner: r.owner, Hold: meta.Hold}, prev); err != nil {
			return fmt.Errorf("update session %s: %w", sessionID, err)
		}
	}
	if p.Handoff != nil {
		meta.Handoff = p.Handoff
	}
	payload, err := encodeRecord("SessionMeta", meta)
	if err != nil {
		return fmt.Errorf("update session %s: %w", sessionID, err)
	}
	updateNow, err := s.db.now(ctx, txConn{tx})
	if err != nil {
		return fmt.Errorf("update session %s: %w", sessionID, err)
	}
	if _, err := tx.Exec(ctx,
		`UPDATE session_record SET archived = $1, payload = $2, updated_at = $3 WHERE session_id = $4`,
		r.archived, payload, updateNow, sessionID); err != nil {
		return fmt.Errorf("update session %s: %w", sessionID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("update session %s: %w", sessionID, err)
	}
	return nil
}

// auditHold records a hold transition on the attached trail. from is the
// hold id before the patch; an empty to value means the hold was cleared.
// A nil trail or an unchanged id records nothing.
func (s *SessionLog) auditHold(ctx context.Context, meta stores.SessionMeta, from string) error {
	if s.audit == nil || meta.Hold == from {
		return nil
	}
	kind := stores.AuditHoldSet
	if meta.Hold == "" {
		kind = stores.AuditHoldCleared
	}
	now, err := s.db.now(ctx, poolConn{s.db.pool})
	if err != nil {
		return fmt.Errorf("audit %s for session %s: %w", kind, meta.ID, err)
	}
	rec := stores.AuditRecord{
		Kind:      kind,
		At:        now,
		SessionID: meta.ID,
		Subject:   meta.Owner.Subject,
		Tenant:    meta.Owner.Tenant,
	}
	if err := s.audit.Append(ctx, rec); err != nil {
		return fmt.Errorf("audit %s for session %s: %w", kind, meta.ID, err)
	}
	return nil
}

var _ stores.SessionTitleSetter = (*SessionLog)(nil)

// SetGeneratedTitle writes a generated title and locks it, but only while
// the stored title is still empty and unlocked: a rename that committed
// after generation started wins. The bool reports whether the write landed.
func (s *SessionLog) SetGeneratedTitle(ctx context.Context, sessionID, title string) (bool, error) {
	tx, err := s.db.pool.Begin(ctx)
	if err != nil {
		return false, fmt.Errorf("set generated title %s: %w", sessionID, err)
	}
	defer tx.Rollback(context.WithoutCancel(ctx)) //nolint:errcheck
	r, _, _, err := s.getSessionMeta(ctx, txConn{tx}, sessionID, scopeSessionWrite)
	if err != nil {
		return false, fmt.Errorf("set generated title %s: %w", sessionID, err)
	}
	meta, err := s.meta(ctx, r)
	if err != nil {
		return false, fmt.Errorf("set generated title %s: %w", sessionID, err)
	}
	if meta.Title != "" || meta.TitleLocked {
		return false, nil
	}
	meta.Title = title
	meta.TitleLocked = true
	payload, err := encodeRecord("SessionMeta", meta)
	if err != nil {
		return false, fmt.Errorf("set generated title %s: %w", sessionID, err)
	}
	now, err := s.db.now(ctx, txConn{tx})
	if err != nil {
		return false, fmt.Errorf("set generated title %s: %w", sessionID, err)
	}
	tag, err := tx.Exec(ctx,
		`UPDATE session_record SET payload = $1, updated_at = $2 WHERE session_id = $3
		 AND COALESCE(convert_from(payload, 'utf8')::jsonb->'payload'->>'title', '') = ''
		 AND COALESCE((convert_from(payload, 'utf8')::jsonb->'payload'->>'title_locked')::boolean, false) = false`,
		payload, now, sessionID)
	if err != nil {
		return false, fmt.Errorf("set generated title %s: %w", sessionID, err)
	}
	if tag.RowsAffected() == 0 {
		return false, nil
	}
	if err := tx.Commit(ctx); err != nil {
		return false, fmt.Errorf("set generated title %s: %w", sessionID, err)
	}
	return true, nil
}
