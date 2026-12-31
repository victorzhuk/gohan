package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/victorzhuk/gohan/core/types"
)

const spoolErasureFile = "erasure.json"

// matchErasure reports whether the record carries the subject attribute
// across resource identity attrs, span attrs and metric dimensions.
// Scalar attribute values are normalized to their canonical string form
// (the fmt.Sprint of string, bool and numeric kinds), so a rule value
// matches the attribute whether it was admitted as a number or arrives
// decoded from JSON as a float64. Non-scalar values never match. Eval
// records also match their session and run identity fields.
func matchErasure(rule SubjectErasure, rec types.ExportRecord) bool {
	var vals map[string]bool
	match := func(s string) bool {
		if vals == nil {
			vals = make(map[string]bool, len(rule.Values))
			for _, v := range rule.Values {
				vals[v] = true
			}
		}
		return vals[s]
	}
	hit := func(attrs []types.Attr) bool {
		for _, a := range attrs {
			if a.Key != rule.Attr {
				continue
			}
			s, ok := scalarString(a.Value)
			if !ok {
				continue
			}
			if match(s) {
				return true
			}
		}
		return false
	}
	if hit(rec.Resource.Attrs) {
		return true
	}
	if rec.Span != nil && hit(rec.Span.Attrs) {
		return true
	}
	if rec.Metric != nil && hit(rec.Metric.Dimensions) {
		return true
	}
	if rec.Eval == nil {
		return false
	}
	switch rule.Attr {
	case types.KeySessionID:
		return rec.Eval.SessionID != "" && match(rec.Eval.SessionID)
	case types.KeyRunID:
		return rec.Eval.RunID != "" && match(rec.Eval.RunID)
	}
	return false
}

// scalarString renders scalar attribute values the way JSON round-trips
// them: strings verbatim, bools as their Go literal, every numeric kind
// through fmt.Sprint, whose shortest form matches the encoding/json
// float64 decoding of the same number.
func scalarString(v any) (string, bool) {
	switch v.(type) {
	case string, bool,
		int, int8, int16, int32, int64,
		uint, uint8, uint16, uint32, uint64,
		float32, float64:
		return fmt.Sprint(v), true
	}
	return "", false
}

// erasureIdentity snapshots the fields matchErasure inspects before
// admission redaction can rewrite them.
func erasureIdentity(rec types.ExportRecord) types.ExportRecord {
	out := types.ExportRecord{
		Resource: types.ResourceIdentity{Attrs: slices.Clone(rec.Resource.Attrs)},
	}
	if rec.Span != nil {
		sp := *rec.Span
		sp.Attrs = slices.Clone(rec.Span.Attrs)
		out.Span = &sp
	}
	if rec.Metric != nil {
		metric := *rec.Metric
		metric.Dimensions = slices.Clone(rec.Metric.Dimensions)
		out.Metric = &metric
	}
	if rec.Eval != nil {
		eval := *rec.Eval
		out.Eval = &eval
	}
	return out
}

func cloneSubjectErasure(rule SubjectErasure) SubjectErasure {
	rule.Values = slices.Clone(rule.Values)
	return rule
}

func sameSubjectErasure(a, b SubjectErasure) bool {
	if a.Attr != b.Attr {
		return false
	}
	av := slices.Clone(a.Values)
	bv := slices.Clone(b.Values)
	slices.Sort(av)
	slices.Sort(bv)
	return slices.Equal(av, bv)
}

// activeErasureLocked returns a copy of the active rule. Caller holds s.mu.
func activeErasureLocked(s *Spool) *SubjectErasure {
	if s.erasing == nil {
		return nil
	}
	r := cloneSubjectErasure(*s.erasing)
	return &r
}

func writeErasureTombstone(dir string, rule SubjectErasure) error {
	data, err := json.Marshal(rule)
	if err != nil {
		return fmt.Errorf("gohan/telemetry: spool erasure: marshal tombstone: %w", err)
	}
	tmp := filepath.Join(dir, spoolErasureFile+".tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("gohan/telemetry: spool erasure: write tombstone: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("gohan/telemetry: spool erasure: write tombstone: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("gohan/telemetry: spool erasure: sync tombstone: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("gohan/telemetry: spool erasure: close tombstone: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, spoolErasureFile)); err != nil {
		return fmt.Errorf("gohan/telemetry: spool erasure: persist tombstone: %w", err)
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("gohan/telemetry: spool erasure: sync spool dir: %w", err)
	}
	return nil
}

func clearErasureTombstone(dir string) error {
	if err := os.Remove(filepath.Join(dir, spoolErasureFile)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("gohan/telemetry: spool erasure: clear tombstone: %w", err)
	}
	if err := syncDir(dir); err != nil {
		return fmt.Errorf("gohan/telemetry: spool erasure: sync spool dir: %w", err)
	}
	return nil
}

// loadErasure returns the active tombstone. A malformed tombstone is an
// error: matching content must never serve past a durable erasure rule.
func loadErasure(dir string) (SubjectErasure, bool, error) {
	f, err := os.OpenFile(filepath.Join(dir, spoolErasureFile), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if errors.Is(err, os.ErrNotExist) {
		return SubjectErasure{}, false, nil
	}
	if err != nil {
		return SubjectErasure{}, false, fmt.Errorf("gohan/telemetry: spool: read erasure tombstone: %w", err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	if err != nil {
		return SubjectErasure{}, false, fmt.Errorf("gohan/telemetry: spool: read erasure tombstone: %w", err)
	}
	var rule SubjectErasure
	if err := json.Unmarshal(data, &rule); err != nil {
		return SubjectErasure{}, false, fmt.Errorf("gohan/telemetry: spool: decode erasure tombstone: %w", err)
	}
	if rule.Attr == "" {
		return SubjectErasure{}, false, errors.New("gohan/telemetry: spool: erasure tombstone names no attribute")
	}
	return rule, true, nil
}

// scanAckedMatches returns the matching records that remain in segment
// files at or below the acknowledged cursor, keyed by sequence number
// with their record ID and frame size. Those records are already absent
// from the pending list, so only a disk scan finds them.
type ackedErasureMatch struct {
	id    types.RecordID
	bytes int64
}

func scanAckedMatches(dir string, acked uint64, rule SubjectErasure) (map[uint64]ackedErasureMatch, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read stream dir: %w", err)
	}
	var files []string
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		name := e.Name()
		if strings.HasPrefix(name, "seg-") || strings.HasPrefix(name, "tmpseg-") {
			files = append(files, name)
		}
	}
	slices.Sort(files)
	matches := make(map[uint64]ackedErasureMatch)
	for i, name := range files {
		_, _, _, recs, err := scanSegment(filepath.Join(dir, name), i == len(files)-1)
		if err != nil {
			return nil, err
		}
		for _, r := range recs {
			if r.seq > acked || !matchErasure(rule, r.rec) {
				continue
			}
			if _, ok := matches[r.seq]; ok {
				continue
			}
			matches[r.seq] = ackedErasureMatch{id: r.rec.ID, bytes: r.bytes}
		}
	}
	return matches, nil
}

// compactErasure removes every pending record matching the rule from all
// streams, plus acked records still retained in segment files. Surviving
// records keep their sequence numbers and order. Retired segments are
// unlinked and the stream directory fsynced by compactStream before the
// stream counts as done. Callers hold walMu.
func (s *Spool) compactErasure(ctx context.Context, rule SubjectErasure) (ErasureResult, error) {
	var res ErasureResult
	removed := make(map[types.RecordID]bool)
	defer func() { s.clearErasureState(removed) }()

	type streamRef struct {
		name string
		st   *spoolStream
		dd   *destDelivery
	}
	s.mu.Lock()
	refs := make([]streamRef, 0, len(s.dests))
	for _, name := range slices.Sorted(maps.Keys(s.dests)) {
		refs = append(refs, streamRef{name: name, st: s.dests[name], dd: s.dds[name]})
	}
	allDDS := make([]*destDelivery, 0, len(s.dds))
	for _, dd := range s.dds {
		allDDS = append(allDDS, dd)
	}
	s.mu.Unlock()
	for _, dd := range allDDS {
		dd.cancelPendingBatch()
	}

	for _, ref := range refs {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		name, st, dd := ref.name, ref.st, ref.dd
		s.mu.Lock()
		seqNow := s.seq
		s.mu.Unlock()
		var acked int64
		if dd != nil {
			dd.mu.Lock()
			acked = dd.acked
			dd.mu.Unlock()
		} else if a, ok := loadCursor(st.dir); ok {
			acked = a
		}

		st.mu.Lock()
		kept := make([]spoolRec, 0, len(st.pending))
		var removedRecords, removedBytes, pendingBytes int64
		var maxSeq uint64
		streamRemoved := make(map[types.RecordID]bool)
		seenSeq := make(map[uint64]bool)
		for _, r := range st.pending {
			if matchErasure(rule, r.rec) {
				removedRecords++
				removedBytes += r.bytes
				pendingBytes += r.bytes
				streamRemoved[r.rec.ID] = true
				seenSeq[r.seq] = true
				if r.seq > maxSeq {
					maxSeq = r.seq
				}
				continue
			}
			kept = append(kept, r)
		}
		st.mu.Unlock()
		ackedMatches, err := scanAckedMatches(st.dir, uint64(acked), rule)
		if err != nil {
			return res, fmt.Errorf("gohan/telemetry: spool %s: scan segments: %w", name, err)
		}
		for seq, m := range ackedMatches {
			if seenSeq[seq] {
				continue
			}
			seenSeq[seq] = true
			streamRemoved[m.id] = true
			removedRecords++
			removedBytes += m.bytes
		}
		if removedRecords == 0 {
			continue
		}
		// The high-water is durable before any original segment is
		// unlinked: a crash inside the compaction window must never
		// reuse the removed sequence numbers.
		if serr := persistSpoolState(s.dir, max(seqNow, maxSeq)); serr != nil {
			return res, fmt.Errorf("gohan/telemetry: spool %s: persist state: %w", name, serr)
		}
		if err := s.compactStream(st, kept); err != nil {
			return res, fmt.Errorf("gohan/telemetry: spool %s: erasure compaction: %w", name, err)
		}
		st.mu.Lock()
		st.pending = kept
		st.mu.Unlock()
		if pendingBytes > 0 {
			s.mu.Lock()
			s.pending -= pendingBytes
			s.mu.Unlock()
		}
		for id := range streamRemoved {
			removed[id] = true
		}
		res.Records += removedRecords
		res.Bytes += removedBytes
	}
	return res, nil
}

// clearErasureState drops in-memory parked and expired entries for records
// the erasure removed, so no stream stays gated on vanished IDs.
func (s *Spool) clearErasureState(removed map[types.RecordID]bool) {
	if len(removed) == 0 {
		return
	}
	s.mu.Lock()
	dds := make([]*destDelivery, 0, len(s.dds))
	for _, dd := range s.dds {
		dds = append(dds, dd)
	}
	s.mu.Unlock()
	for _, dd := range dds {
		dd.mu.Lock()
		for id := range removed {
			delete(dd.parked, id)
			delete(dd.expired, id)
		}
		dd.mu.Unlock()
	}
}

// EraseSubjects removes every record matching the erasure rule from all
// streams, crash-safely, and never lets matching content replay again.
// A failed rule stays durable and active until a retry succeeds or the
// spool is reopened.
func (s *Spool) EraseSubjects(ctx context.Context, subjects SubjectErasure) (ErasureResult, error) {
	if err := ctx.Err(); err != nil {
		return ErasureResult{}, err
	}
	if subjects.Attr == "" {
		return ErasureResult{}, errors.New("gohan/telemetry: spool erasure: subject attribute key must not be empty")
	}
	subjects = cloneSubjectErasure(subjects)
	s.walMu.Lock()
	defer s.walMu.Unlock()
	if err := ctx.Err(); err != nil {
		return ErasureResult{}, err
	}

	existing, hasTombstone, err := loadErasure(s.dir)
	if err != nil {
		return ErasureResult{}, err
	}

	s.mu.Lock()
	if s.shutdown {
		s.mu.Unlock()
		return ErasureResult{}, fmt.Errorf("gohan/telemetry: spool erasure: %w", types.ErrExportShutdown)
	}
	var active SubjectErasure
	hasActive := false
	switch {
	case hasTombstone:
		active, hasActive = existing, true
	case s.erasing != nil:
		active, hasActive = cloneSubjectErasure(*s.erasing), true
	}
	if hasActive && !sameSubjectErasure(active, subjects) {
		if s.erasing == nil || !sameSubjectErasure(*s.erasing, active) {
			r := cloneSubjectErasure(active)
			s.erasing = &r
		}
		s.mu.Unlock()
		return ErasureResult{}, fmt.Errorf("gohan/telemetry: spool erasure: rule for %q is still pending", active.Attr)
	}
	s.mu.Unlock()

	if !hasActive || !hasTombstone {
		if err := writeErasureTombstone(s.dir, subjects); err != nil {
			return ErasureResult{}, err
		}
	}

	s.mu.Lock()
	if s.erasing == nil || !sameSubjectErasure(*s.erasing, subjects) {
		r := cloneSubjectErasure(subjects)
		s.erasing = &r
	}
	var admitted ErasureResult
	kept := make([]admittedRec, 0, len(s.admitted))
	for _, a := range s.admitted {
		if matchErasure(subjects, a.orig) {
			admitted.Records++
			continue
		}
		kept = append(kept, a)
	}
	s.admitted = kept
	s.mu.Unlock()

	res, err := s.compactErasure(ctx, subjects)
	res.Records += admitted.Records
	if err != nil {
		return res, fmt.Errorf("gohan/telemetry: spool erasure: %w", err)
	}
	if err := clearErasureTombstone(s.dir); err != nil {
		return res, err
	}
	s.mu.Lock()
	s.erasing = nil
	s.mu.Unlock()
	return res, nil
}
