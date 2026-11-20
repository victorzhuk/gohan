package telemetry_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/telemetry"
)

// A torn tail in the highest seg file must be repaired even when an
// orphan tmpseg sits after it in sort order, and the orphan tmpseg must
// be retired at open instead of shadowing later compaction output.
func TestWalTmpsegOrphanRetiredAndSegTailRepaired(t *testing.T) {
	ctx := boundedCtx(t)
	dir := t.TempDir()
	b1 := walEncode(1, spanRecord("r1"))
	torn := append(append([]byte{}, b1...), 0xAA, 0xBB, 0x05)
	walWriteSeg(t, dir, "wal", "seg-00000000", torn)
	b2 := walEncode(2, spanRecord("k2"))
	b3 := walEncode(3, spanRecord("k3"))
	walWriteSeg(t, dir, "wal", "tmpseg-0000", append(b2, b3...))

	dest := newAcceptDest("wal")
	s := walOpenDests(t, dir, nil, walConfig(1<<20, 1<<20), dest)
	defer func() { _, _ = s.Shutdown(ctx) }()

	if _, err := os.Stat(filepath.Join(dir, "wal", "tmpseg-0000")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("orphan tmpseg survived open: %v", err)
	}
	f, err := s.Flush(ctx)
	if err != nil {
		t.Fatalf("Flush: %v", err)
	}
	if f.Delivered["wal"] != 3 {
		t.Fatalf("flush delivered = %v, want 3: r1 and the retired tmpseg's k2 k3 must be recovered", f.Delivered)
	}
	walAssertAttempts(t, [][][]string{dest.allAttempts()}, []string{"r1", "k2", "k3"})
}

// barrierDest holds every Export until the test releases it, so a
// delivery pass can be parked inside Export while Shutdown runs.
type barrierDest struct {
	name    string
	entered chan struct{}
	release chan struct{}
}

func newBarrierDest(name string) *barrierDest {
	return &barrierDest{name: name, entered: make(chan struct{}), release: make(chan struct{})}
}

func (d *barrierDest) Name() string { return d.name }

func (d *barrierDest) Capabilities() types.DestinationCapabilities {
	return types.DestinationCapabilities{
		Signals:     []types.ExportSignalKind{types.SignalSpan},
		Replay:      types.ReplayDedupByID,
		Temporality: types.TemporalityCumulative,
	}
}

func (d *barrierDest) Export(_ context.Context, recs []types.ExportRecord) ([]types.RecordOutcome, error) {
	select {
	case <-d.entered:
	default:
		close(d.entered)
	}
	<-d.release
	out := make([]types.RecordOutcome, 0, len(recs))
	for _, rec := range recs {
		out = append(out, types.RecordOutcome{ID: rec.ID, Status: types.OutcomeAccepted})
	}
	return out, nil
}

// Shutdown must not persist cursors while a delivery pass is still in
// flight: the workers stop first, so the final cursor never races a
// pass's own write on one temp file.
func TestWalShutdownWaitsForInFlightPass(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	dest := newBarrierDest("wal")
	s := walOpenDests(t, dir, nil, walConfig(1<<20, 1<<20), dest)
	walAppend(t, s, "wal", "a1")

	shutdownDone := make(chan error, 1)
	go func() {
		_, err := s.Shutdown(ctx)
		shutdownDone <- err
	}()

	<-dest.entered
	// The drain grace is 100ms; after it passes, Shutdown still must not
	// have returned: it is stopped-waiting on the in-flight pass.
	time.Sleep(400 * time.Millisecond)
	select {
	case err := <-shutdownDone:
		t.Fatalf("Shutdown returned while the pass was in flight: %v", err)
	default:
	}
	close(dest.release)
	if err := <-shutdownDone; err != nil {
		t.Fatalf("Shutdown() error = %v", err)
	}
	data, err := os.ReadFile(filepath.Join(dir, "wal", "cursor.json"))
	if err != nil {
		t.Fatalf("read cursor: %v", err)
	}
	var cursor telemetry.DestinationCursor
	if err := json.Unmarshal(data, &cursor); err != nil {
		t.Fatalf("cursor torn: %v (%q)", err, data)
	}
	if cursor.Acked != 1 {
		t.Fatalf("cursor acked = %d, want 1", cursor.Acked)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, "wal", "cursor.json*"))
	if len(matches) != 1 {
		t.Fatalf("cursor leftovers = %v, want only cursor.json", matches)
	}
}
