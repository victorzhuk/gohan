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
	"syscall"

	"github.com/victorzhuk/gohan/core/types"
)

const spoolErasureFile = "erasure.json"

// matchErasure reports whether the record carries the subject attribute
// across resource identity attrs, span attrs and metric dimensions.
// Scalar attribute values are normalized to their canonical string form
// (the fmt.Sprint of string, bool and numeric kinds), so a rule value
// matches the attribute whether it was admitted as a number or arrives
// decoded from JSON as a float64. Non-scalar values never match.
func matchErasure(rule SubjectErasure, rec types.ExportRecord) bool {
	var vals map[string]bool
	hit := func(attrs []types.Attr) bool {
		for _, a := range attrs {
			if a.Key != rule.Attr {
				continue
			}
			s, ok := scalarString(a.Value)
			if !ok {
				continue
			}
			if vals == nil {
				vals = make(map[string]bool, len(rule.Values))
				for _, v := range rule.Values {
					vals[v] = true
				}
			}
			if vals[s] {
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
	return rec.Metric != nil && hit(rec.Metric.Dimensions)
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

// compactErasure removes every pending record matching the rule from all
// streams. Surviving records keep their sequence numbers and order and the
// cursor compacts with them. Retired segments are unlinked and the stream
// directory fsynced by compactStream before the stream counts as done.
func (s *Spool) compactErasure(ctx context.Context, rule SubjectErasure) (ErasureResult, error) {
	var res ErasureResult
	for _, name := range slices.Sorted(maps.Keys(s.dests)) {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		st := s.dests[name]
		st.mu.Lock()
		kept := make([]spoolRec, 0, len(st.pending))
		var removed, bytes int64
		var maxSeq uint64
		for _, r := range st.pending {
			if matchErasure(rule, r.rec) {
				removed++
				bytes += r.bytes
				if r.seq > maxSeq {
					maxSeq = r.seq
				}
				continue
			}
			kept = append(kept, r)
		}
		if removed == 0 {
			st.mu.Unlock()
			continue
		}
		var acked int64
		if dd := s.dds[name]; dd != nil {
			dd.mu.Lock()
			acked = dd.acked
			dd.mu.Unlock()
		} else if a, ok := loadCursor(st.dir); ok {
			acked = a
		}
		if maxSeq > uint64(acked) {
			// The high-water is durable before any original segment is
			// unlinked: a crash inside the compaction window must never
			// reuse the removed sequence numbers.
			s.mu.Lock()
			seq := s.seq
			s.mu.Unlock()
			if serr := persistSpoolState(s.dir, seq); serr != nil {
				st.mu.Unlock()
				return res, fmt.Errorf("gohan/telemetry: spool %s: persist state: %w", name, serr)
			}
		}
		err := s.compactStream(st, kept)
		if err == nil {
			st.pending = kept
		}
		st.mu.Unlock()
		if err != nil {
			return res, fmt.Errorf("gohan/telemetry: spool %s: erasure compaction: %w", name, err)
		}
		s.mu.Lock()
		s.pending -= bytes
		s.mu.Unlock()
		res.Records += removed
		res.Bytes += bytes
	}
	return res, nil
}

// clearErasureState drops in-memory parked and expired entries for records
// the erasure removed, so no stream stays gated on vanished IDs.
func (s *Spool) clearErasureState(rule SubjectErasure) {
	for _, dd := range s.dds {
		dd.mu.Lock()
		st := dd.st
		st.mu.Lock()
		for _, r := range st.pending {
			if matchErasure(rule, r.rec) {
				delete(dd.parked, r.rec.ID)
				delete(dd.expired, r.rec.ID)
			}
		}
		st.mu.Unlock()
		dd.mu.Unlock()
	}
}

// EraseSubjects removes every record matching the erasure rule from all
// streams, crash-safely, and never lets matching content replay again.
func (s *Spool) EraseSubjects(ctx context.Context, subjects SubjectErasure) (ErasureResult, error) {
	if err := ctx.Err(); err != nil {
		return ErasureResult{}, err
	}
	if subjects.Attr == "" {
		return ErasureResult{}, errors.New("gohan/telemetry: spool erasure: subject attribute key must not be empty")
	}
	s.mu.Lock()
	if s.shutdown {
		s.mu.Unlock()
		return ErasureResult{}, fmt.Errorf("gohan/telemetry: spool erasure: %w", types.ErrExportShutdown)
	}
	if err := writeErasureTombstone(s.dir, subjects); err != nil {
		s.mu.Unlock()
		return ErasureResult{}, err
	}
	s.erasure = &subjects
	var admitted ErasureResult
	kept := make([]admittedRec, 0, len(s.admitted))
	for _, a := range s.admitted {
		if matchErasure(subjects, a.rec) {
			admitted.Records++
			continue
		}
		kept = append(kept, a)
	}
	s.admitted = kept
	s.mu.Unlock()

	res, err := s.compactErasure(ctx, subjects)
	if err != nil {
		return res, fmt.Errorf("gohan/telemetry: spool erasure: %w", err)
	}
	res.Records += admitted.Records
	s.clearErasureState(subjects)
	if err := clearErasureTombstone(s.dir); err != nil {
		return res, err
	}
	s.mu.Lock()
	s.erasure = nil
	s.mu.Unlock()
	return res, nil
}
