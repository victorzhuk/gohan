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
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

type SpoolFlush struct {
	Synced      int64                `json:"synced"`
	Delivered   map[string]int64     `json:"delivered,omitempty"`
	Undelivered types.UnresolvedWork `json:"undelivered"`
}

type BacklogDisposition string

const (
	BacklogDiscard BacklogDisposition = "discard"
	BacklogRetain  BacklogDisposition = "retain"
)

// spoolRec is one pending record in a destination stream: the wire record,
// its durable sequence number and the frame size it occupies on disk.
type spoolRec struct {
	seq   uint64
	rec   types.ExportRecord
	bytes int64
	at    time.Time
}

// destDelivery is the delivery state of one destination stream. The worker
// goroutine owns a pass at a time; Flush and Shutdown request passes by
// bumping drainSeq. pendingBatch is a batch selected but not yet handed
// off to Export, so an erasure can cancel it before it replays.
type destDelivery struct {
	dest types.ExportDestination
	st   *spoolStream

	mu           sync.Mutex
	cond         *sync.Cond
	acked        int64
	parked       map[types.RecordID]bool
	expired      map[types.RecordID]bool
	retries      int64
	headAtt      int
	pendingBatch *batchHandoff

	drainSeq      int
	lastSeq       int
	passSeq       int
	drainCx       context.Context
	passDelivered int64
	stopped       bool
	done          chan struct{}
}

type batchHandoff struct {
	canceled bool
}

func newDestDelivery(dest types.ExportDestination, st *spoolStream, acked int64) *destDelivery {
	dd := &destDelivery{
		dest:    dest,
		st:      st,
		acked:   acked,
		parked:  make(map[types.RecordID]bool),
		expired: make(map[types.RecordID]bool),
		done:    make(chan struct{}),
	}
	dd.cond = sync.NewCond(&dd.mu)
	return dd
}

func (s *Spool) report(ctx context.Context, d types.ExportDiagnostic) {
	s.sc.diag.Report(ctx, d)
}

// workDest is the one delivery worker per destination. Delivery passes run
// only for an explicit Flush or Shutdown drain, always under the drainer's
// context so a blocked destination cannot hang the spool.
func (s *Spool) workDest(dd *destDelivery) {
	defer close(dd.done)
	for {
		dd.mu.Lock()
		for dd.lastSeq == dd.drainSeq && !dd.stopped {
			dd.cond.Wait()
		}
		if dd.stopped {
			dd.drainCx = nil
			dd.cond.Broadcast()
			dd.mu.Unlock()
			return
		}
		dd.lastSeq = dd.drainSeq
		req := dd.lastSeq
		cx := dd.drainCx
		dd.mu.Unlock()
		if cx == nil {
			cx = context.Background()
		}
		n := s.deliverPass(cx, dd)
		dd.mu.Lock()
		dd.passDelivered = n
		dd.passSeq = req
		if dd.lastSeq == dd.drainSeq {
			dd.drainCx = nil
		}
		dd.cond.Broadcast()
		dd.mu.Unlock()
	}
}

func (dd *destDelivery) head() (spoolRec, bool) {
	batch := dd.st.headBatch(dd.acked, 1)
	if len(batch) == 0 {
		return spoolRec{}, false
	}
	return batch[0], true
}

// headBatch copies up to n records starting at the first unacked record,
// under the stream lock, so a delivery pass snapshots a consistent batch
// without nesting locks.
func (st *spoolStream) headBatch(acked int64, n int) []spoolRec {
	st.mu.Lock()
	defer st.mu.Unlock()
	start := 0
	for start < len(st.pending) && int64(st.pending[start].seq) <= acked {
		start++
	}
	end := min(start+n, len(st.pending))
	if start >= end {
		return nil
	}
	return append([]spoolRec(nil), st.pending[start:end]...)
}

// deliverPass runs one bounded delivery pass: batches in strict sequence
// order, the outcome state machine per record, retry with exponential
// backoff within the pass, then cursor persistence before reclaim.
func (s *Spool) deliverPass(ctx context.Context, dd *destDelivery) int64 {
	var delivered int64
pass:
	for {
		s.walMu.Lock()
		s.mu.Lock()
		var rule SubjectErasure
		hasRule := s.erasing != nil
		if hasRule {
			rule = *s.erasing
		}
		s.mu.Unlock()

		dd.mu.Lock()
		head, ok := dd.head()
		if !ok || dd.parked[head.rec.ID] || dd.expired[head.rec.ID] {
			dd.mu.Unlock()
			s.walMu.Unlock()
			break
		}
		if time.Since(head.at) > s.cfg.MaxPendingAge {
			dd.expired[head.rec.ID] = true
			dd.mu.Unlock()
			s.walMu.Unlock()
			break
		}
		batch := dd.st.headBatch(dd.acked, DefaultSpoolBatchRecords)
		if hasRule {
			if m := slices.IndexFunc(batch, func(r spoolRec) bool { return matchErasure(rule, r.rec) }); m >= 0 {
				batch = batch[:m]
			}
		}
		var handoff *batchHandoff
		if len(batch) > 0 {
			handoff = &batchHandoff{}
			dd.pendingBatch = handoff
		}
		dd.mu.Unlock()
		s.walMu.Unlock()
		if len(batch) == 0 {
			break
		}
		if s.beforeHandoff != nil {
			s.beforeHandoff()
		}
		dd.mu.Lock()
		if handoff.canceled {
			if dd.pendingBatch == handoff {
				dd.pendingBatch = nil
			}
			dd.mu.Unlock()
			continue pass
		}
		if dd.pendingBatch == handoff {
			dd.pendingBatch = nil
		}
		dd.mu.Unlock()

		actx, cancel := context.WithTimeout(ctx, s.cfg.RequestDeadline)
		outcomes, xerr := dd.dest.Export(actx, spoolRecBodies(batch))
		cancel()

		blocked, retryable, nd := s.applyOutcomes(ctx, dd, batch, outcomes, xerr)
		delivered += nd
		if ctx.Err() != nil {
			break
		}
		if !blocked {
			continue
		}
		if !retryable {
			break
		}
		dd.mu.Lock()
		if nd > 0 {
			dd.headAtt = 0
		}
		dd.headAtt++
		exhausted := nd == 0 && dd.headAtt >= s.cfg.Retry.MaxAttempts
		present := false
		if exhausted {
			present = dd.st.hasSeq(head.seq)
			if present {
				dd.parked[head.rec.ID] = true
			}
		}
		wait := s.backoffFor(dd.headAtt)
		dd.mu.Unlock()
		if exhausted {
			if present {
				s.report(ctx, types.ExportDiagnostic{Kind: types.DiagDeliveryDropped, Name: dd.st.name, Dropped: 1,
					Err: fmt.Errorf("gohan/telemetry: spool %s: record %s: retry budget exhausted", dd.st.name, head.rec.ID)})
			}
			break
		}
		if sleepCtx(ctx, wait) {
			break
		}
	}
	if delivered > 0 {
		if err := dd.persistCursor(); err != nil {
			s.report(ctx, types.ExportDiagnostic{Kind: DiagSpoolCorrupt, Name: dd.st.name, Err: err})
		} else {
			s.reclaim(dd)
		}
	}
	return delivered
}

// applyOutcomes maps one Export result onto the durable outcome machine.
// The cursor advances only past a contiguous accepted prefix; a permanent
// rejection parks the stream at that record, an ambiguous one retains the
// record for a duplicating replay, and everything else retries.
func (s *Spool) applyOutcomes(ctx context.Context, dd *destDelivery, batch []spoolRec, outcomes []types.RecordOutcome, xerr error) (blocked, retryable bool, delivered int64) {
	byID := make(map[types.RecordID]types.RecordOutcome, len(outcomes))
	for _, o := range outcomes {
		byID[o.ID] = o
	}
	dd.mu.Lock()
	for _, r := range batch {
		if !dd.st.hasSeq(r.seq) {
			continue
		}
		o, ok := byID[r.rec.ID]
		switch {
		case ok && o.Status == types.OutcomeAccepted:
			dd.acked = int64(r.seq)
			delivered++
		case ok && o.Status == types.OutcomePermanent:
			dd.parked[r.rec.ID] = true
			diag := types.ExportDiagnostic{Kind: types.DiagDeliveryDropped, Name: dd.st.name, Err: messageErr(o.Message)}
			dd.mu.Unlock()
			s.report(ctx, diag)
			return true, false, delivered
		case ok && o.Status == types.OutcomeAmbiguous:
			dd.mu.Unlock()
			s.report(ctx, types.ExportDiagnostic{Kind: types.DiagDeliveryAmbiguous, Name: dd.st.name})
			return true, false, delivered
		default:
			dd.retries++
			dd.mu.Unlock()
			return true, true, delivered
		}
	}
	dd.mu.Unlock()
	return false, false, delivered
}

func (st *spoolStream) hasSeq(seq uint64) bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	for _, r := range st.pending {
		if r.seq == seq {
			return true
		}
	}
	return false
}

func (s *Spool) backoffFor(att int) time.Duration {
	b := s.cfg.Retry.Backoff
	for i := 1; i < att && b < s.cfg.Retry.MaxBackoff; i++ {
		b *= 2
	}
	return min(b, s.cfg.Retry.MaxBackoff)
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if err := ctx.Err(); err != nil {
		return true
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return true
	case <-t.C:
		return false
	}
}

func spoolRecBodies(batch []spoolRec) []types.ExportRecord {
	recs := make([]types.ExportRecord, 0, len(batch))
	for _, r := range batch {
		recs = append(recs, r.rec)
	}
	return recs
}

// persistCursor fsyncs the destination cursor. It runs before any
// acknowledged prefix is reclaimed, so a crash past remote acceptance can
// only replay the record, never lose it.
func (dd *destDelivery) persistCursor() error {
	dd.mu.Lock()
	acked := dd.acked
	dd.mu.Unlock()
	data, err := json.Marshal(DestinationCursor{Name: dd.st.name, Acked: acked})
	if err != nil {
		return fmt.Errorf("gohan/telemetry: spool %s: marshal cursor: %w", dd.st.name, err)
	}
	tmpFile, err := os.CreateTemp(dd.st.dir, "cursor.json.*.tmp")
	if err != nil {
		return fmt.Errorf("gohan/telemetry: spool %s: write cursor: %w", dd.st.name, err)
	}
	tmp := tmpFile.Name()
	defer func() { _ = os.Remove(tmp) }()
	f := tmpFile
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("gohan/telemetry: spool %s: write cursor: %w", dd.st.name, err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("gohan/telemetry: spool %s: sync cursor: %w", dd.st.name, err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("gohan/telemetry: spool %s: close cursor: %w", dd.st.name, err)
	}
	if err := os.Rename(tmp, filepath.Join(dd.st.dir, "cursor.json")); err != nil {
		return fmt.Errorf("gohan/telemetry: spool %s: persist cursor: %w", dd.st.name, err)
	}
	if err := syncDir(dd.st.dir); err != nil {
		return err
	}
	return nil
}

func loadCursor(dir string) (int64, bool) {
	f, err := os.OpenFile(filepath.Join(dir, "cursor.json"), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return 0, false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	if err != nil {
		return 0, false
	}
	var c DestinationCursor
	if err := json.Unmarshal(data, &c); err != nil {
		return 0, false
	}
	return c.Acked, true
}

// reclaim drops the acknowledged prefix from the stream: pending list and
// segment files. The cursor is already durable at this point.
func (s *Spool) reclaim(dd *destDelivery) {
	s.walMu.Lock()
	dd.mu.Lock()
	acked := dd.acked
	dd.mu.Unlock()
	st := dd.st
	st.mu.Lock()
	drop := 0
	for drop < len(st.pending) && int64(st.pending[drop].seq) <= acked {
		drop++
	}
	if drop == 0 {
		st.mu.Unlock()
		s.walMu.Unlock()
		return
	}
	var bytes int64
	for _, r := range st.pending[:drop] {
		bytes += r.bytes
	}
	kept := append([]spoolRec(nil), st.pending[drop:]...)
	st.mu.Unlock()
	err := s.compactStream(st, kept)
	if err == nil {
		st.mu.Lock()
		st.pending = kept
		st.mu.Unlock()
		s.mu.Lock()
		s.pending -= bytes
		s.mu.Unlock()
		s.walMu.Unlock()
		return
	}
	s.walMu.Unlock()
	s.report(context.Background(), types.ExportDiagnostic{Kind: DiagSpoolCorrupt, Name: st.name, Err: err})
}

// compactStream rewrites the stream to exactly kept records. Temp files
// carry a fresh generation so a retry never truncates or unlinks its own
// output. Temp files are fsynced and a first dir sync makes their directory
// entries durable BEFORE the originals are unlinked; a second dir sync after
// the renames makes the promoted segments durable. A crash mid-compaction
// leaves a recoverable union of old and temp segments. Callers hold walMu.
func (s *Spool) compactStream(st *spoolStream, kept []spoolRec) (err error) {
	st.mu.Lock()
	if st.f != nil {
		cerr := st.f.Close()
		st.f = nil
		st.size = 0
		st.mu.Unlock()
		if cerr != nil {
			st.resetAfterCompaction()
			return fmt.Errorf("gohan/telemetry: spool %s: close segment: %w", st.name, cerr)
		}
	} else {
		st.size = 0
		st.mu.Unlock()
	}
	defer func() {
		if err != nil {
			st.resetAfterCompaction()
		}
	}()
	entries, rerr := os.ReadDir(st.dir)
	if rerr != nil {
		return fmt.Errorf("gohan/telemetry: spool %s: read stream dir: %w", st.name, rerr)
	}
	var old []string
	for _, e := range entries {
		if !e.IsDir() && (strings.HasPrefix(e.Name(), "seg-") || strings.HasPrefix(e.Name(), "tmpseg-")) {
			old = append(old, e.Name())
		}
	}
	gen := nextCompactionGen(entries)
	tmpName := func(i int) string { return fmt.Sprintf("tmpseg-%d-%04d", gen, i) }
	var cur *os.File
	var curSize int64
	count := 0
	closeCur := func() error {
		if cur == nil {
			return nil
		}
		if serr := cur.Sync(); serr != nil {
			_ = cur.Close()
			return fmt.Errorf("gohan/telemetry: spool %s: sync compacted segment: %w", st.name, serr)
		}
		if cerr := cur.Close(); cerr != nil {
			return fmt.Errorf("gohan/telemetry: spool %s: close compacted segment: %w", st.name, cerr)
		}
		cur = nil
		return nil
	}
	for _, r := range kept {
		body, merr := json.Marshal(r.rec)
		if merr != nil {
			_ = closeCur()
			return fmt.Errorf("gohan/telemetry: spool %s: marshal record: %w", st.name, merr)
		}
		frame := spoolFrame(r.seq, body)
		framed := int64(len(frame))
		if cur != nil && curSize > 0 && curSize+framed > s.cfg.SegmentBytes {
			if cerr := closeCur(); cerr != nil {
				return cerr
			}
		}
		if cur == nil {
			path := filepath.Join(st.dir, tmpName(count))
			f, oerr := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
			if oerr != nil {
				_ = closeCur()
				return fmt.Errorf("gohan/telemetry: spool %s: open compacted segment: %w", st.name, oerr)
			}
			cur = f
			curSize = 0
			count++
		}
		if _, werr := cur.Write(frame); werr != nil {
			_ = closeCur()
			return fmt.Errorf("gohan/telemetry: spool %s: write compacted segment: %w", st.name, werr)
		}
		curSize += framed
	}
	if cerr := closeCur(); cerr != nil {
		return cerr
	}
	if len(old) == 0 && count == 0 {
		st.mu.Lock()
		st.next = 0
		st.size = 0
		st.dirDirty = false
		st.mu.Unlock()
		return nil
	}
	if count > 0 {
		if serr := s.fsyncDir(st.dir); serr != nil {
			return fmt.Errorf("gohan/telemetry: spool %s: sync compacted temp segments: %w", st.name, serr)
		}
	}
	for _, name := range old {
		if s.failRemove != nil {
			if ferr := s.failRemove(name); ferr != nil {
				return fmt.Errorf("gohan/telemetry: spool %s: remove retired segment: %w", st.name, ferr)
			}
		}
		if rerr := os.Remove(filepath.Join(st.dir, name)); rerr != nil {
			return fmt.Errorf("gohan/telemetry: spool %s: remove retired segment: %w", st.name, rerr)
		}
	}
	for i := range count {
		if rerr := os.Rename(filepath.Join(st.dir, tmpName(i)), filepath.Join(st.dir, fmt.Sprintf("seg-%08d", i))); rerr != nil {
			return fmt.Errorf("gohan/telemetry: spool %s: promote compacted segment: %w", st.name, rerr)
		}
	}
	if serr := s.fsyncDir(st.dir); serr != nil {
		return serr
	}
	st.mu.Lock()
	st.size = 0
	st.next = count
	st.dirDirty = false
	st.mu.Unlock()
	if count > 0 {
		path := filepath.Join(st.dir, fmt.Sprintf("seg-%08d", count-1))
		if info, serr := os.Stat(path); serr == nil {
			if f, oerr := os.OpenFile(path, os.O_WRONLY|syscall.O_APPEND, 0); oerr == nil {
				st.mu.Lock()
				st.f = f
				st.size = info.Size()
				st.mu.Unlock()
			}
		}
	}
	return nil
}

func nextCompactionGen(entries []os.DirEntry) int {
	gen := 1
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, "tmpseg-") {
			continue
		}
		parts := strings.Split(strings.TrimPrefix(name, "tmpseg-"), "-")
		if len(parts) != 2 {
			continue
		}
		if n, err := strconv.Atoi(parts[0]); err == nil && n >= gen {
			gen = n + 1
		}
	}
	return gen
}

func (st *spoolStream) resetAfterCompaction() {
	st.mu.Lock()
	if st.f != nil {
		_ = st.f.Close()
		st.f = nil
	}
	st.size = 0
	st.mu.Unlock()
	next := 0
	if entries, err := os.ReadDir(st.dir); err == nil {
		for _, e := range entries {
			if e.IsDir() || !strings.HasPrefix(e.Name(), "seg-") {
				continue
			}
			if n, perr := strconv.Atoi(strings.TrimPrefix(e.Name(), "seg-")); perr == nil && n >= next {
				next = n + 1
			}
		}
	}
	st.mu.Lock()
	st.next = next
	st.size = 0
	st.dirDirty = false
	st.mu.Unlock()
}

// drainWithin requests one delivery pass and waits for that pass to reach
// a terminal state, allowing a grace window past ctx for an in-flight
// Export to land. A stopped worker is terminal.
func (dd *destDelivery) drainWithin(ctx context.Context) (delivered int64, unresolved int64) {
	finished := make(chan struct{})
	var grace atomic.Bool
	go func() {
		select {
		case <-ctx.Done():
			t := time.AfterFunc(graceWindow, func() {
				grace.Store(true)
				dd.mu.Lock()
				dd.cond.Broadcast()
				dd.mu.Unlock()
			})
			select {
			case <-t.C:
			case <-finished:
				t.Stop()
			}
		case <-finished:
		}
	}()
	defer close(finished)
	dd.mu.Lock()
	dd.drainSeq++
	target := dd.drainSeq
	dd.drainCx = ctx
	dd.cond.Broadcast()
	for !dd.stopped && dd.passSeq < target && !grace.Load() {
		dd.cond.Wait()
	}
	delivered = dd.passDelivered
	dd.mu.Unlock()
	dd.st.mu.Lock()
	unresolved = int64(len(dd.st.pending))
	dd.st.mu.Unlock()
	return delivered, unresolved
}

func (s *Spool) registeredDests() map[string]*destDelivery {
	s.mu.Lock()
	reg := make(map[string]*destDelivery, len(s.dds))
	for name, dd := range s.dds {
		reg[name] = dd
	}
	s.mu.Unlock()
	return reg
}

func (s *Spool) drainAll(ctx context.Context) (delivered map[string]int64, unresolved map[string]int64) {
	reg := s.registeredDests()
	delivered = make(map[string]int64, len(reg))
	unresolved = make(map[string]int64, len(reg))
	for name, dd := range reg {
		d, u := dd.drainWithin(ctx)
		delivered[name] = d
		unresolved[name] = u
	}
	s.mu.Lock()
	retained := make(map[string]*spoolStream)
	for name, st := range s.dests {
		if _, ok := reg[name]; !ok {
			retained[name] = st
		}
	}
	s.mu.Unlock()
	for name, st := range retained {
		st.mu.Lock()
		unresolved[name] = int64(len(st.pending))
		st.mu.Unlock()
	}
	return delivered, unresolved
}

func (dd *destDelivery) cancelPendingBatch() {
	dd.mu.Lock()
	if dd.pendingBatch != nil {
		dd.pendingBatch.canceled = true
		dd.pendingBatch = nil
	}
	dd.mu.Unlock()
}

// syncAdmitted writes queued records into their streams and returns the
// count made durable plus per-destination failures. Diagnostics fire
// after the WAL lock is released.
func (s *Spool) syncAdmitted(ctx context.Context) (synced int64, failed map[string]int64, errs []error) {
	s.walMu.Lock()
	s.mu.Lock()
	if len(s.admitted) == 0 {
		s.mu.Unlock()
		s.walMu.Unlock()
		return 0, nil, nil
	}
	admitted := s.admitted
	s.admitted = nil
	rule := activeErasureLocked(s)
	s.mu.Unlock()

	byDest := make(map[string][]admittedRec, len(s.dests))
	for _, a := range admitted {
		byDest[a.dest] = append(byDest[a.dest], a)
	}
	dests := slices.Sorted(maps.Keys(byDest))
	var dropped []types.ExportDiagnostic
	for _, dest := range dests {
		entries := byDest[dest]
		recs := make([]types.ExportRecord, 0, len(entries))
		var erased int64
		for _, a := range entries {
			if rule != nil && matchErasure(*rule, a.orig) {
				erased++
				continue
			}
			recs = append(recs, a.rec)
		}
		if erased > 0 {
			dropped = append(dropped, types.ExportDiagnostic{Kind: types.DiagDeliveryDropped, Name: dest, Dropped: erased,
				Err: errors.New("gohan/telemetry: spool: record matched active erasure rule")})
		}
		if len(recs) == 0 {
			continue
		}
		s.mu.Lock()
		st, ok := s.dests[dest]
		if !ok {
			s.rejected++
			capacity := len(s.dests)
			s.mu.Unlock()
			if failed == nil {
				failed = make(map[string]int64, capacity)
			}
			failed[dest] += int64(len(recs))
			errs = append(errs, fmt.Errorf("gohan/telemetry: spool admit %q: %w", dest, types.ErrUnknownDestination))
			continue
		}
		s.mu.Unlock()
		committed, err := s.writeRecords(ctx, st, recs)
		synced += int64(committed)
		if err != nil {
			s.mu.Lock()
			s.rejected++
			capacity := len(s.dests)
			s.mu.Unlock()
			if failed == nil {
				failed = make(map[string]int64, capacity)
			}
			failed[dest] += int64(len(recs) - committed)
			errs = append(errs, err)
			continue
		}
		synced += int64(len(recs) - committed)
	}
	s.walMu.Unlock()
	for _, d := range dropped {
		s.report(ctx, d)
	}
	return synced, failed, errs
}

// Flush syncs admitted records, waits for one bounded delivery pass within
// ctx and reports synced, delivered and undelivered work separately.
func (s *Spool) Flush(ctx context.Context) (SpoolFlush, error) {
	s.mu.Lock()
	if s.shutdown {
		s.mu.Unlock()
		return SpoolFlush{}, nil
	}
	s.mu.Unlock()
	synced, failed, errs := s.syncAdmitted(ctx)

	delivered, unresolved := s.drainAll(ctx)
	s.closeCycle(ctx, false)
	var undelivered types.UnresolvedWork
	for dest, n := range unresolved {
		if f := failed[dest]; f > 0 {
			n += f
		}
		if n == 0 {
			continue
		}
		undelivered.Records += n
		if undelivered.ByDestination == nil {
			undelivered.ByDestination = make(map[string]int64, len(unresolved)+len(failed))
		}
		undelivered.ByDestination[dest] = n
	}
	for dest, n := range failed {
		if _, seen := unresolved[dest]; seen || n <= 0 {
			continue
		}
		undelivered.Records += n
		if undelivered.ByDestination == nil {
			undelivered.ByDestination = make(map[string]int64, len(failed))
		}
		undelivered.ByDestination[dest] = n
	}
	err := errors.Join(errs...)
	if ctx.Err() != nil {
		err = errors.Join(err, fmt.Errorf("gohan/telemetry: spool flush: %w", ctx.Err()))
	}
	del := make(map[string]int64, len(delivered))
	for dest, n := range delivered {
		if n > 0 {
			del[dest] = n
		}
	}
	return SpoolFlush{Synced: synced, Delivered: del, Undelivered: undelivered}, err
}

func (s *Spool) closeCycle(ctx context.Context, shutdown bool) {
	ender, ok := s.sc.diag.(cycleEnder)
	if !ok {
		return
	}
	if shutdown {
		ender.Shutdown(ctx)
		return
	}
	ender.Flush(ctx)
}

// Shutdown runs one final bounded drain, persists cursors, stops workers,
// closes segment files, releases the exclusive lock and is idempotent.
// Undelivered records stay durable for the next open.
func (s *Spool) Shutdown(ctx context.Context) (types.UnresolvedWork, error) {
	s.shutdownMu.Lock()
	defer s.shutdownMu.Unlock()
	s.opMu.Lock()
	defer s.opMu.Unlock()
	if s.shutdownDone {
		return s.shutdownWork, s.shutdownErr
	}

	s.walMu.Lock()
	s.mu.Lock()
	s.shutdown = true
	s.mu.Unlock()
	s.walMu.Unlock()

	var errs []error
	_, failed, syncErrs := s.syncAdmitted(ctx)
	errs = append(errs, syncErrs...)
	_, _ = s.drainAll(ctx)

	reg := s.registeredDests()
	dds := make([]*destDelivery, 0, len(reg))
	for _, dd := range reg {
		dds = append(dds, dd)
	}
	// The workers stop before the final cursor persist: a pass that
	// outlived its drain grace can still be inside deliverPass, and its
	// trailing persistCursor must not race the shutdown write on one
	// fixed temp file.
	for _, dd := range dds {
		dd.cancelPendingBatch()
		dd.mu.Lock()
		dd.stopped = true
		dd.cond.Broadcast()
		dd.mu.Unlock()
	}
	for _, dd := range dds {
		<-dd.done
	}
	for _, dd := range dds {
		if err := dd.persistCursor(); err != nil {
			errs = append(errs, err)
		}
	}
	work := types.UnresolvedWork{}
	s.mu.Lock()
	countStreams := make([]*spoolStream, 0, len(s.dests))
	for _, st := range s.dests {
		countStreams = append(countStreams, st)
	}
	s.mu.Unlock()
	counts := make(map[string]int64, len(countStreams)+len(failed))
	for dest, n := range failed {
		counts[dest] += n
	}
	for _, st := range countStreams {
		st.mu.Lock()
		pending := int64(len(st.pending))
		st.mu.Unlock()
		counts[st.name] += pending
	}
	for _, n := range counts {
		work.Records += n
	}
	if len(counts) > 0 {
		work.ByDestination = counts
	}
	s.closeCycle(ctx, true)

	s.walMu.Lock()
	s.mu.Lock()
	streams := make([]*spoolStream, 0, len(s.dests))
	for _, st := range s.dests {
		streams = append(streams, st)
	}
	s.mu.Unlock()
	for _, st := range streams {
		st.mu.Lock()
		if st.f != nil {
			if err := st.f.Close(); err != nil {
				errs = append(errs, fmt.Errorf("gohan/telemetry: spool %s: close segment: %w", st.name, err))
			}
			st.f = nil
		}
		st.mu.Unlock()
	}
	s.walMu.Unlock()

	_ = syscall.Flock(int(s.lock.Fd()), syscall.LOCK_UN)
	if err := s.lock.Close(); err != nil {
		errs = append(errs, fmt.Errorf("close spool lock: %w", err))
	}
	err := errors.Join(errs...)
	if ctx.Err() != nil {
		err = errors.Join(err, fmt.Errorf("gohan/telemetry: spool shutdown: %w", ctx.Err()))
	}
	s.shutdownDone = true
	s.shutdownWork = work
	s.shutdownErr = err
	return work, err
}

// Discard removes named pending records from dest through a synced
// compaction and returns how many were removed. It is the required
// disposition for parked and expired records.
func (s *Spool) Discard(ctx context.Context, dest string, ids ...types.RecordID) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s.walMu.Lock()
	defer s.walMu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	s.mu.Lock()
	if s.shutdown {
		s.mu.Unlock()
		return 0, fmt.Errorf("gohan/telemetry: spool discard: %w", types.ErrExportShutdown)
	}
	st, ok := s.dests[dest]
	if !ok {
		s.mu.Unlock()
		return 0, fmt.Errorf("gohan/telemetry: spool discard %q: %w", dest, types.ErrUnknownDestination)
	}
	dd := s.dds[dest]
	seq := s.seq
	reg := make([]*destDelivery, 0, len(s.dds))
	for _, d := range s.dds {
		reg = append(reg, d)
	}
	s.mu.Unlock()
	for _, d := range reg {
		d.cancelPendingBatch()
	}
	idset := make(map[types.RecordID]bool, len(ids))
	for _, id := range ids {
		idset[id] = true
	}
	st.mu.Lock()
	var removed int64
	var bytes int64
	var maxSeq uint64
	kept := make([]spoolRec, 0, len(st.pending))
	for _, r := range st.pending {
		if idset[r.rec.ID] {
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
		return 0, nil
	}
	st.mu.Unlock()
	// The high-water is durable before any original segment is unlinked:
	// a crash inside the compaction window must never reuse removed
	// sequence numbers.
	if serr := persistSpoolState(s.dir, max(seq, maxSeq)); serr != nil {
		return 0, fmt.Errorf("gohan/telemetry: spool %s: persist state: %w", st.name, serr)
	}
	err := s.compactStream(st, kept)
	if err != nil {
		return 0, err
	}
	st.mu.Lock()
	st.pending = kept
	st.mu.Unlock()
	s.mu.Lock()
	s.pending -= bytes
	s.mu.Unlock()
	if dd != nil {
		dd.mu.Lock()
		for id := range idset {
			delete(dd.parked, id)
			delete(dd.expired, id)
		}
		dd.mu.Unlock()
	}
	return removed, nil
}

// RemoveDestination deregisters dest after an explicit disposition of its
// backlog. Retained backlogs stay durable and quota-counted and resume when
// the same name is opened again.
func (s *Spool) RemoveDestination(ctx context.Context, dest string, disposition BacklogDisposition) error {
	switch disposition {
	case BacklogDiscard, BacklogRetain:
	default:
		return fmt.Errorf("gohan/telemetry: spool remove %q: unknown backlog disposition %q", dest, disposition)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.opMu.Lock()
	defer s.opMu.Unlock()
	s.mu.Lock()
	if s.shutdown {
		s.mu.Unlock()
		return fmt.Errorf("gohan/telemetry: spool remove %q: %w", dest, types.ErrExportShutdown)
	}
	dd, ok := s.dds[dest]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("gohan/telemetry: spool remove %q: %w", dest, types.ErrUnknownDestination)
	}
	s.mu.Unlock()
	dd.cancelPendingBatch()
	dd.mu.Lock()
	dd.stopped = true
	dd.cond.Broadcast()
	dd.mu.Unlock()
	<-dd.done

	s.walMu.Lock()
	defer s.walMu.Unlock()
	s.mu.Lock()
	if s.shutdown {
		s.mu.Unlock()
		return fmt.Errorf("gohan/telemetry: spool remove %q: %w", dest, types.ErrExportShutdown)
	}
	st, ok := s.dests[dest]
	if !ok || s.dds[dest] != dd {
		s.mu.Unlock()
		return fmt.Errorf("gohan/telemetry: spool remove %q: %w", dest, types.ErrUnknownDestination)
	}
	if disposition == BacklogRetain {
		delete(s.dds, dest)
		s.mu.Unlock()
		return nil
	}
	s.mu.Unlock()

	st.mu.Lock()
	f := st.f
	st.mu.Unlock()
	if f != nil {
		if err := f.Close(); err != nil {
			return fmt.Errorf("gohan/telemetry: spool remove %q: close segment: %w", dest, err)
		}
	}
	st.mu.Lock()
	var bytes int64
	for _, r := range st.pending {
		bytes += r.bytes
	}
	st.pending = nil
	st.f = nil
	st.mu.Unlock()
	s.mu.Lock()
	delete(s.dds, dest)
	delete(s.dests, dest)
	s.pending -= bytes
	s.mu.Unlock()
	if err := os.RemoveAll(st.dir); err != nil {
		return fmt.Errorf("gohan/telemetry: spool remove %q: %w", dest, err)
	}
	return nil
}

// SpoolSink adapts a Spool to RecordSink for adapter/otel: Ingest admits
// with bounded queue acceptance, Flush syncs and drains, Shutdown shuts
// down. The bridge promises bounded admission only.
func SpoolSink(s *Spool) types.RecordSink {
	return spoolSink{s: s}
}

type spoolSink struct{ s *Spool }

func (p spoolSink) Ingest(ctx context.Context, dest string, recs []types.ExportRecord) error {
	return p.s.Admit(ctx, dest, recs)
}

func (p spoolSink) Flush(ctx context.Context) (types.UnresolvedWork, error) {
	f, err := p.s.Flush(ctx)
	return f.Undelivered, err
}

func (p spoolSink) Shutdown(ctx context.Context) (types.UnresolvedWork, error) {
	return p.s.Shutdown(ctx)
}

var _ types.RecordSink = spoolSink{}

func sortedIDs(m map[types.RecordID]bool) []types.RecordID {
	return slices.Sorted(maps.Keys(m))
}
