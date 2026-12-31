package telemetry

import (
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

type rollbackAcceptDest struct{ *noopDest }

func (d *rollbackAcceptDest) Export(_ context.Context, recs []types.ExportRecord) ([]types.RecordOutcome, error) {
	out := make([]types.RecordOutcome, len(recs))
	for i, rec := range recs {
		out[i] = types.RecordOutcome{ID: rec.ID, Status: types.OutcomeAccepted}
	}
	return out, nil
}

func TestSpoolRollbackSafety(t *testing.T) {
	t.Run("telemetry.spool-rollback-safe", func(t *testing.T) {
		ctx := context.Background()
		dir := t.TempDir()
		r1 := rollbackSpan("r1")
		r2 := rollbackSpan("r2")
		r3 := rollbackSpan("r3")
		r4 := rollbackSpan("r4")
		frameLen := rollbackFrameLen(t, r1)

		s, err := OpenSpool(dir, []types.ExportDestination{&noopDest{name: "wal"}}, rollbackConfig(1<<20, frameLen))
		if err != nil {
			t.Fatalf("OpenSpool: %v", err)
		}
		st := s.dests["wal"]
		writes := 0
		st.fault = func() error {
			writes++
			if writes == 2 {
				return syscall.ENOSPC
			}
			return nil
		}
		err = s.Append(ctx, "wal", []types.ExportRecord{r1, r2})
		st.fault = nil
		if !errors.Is(err, ErrSpoolDiskFull) {
			t.Fatalf("Append r1,r2 err = %v, want ErrSpoolDiskFull", err)
		}
		if got := s.Health().PendingBytes; got != frameLen {
			t.Fatalf("pending bytes after failed roll = %d, want the committed %d", got, frameLen)
		}
		if _, err := s.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}

		s2, err := OpenSpool(dir, []types.ExportDestination{&noopDest{name: "wal"}}, rollbackConfig(1<<20, 1<<20))
		if err != nil {
			t.Fatalf("reopen after failed roll: %v", err)
		}
		frames := rollbackFrames(t, dir, "wal")
		if len(frames) != 1 || frames[0].rec.ID != types.RecordID("r1") {
			t.Fatalf("frames after reopen = %d records, want only committed r1", len(frames))
		}
		if got := s2.Health().PendingBytes; got != frameLen {
			t.Fatalf("pending bytes after reopen = %d, want %d", got, frameLen)
		}

		st2 := s2.dests["wal"]
		st2.fault = func() error {
			if _, err := st2.f.Write([]byte("torn")); err != nil {
				return err
			}
			return syscall.ENOSPC
		}
		err = s2.Append(ctx, "wal", []types.ExportRecord{r3})
		st2.fault = nil
		if !errors.Is(err, ErrSpoolDiskFull) {
			t.Fatalf("Append r3 err = %v, want ErrSpoolDiskFull", err)
		}
		if err := s2.Append(ctx, "wal", []types.ExportRecord{r4}); err != nil {
			t.Fatalf("Append r4 after partial write: %v", err)
		}
		if _, err := s2.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown reopen: %v", err)
		}
		frames = rollbackFrames(t, dir, "wal")
		if len(frames) != 2 || frames[0].rec.ID != types.RecordID("r1") || frames[1].rec.ID != types.RecordID("r4") {
			t.Fatalf("frames after partial write = %d records, want r1 then r4", len(frames))
		}
	})

	t.Run("directory sync after failed first frame", func(t *testing.T) {
		ctx := context.Background()
		dir := t.TempDir()
		r1 := rollbackSpan("r1")
		frameLen := rollbackFrameLen(t, r1)
		s, err := OpenSpool(dir, []types.ExportDestination{&noopDest{name: "wal"}}, rollbackConfig(1<<20, frameLen))
		if err != nil {
			t.Fatalf("OpenSpool: %v", err)
		}
		st := s.dests["wal"]
		var syncedDirs []string
		s.syncDirHook = func(path string) error {
			syncedDirs = append(syncedDirs, path)
			return nil
		}
		st.fault = func() error { return syscall.ENOSPC }
		err = s.Append(ctx, "wal", []types.ExportRecord{r1})
		st.fault = nil
		if !errors.Is(err, ErrSpoolDiskFull) {
			t.Fatalf("Append r1 err = %v, want ErrSpoolDiskFull", err)
		}
		if err := s.Append(ctx, "wal", []types.ExportRecord{r1}); err != nil {
			t.Fatalf("Append r1 after failed first frame: %v", err)
		}
		if len(syncedDirs) != 1 || syncedDirs[0] != st.dir {
			t.Fatalf("directory syncs = %v, want [%s]", syncedDirs, st.dir)
		}
		if got := s.Health().PendingBytes; got != frameLen {
			t.Fatalf("pending bytes = %d, want %d", got, frameLen)
		}
		if _, err := s.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
	})

	t.Run("Flush accounts later-roll failure", func(t *testing.T) {
		ctx := context.Background()
		dir := t.TempDir()
		r1 := rollbackSpan("r1")
		r2 := rollbackSpan("r2")
		frameLen := rollbackFrameLen(t, r1)
		dest := &rollbackAcceptDest{noopDest: &noopDest{name: "wal"}}
		s, err := OpenSpool(dir, []types.ExportDestination{dest}, rollbackConfig(1<<20, frameLen))
		if err != nil {
			t.Fatalf("OpenSpool: %v", err)
		}
		if err := s.Admit(ctx, "wal", []types.ExportRecord{r1, r2}); err != nil {
			t.Fatalf("Admit r1,r2: %v", err)
		}
		st := s.dests["wal"]
		writes := 0
		st.fault = func() error {
			writes++
			if writes == 2 {
				return syscall.ENOSPC
			}
			return nil
		}
		f, err := s.Flush(ctx)
		st.fault = nil
		if !errors.Is(err, ErrSpoolDiskFull) {
			t.Fatalf("Flush err = %v, want ErrSpoolDiskFull", err)
		}
		if f.Synced != 1 {
			t.Fatalf("flush synced = %d, want 1 committed before roll", f.Synced)
		}
		if f.Delivered["wal"] != 1 {
			t.Fatalf("flush delivered = %v, want 1 for wal", f.Delivered)
		}
		if f.Undelivered.Records != 1 || f.Undelivered.ByDestination["wal"] != 1 {
			t.Fatalf("flush undelivered = %+v, want 1 failed record for wal", f.Undelivered)
		}
		if _, err := s.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
	})

	t.Run("telemetry.spool-bounds-body-len", func(t *testing.T) {
		ctx := context.Background()
		dir := t.TempDir()
		stream := filepath.Join(dir, "wal")
		if err := os.MkdirAll(stream, 0o700); err != nil {
			t.Fatalf("mkdir stream: %v", err)
		}
		header := make([]byte, spoolHeaderSize)
		binary.LittleEndian.PutUint32(header[0:4], CurrentSpoolRecordVersion)
		binary.LittleEndian.PutUint64(header[4:12], 1)
		binary.LittleEndian.PutUint32(header[12:16], 0xFFFFFFFF)
		if err := os.WriteFile(filepath.Join(stream, "seg-00000000"), header, 0o600); err != nil {
			t.Fatalf("write segment: %v", err)
		}

		s, err := OpenSpool(dir, []types.ExportDestination{&noopDest{name: "wal"}}, rollbackConfig(1<<20, 1<<20))
		if err != nil {
			var ce *CorruptionError
			if !errors.As(err, &ce) {
				t.Fatalf("OpenSpool err = %v, want *CorruptionError or repaired tail", err)
			}
			return
		}
		h := s.Health()
		if _, err := s.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
		if h.Corruption.RepairedTails < 1 {
			t.Fatalf("repaired tails = %d, want the oversized frame tail repaired", h.Corruption.RepairedTails)
		}
	})
}
