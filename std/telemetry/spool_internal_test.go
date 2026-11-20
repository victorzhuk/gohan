package telemetry

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// rollbackSpan is the minimal span record the internal tests append.
func rollbackSpan(id string) types.ExportRecord {
	return types.ExportRecord{
		SchemaVersion: types.CurrentExportSchemaVersion,
		ID:            types.RecordID(id),
		Resource:      types.ResourceIdentity{Name: "gohan"},
		Signal:        types.SignalSpan,
		Span:          &types.SpanRecord{Name: "chat", Outcome: types.SpanOK},
	}
}

func rollbackConfig(quota, seg int64) SpoolConfig {
	return SpoolConfig{
		ByteQuota:       quota,
		SegmentBytes:    seg,
		MaxPendingAge:   time.Hour,
		Retry:           RetryPolicy{MaxAttempts: 3, Backoff: time.Millisecond, MaxBackoff: 10 * time.Millisecond},
		Workers:         1,
		RequestDeadline: time.Second,
	}
}

type noopDest struct{ name string }

func (d *noopDest) Name() string { return d.name }

func (d *noopDest) Capabilities() types.DestinationCapabilities {
	return types.DestinationCapabilities{
		Signals:     []types.ExportSignalKind{types.SignalSpan, types.SignalMetric},
		Replay:      types.ReplayDedupByID,
		Temporality: types.TemporalityCumulative,
	}
}

func (d *noopDest) Export(context.Context, []types.ExportRecord) ([]types.RecordOutcome, error) {
	return nil, errors.New("no delivery")
}

func rollbackFrameLen(t *testing.T, rec types.ExportRecord) int64 {
	t.Helper()
	body, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshal record: %v", err)
	}
	return int64(spoolHeaderSize + len(body))
}

// rollbackFrames decodes every frame of every seg file in the stream.
func rollbackFrames(t *testing.T, dir, dest string) []spoolRec {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(dir, dest))
	if err != nil {
		t.Fatalf("read stream dir: %v", err)
	}
	var segs []string
	for _, e := range entries {
		if e.Type().IsRegular() && strings.HasPrefix(e.Name(), "seg-") {
			segs = append(segs, e.Name())
		}
	}
	var recs []spoolRec
	for i, seg := range segs {
		_, _, _, segRecs, err := scanSegment(filepath.Join(dir, dest, seg), i == len(segs)-1)
		if err != nil {
			t.Fatalf("scan %s: %v", seg, err)
		}
		recs = append(recs, segRecs...)
	}
	return recs
}

// The critical rollback regression: a write failure on the segment a roll
// created must undo only that empty segment, never zero-extend it toward
// the previous segment's size.
func TestSpoolRollbackAfterRoll(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	r1 := rollbackSpan("r1")
	segBytes := rollbackFrameLen(t, r1)
	s, err := OpenSpool(dir, []types.ExportDestination{&noopDest{name: "wal"}}, rollbackConfig(1<<20, segBytes))
	if err != nil {
		t.Fatalf("OpenSpool: %v", err)
	}
	if err := s.Append(ctx, "wal", []types.ExportRecord{r1}); err != nil {
		t.Fatalf("Append r1: %v", err)
	}
	quotaBefore := s.Health().PendingBytes

	st := s.dests["wal"]
	st.fault = func() error { return syscall.ENOSPC }
	err = s.Append(ctx, "wal", []types.ExportRecord{rollbackSpan("r2")})
	st.fault = nil
	if err == nil {
		t.Fatal("append after roll succeeded, the injected fault did not fire")
	}
	if !errors.Is(err, ErrSpoolDiskFull) {
		t.Fatalf("err = %v, want ErrSpoolDiskFull", err)
	}
	if got := s.Health().PendingBytes; got != quotaBefore {
		t.Fatalf("pending bytes after failed roll = %d, want the pre-append %d", got, quotaBefore)
	}
	if _, err := s.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	s2, err := OpenSpool(dir, []types.ExportDestination{&noopDest{name: "wal"}}, rollbackConfig(1<<20, 1<<20))
	if err != nil {
		t.Fatalf("reopen after failed roll: %v", err)
	}
	defer func() { _, _ = s2.Shutdown(ctx) }()
	frames := rollbackFrames(t, dir, "wal")
	if len(frames) != 1 || frames[0].rec.ID != types.RecordID("r1") {
		t.Fatalf("frames after reopen = %d records, want only intact r1", len(frames))
	}
	if err := s2.Append(ctx, "wal", []types.ExportRecord{rollbackSpan("r3")}); err != nil {
		t.Fatalf("Append r3 after reopen: %v", err)
	}
	frames = rollbackFrames(t, dir, "wal")
	if len(frames) != 2 || frames[0].rec.ID != types.RecordID("r1") || frames[1].rec.ID != types.RecordID("r3") {
		t.Fatalf("frames after post-reopen append = %d records, want r1 then r3", len(frames))
	}
}

// The sequence high-water must be durable before compaction unlinks the
// original segments: a fault inside the unlink window still leaves the
// removed sequence numbers consumed, so a later append never reuses them.
func TestSpoolErasurePersistsSeqBeforeUnlink(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	s, err := OpenSpool(dir, []types.ExportDestination{&noopDest{name: "wal"}}, rollbackConfig(1<<20, 1<<20))
	if err != nil {
		t.Fatalf("OpenSpool: %v", err)
	}
	var erasedSeq uint64
	for _, id := range []string{"r1", "r2", "r3"} {
		rec := rollbackSpan(id)
		if id == "r3" {
			rec.Resource.Attrs = []types.Attr{{Key: "sub", Value: "alice"}}
		}
		if err := s.Append(ctx, "wal", []types.ExportRecord{rec}); err != nil {
			t.Fatalf("Append %s: %v", id, err)
		}
	}
	erasedSeq = s.seq

	s.failRemove = func(string) error { return errors.New("injected unlink failure") }
	_, err = s.EraseSubjects(ctx, SubjectErasure{Attr: "sub", Values: []string{"alice"}})
	s.failRemove = nil
	if err == nil {
		t.Fatal("erasure succeeded past the injected unlink failure")
	}
	if _, err := s.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	seq, ok := loadSpoolState(dir)
	if !ok || seq < erasedSeq {
		t.Fatalf("persisted state = %d (present %t), want >= %d: high-water must precede the unlink", seq, ok, erasedSeq)
	}

	s2, err := OpenSpool(dir, []types.ExportDestination{&noopDest{name: "wal"}}, rollbackConfig(1<<20, 1<<20))
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _, _ = s2.Shutdown(ctx) }()
	if err := s2.Append(ctx, "wal", []types.ExportRecord{rollbackSpan("r4")}); err != nil {
		t.Fatalf("Append r4: %v", err)
	}
	for _, f := range rollbackFrames(t, dir, "wal") {
		if f.rec.ID == types.RecordID("r4") && f.seq <= erasedSeq {
			t.Fatalf("r4 seq = %d, want > %d: the erased record's number was reused", f.seq, erasedSeq)
		}
	}
}

func TestDestHeadSkipsAckedPrefix(t *testing.T) {
	st := &spoolStream{name: "wal", pending: []spoolRec{
		{seq: 1, rec: rollbackSpan("a")},
		{seq: 2, rec: rollbackSpan("b")},
	}}
	dd := newDestDelivery(nil, st, 1)
	head, ok := dd.head()
	if !ok || head.seq != 2 {
		t.Fatalf("head = seq %d (ok %t), want the first unacked record seq 2", head.seq, ok)
	}
}

func TestMatchErasureNormalizesScalars(t *testing.T) {
	rule := SubjectErasure{Attr: "sub", Values: []string{"42", "true"}}
	rec := func(v any) types.ExportRecord {
		return types.ExportRecord{
			SchemaVersion: types.CurrentExportSchemaVersion,
			ID:            types.RecordID("r"),
			Resource:      types.ResourceIdentity{Name: "gohan", Attrs: []types.Attr{{Key: "sub", Value: v}}},
			Signal:        types.SignalSpan,
			Span:          &types.SpanRecord{Name: "chat", Outcome: types.SpanOK},
		}
	}
	for _, v := range []any{"42", 42, int64(42), uint64(42), float64(42), true} {
		if !matchErasure(rule, rec(v)) {
			t.Fatalf("matchErasure(%v) = false, want match", v)
		}
	}
	for _, v := range []any{"43", false, nil, []any{"42"}} {
		if matchErasure(rule, rec(v)) {
			t.Fatalf("matchErasure(%v) = true, want no match", v)
		}
	}
}
