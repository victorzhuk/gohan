package gohan

import (
	"context"
	"encoding/json"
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
// stores. The caller must carry the subject's tenant and either match the
// subject or carry session:erase; a refusal is ErrSessionForbidden. Every
// configured data-bearing store must support erasure before the first
// session is removed, or the call fails with ErrErasureUnsupported.
func (s *Stack) EraseSubject(ctx context.Context, tenant, subject string) (EraseReport, error) {
	if err := requirePrincipal(ctx, s.allowAnonymous); err != nil {
		return EraseReport{}, err
	}
	p, _ := types.PrincipalFrom(ctx)
	if p.Tenant != tenant {
		return EraseReport{}, fmt.Errorf("erase subject tenant %s: %w", p.Tenant, types.ErrSessionForbidden)
	}
	if p.Subject != subject && !slices.Contains(p.Scopes, types.ScopeSessionErase) {
		return EraseReport{}, fmt.Errorf("erase subject %s: %w", p.Subject, types.ErrSessionForbidden)
	}
	report := EraseReport{}
	er, ok := s.stores.SessionLog.(stores.SessionEraser)
	if !ok {
		return report, erasureStoreUnsupported(subject, "session log")
	}
	var (
		runEraser    stores.RunEraser
		eventEraser  stores.EventEraser
		cpEraser     stores.CheckpointEraser
		outputEraser stores.OutputEraser
		noteEraser   stores.MemoryEraser
		heldNotes    interface {
			EraseNotes(context.Context, string, string, []string) error
		}
		grantEraser permission.GrantEraser
		mapBatch    stores.RedactionMapBatchEraser
		mapSingle   stores.RedactionMapEraser
	)
	if s.stores.Runs != nil {
		if runEraser, ok = s.stores.Runs.(stores.RunEraser); !ok {
			return report, erasureStoreUnsupported(subject, "runs")
		}
	}
	if s.stores.EventLog != nil {
		if eventEraser, ok = s.stores.EventLog.(stores.EventEraser); !ok {
			return report, erasureStoreUnsupported(subject, "event log")
		}
	}
	if s.stores.Checkpoints != nil {
		if cpEraser, ok = s.stores.Checkpoints.(stores.CheckpointEraser); !ok {
			return report, erasureStoreUnsupported(subject, "checkpoints")
		}
	}
	if s.stores.OutputStore != nil {
		if outputEraser, ok = s.stores.OutputStore.(stores.OutputEraser); !ok {
			return report, erasureStoreUnsupported(subject, "output")
		}
	}
	if s.stores.Notes != nil {
		if noteEraser, ok = s.stores.Notes.(stores.MemoryEraser); !ok {
			return report, erasureStoreUnsupported(subject, "notes")
		}
		heldNotes, _ = s.stores.Notes.(interface {
			EraseNotes(context.Context, string, string, []string) error
		})
	}
	// The grant check refuses before any removal: a live grant is a
	// standing permission, so an erasure that cannot lift it must not
	// start deleting the sessions it scopes.
	if s.approvalGrants != nil {
		if grantEraser, ok = s.approvalGrants.(permission.GrantEraser); !ok {
			return report, erasureStoreUnsupported(subject, "grants")
		}
	}
	if s.stores.RedactionMaps != nil {
		mapBatch, _ = s.stores.RedactionMaps.(stores.RedactionMapBatchEraser)
		if mapBatch == nil {
			if mapSingle, ok = s.stores.RedactionMaps.(stores.RedactionMapEraser); !ok {
				return report, erasureStoreUnsupported(subject, "redaction maps")
			}
		}
	}
	fencedEraser, fencedErase := er.(stores.GenerationSessionEraser)
	fencedCompleter, fencedComplete := s.stores.SessionLog.(stores.GenerationErasureCompleter)
	fenced := fencedErase && fencedComplete
	var (
		erased     stores.ErasedSessions
		generation stores.ErasureGeneration
		err        error
	)
	if fenced {
		erased, generation, err = fencedEraser.EraseSessionsWithGeneration(ctx, tenant, subject)
	} else {
		// A log without the generation-fenced ports has only the legacy
		// completion, so serialize the whole call on this stack: one
		// call's completion cannot interleave with another call's erasure.
		s.erasureMu.Lock()
		defer s.erasureMu.Unlock()
		erased, err = er.EraseSessions(ctx, tenant, subject)
	}
	if err != nil {
		return report, err
	}
	report.Sessions = len(erased.Deleted)
	report.Held = erased.Held
	report.BlobRefs = erased.BlobRefs

	var runIDs []string
	if runEraser != nil {
		ids, err := runEraser.EraseSessions(ctx, erased.Deleted)
		if err != nil {
			return report, fmt.Errorf("erase runs: %w", err)
		}
		runIDs = ids
	}
	if eventEraser != nil {
		if _, err := eventEraser.EraseRuns(ctx, runIDs); err != nil {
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
	if cpEraser != nil {
		cps, err := cpEraser.EraseSessions(ctx, erased.Deleted)
		if err != nil {
			return report, fmt.Errorf("erase checkpoints: %w", err)
		}
		report.BlobRefs = append(report.BlobRefs, checkpointBlobRefs(cps)...)
		slices.Sort(report.BlobRefs)
		report.BlobRefs = slices.Compact(report.BlobRefs)
	}
	if outputEraser != nil {
		n, err := outputEraser.EraseSubject(ctx, tenant, subject)
		if err != nil {
			return report, fmt.Errorf("erase outputs: %w", err)
		}
		report.Outputs = n
	}
	if heldNotes != nil {
		if err := heldNotes.EraseNotes(ctx, tenant, subject, erased.Held); err != nil {
			return report, fmt.Errorf("erase notes: %w", err)
		}
	}
	if noteEraser != nil {
		ids, err := noteEraser.EraseSubject(ctx, tenant, subject, erased.Deleted)
		if err != nil {
			return report, fmt.Errorf("erase memory: %w", err)
		}
		report.Memory = ids
	}
	if grantEraser != nil {
		n, err := grantEraser.EraseSessions(ctx, erased.Deleted)
		if err != nil {
			return report, fmt.Errorf("erase grants: %w", err)
		}
		report.Grants = n
	}
	if mapBatch != nil {
		n, err := mapBatch.EraseSessions(ctx, tenant, erased.Deleted)
		if err != nil {
			return report, fmt.Errorf("erase redaction maps: %w", err)
		}
		report.Entries += n
	} else if mapSingle != nil {
		for _, sessionID := range erased.Deleted {
			m, err := s.stores.RedactionMaps.Get(ctx, tenant, sessionID)
			if err == nil {
				report.Entries += len(m.Entries)
			}
			if err := mapSingle.Delete(ctx, tenant, sessionID); err != nil {
				return report, fmt.Errorf("erase redaction map for session %s: %w", sessionID, err)
			}
		}
	}
	// The record clears only here: every id-keyed store above released the
	// erased sessions, so the next call has nothing left to resume. Only
	// the ids this call handled are cleared, leaving an overlapping
	// batch's unfinished record in place.
	if fenced {
		if err := fencedCompleter.CompleteErasureIf(ctx, tenant, subject, generation, erased.Deleted); err != nil {
			return report, fmt.Errorf("complete erasure: %w", err)
		}
	} else if c, ok := s.stores.SessionLog.(stores.ErasureCompleter); ok {
		if err := c.CompleteErasure(ctx, tenant, subject, erased.Deleted); err != nil {
			return report, fmt.Errorf("complete erasure: %w", err)
		}
	}
	return report, nil
}

func erasureStoreUnsupported(subject, store string) error {
	return fmt.Errorf("erase subject %s: %s store cannot erase: %w", subject, store, types.ErrErasureUnsupported)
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
