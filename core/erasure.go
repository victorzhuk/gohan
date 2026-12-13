package gohan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// EraseReport names what a subject erasure removed and what it held back.
// BlobRefs lists the blob refs carried by the erased sessions' history and
// checkpoints, so a later blob erasure finds them without scanning run
// state; Memory lists the erased subject-memory entry ids; Grants counts
// the stored approval grants removed.
type EraseReport struct {
	Sessions int
	Entries  int
	Outputs  int
	Grants   int
	Held     []string
	BlobRefs []string
	Memory   []string
}

// EraseSubject removes every record the subject owns across the wired
// stores. The caller must carry the subject's tenant and either its
// subject or the session:read scope checkMemoryOwner accepts; a refusal
// is ErrSessionForbidden.
func (s *Stack) EraseSubject(ctx context.Context, tenant, subject string) (EraseReport, error) {
	if err := requirePrincipal(ctx, s.allowAnonymous); err != nil {
		return EraseReport{}, err
	}
	p, _ := types.PrincipalFrom(ctx)
	if p.Tenant != tenant {
		return EraseReport{}, fmt.Errorf("erase subject tenant %s: %w", p.Tenant, types.ErrSessionForbidden)
	}
	if p.Subject != subject && !slices.Contains(p.Scopes, types.ScopeSessionRead) {
		return EraseReport{}, fmt.Errorf("erase subject %s: %w", p.Subject, types.ErrSessionForbidden)
	}
	report := EraseReport{}
	er, ok := s.stores.SessionLog.(stores.SessionEraser)
	if !ok {
		return report, errors.New("erase subject: session log does not support erasure")
	}
	// The grant check refuses before any removal: a live grant is a
	// standing permission, so an erasure that cannot lift it must not
	// start deleting the sessions it scopes.
	var ge permission.GrantEraser
	if s.approvalGrants != nil {
		ge, ok = s.approvalGrants.(permission.GrantEraser)
		if !ok {
			return report, errors.New("erase subject: grant store does not support erasure")
		}
	}
	erased, err := er.EraseSessions(ctx, tenant, subject)
	if err != nil {
		return report, err
	}
	report.Sessions = len(erased.Deleted)
	report.Held = erased.Held
	report.BlobRefs = erased.BlobRefs

	var runIDs []string
	if re, ok := s.stores.Runs.(stores.RunEraser); ok {
		ids, err := re.EraseSessions(ctx, erased.Deleted)
		if err != nil {
			return report, fmt.Errorf("erase runs: %w", err)
		}
		runIDs = ids
	}
	if ee, ok := s.stores.EventLog.(stores.EventEraser); ok {
		if _, err := ee.EraseRuns(ctx, runIDs); err != nil {
			return report, fmt.Errorf("erase events: %w", err)
		}
	}
	// The run record clears as soon as the event log released the ids,
	// before every later id-keyed store; the session record clears last.
	if rc, ok := s.stores.Runs.(stores.RunErasureCompleter); ok {
		if err := rc.CompleteRunErasure(ctx, runIDs); err != nil {
			return report, fmt.Errorf("complete run erasure: %w", err)
		}
	}
	if ce, ok := s.stores.Checkpoints.(stores.CheckpointEraser); ok {
		cps, err := ce.EraseSessions(ctx, erased.Deleted)
		if err != nil {
			return report, fmt.Errorf("erase checkpoints: %w", err)
		}
		report.BlobRefs = append(report.BlobRefs, checkpointBlobRefs(cps)...)
		slices.Sort(report.BlobRefs)
		report.BlobRefs = slices.Compact(report.BlobRefs)
	}
	if oe, ok := s.stores.OutputStore.(stores.OutputEraser); ok {
		n, err := oe.EraseSubject(ctx, tenant, subject)
		if err != nil {
			return report, fmt.Errorf("erase outputs: %w", err)
		}
		report.Outputs = n
	}
	if notes, ok := s.stores.Notes.(interface {
		EraseNotes(context.Context, string, string, []string) error
	}); ok {
		if err := notes.EraseNotes(ctx, tenant, subject, erased.Held); err != nil {
			return report, fmt.Errorf("erase notes: %w", err)
		}
	}
	if mme, ok := s.stores.Notes.(stores.MemoryEraser); ok {
		ids, err := mme.EraseSubject(ctx, tenant, subject, erased.Deleted)
		if err != nil {
			return report, fmt.Errorf("erase memory: %w", err)
		}
		report.Memory = ids
	}
	if ge != nil {
		n, err := ge.EraseSessions(ctx, erased.Deleted)
		if err != nil {
			return report, fmt.Errorf("erase grants: %w", err)
		}
		report.Grants = n
	}
	if be, ok := s.stores.RedactionMaps.(stores.RedactionMapBatchEraser); ok {
		n, err := be.EraseSessions(ctx, tenant, erased.Deleted)
		if err != nil {
			return report, fmt.Errorf("erase redaction maps: %w", err)
		}
		report.Entries += n
	} else if me, ok := s.stores.RedactionMaps.(stores.RedactionMapEraser); ok {
		for _, sessionID := range erased.Deleted {
			m, err := s.stores.RedactionMaps.Get(ctx, tenant, sessionID)
			if err == nil {
				report.Entries += len(m.Entries)
			}
			if err := me.Delete(ctx, tenant, sessionID); err != nil {
				return report, fmt.Errorf("erase redaction map for session %s: %w", sessionID, err)
			}
		}
	}
	// The record clears only here: every id-keyed store above released the
	// erased sessions, so the next call has nothing left to resume. Only
	// the ids this call handled are cleared, leaving an overlapping
	// batch's unfinished record in place.
	if c, ok := s.stores.SessionLog.(stores.ErasureCompleter); ok {
		if err := c.CompleteErasure(ctx, tenant, subject, erased.Deleted); err != nil {
			return report, fmt.Errorf("complete erasure: %w", err)
		}
	}
	return report, nil
}

func checkpointBlobRefs(cps []stores.Checkpoint) []string {
	var refs []string
	for _, cp := range cps {
		refs = append(refs, jsonBlobRefs(cp.Data)...)
	}
	slices.Sort(refs)
	return slices.Compact(refs)
}

func jsonBlobRefs(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		return nil
	}
	var refs []string
	var walk func(node any)
	walk = func(node any) {
		switch n := node.(type) {
		case map[string]any:
			if ref, ok := n["Ref"].(string); ok && ref != "" {
				refs = append(refs, ref)
			}
			for _, child := range n {
				walk(child)
			}
		case []any:
			for _, child := range n {
				walk(child)
			}
		}
	}
	walk(v)
	return refs
}
