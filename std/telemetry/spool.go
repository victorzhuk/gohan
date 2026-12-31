package telemetry

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

const CurrentSpoolRecordVersion = 1

const (
	DefaultSpoolAdmissionDepth = 2048
	DefaultSpoolBatchRecords   = 128
)

type RetryPolicy struct {
	MaxAttempts int
	Backoff     time.Duration
	MaxBackoff  time.Duration
}

type SpoolConfig struct {
	ByteQuota       int64
	SegmentBytes    int64
	MaxPendingAge   time.Duration
	Retry           RetryPolicy
	Workers         int
	RequestDeadline time.Duration
}

type spoolConfig struct {
	diag      types.Diagnostics
	diagGiven bool
	redactor  types.Redactor
	policy    types.RedactionPolicy
	content   ContentMapping
	admission int
}

type SpoolOption func(*spoolConfig)

func WithSpoolDiagnostics(d types.Diagnostics) SpoolOption {
	return func(c *spoolConfig) { c.diag = d; c.diagGiven = d != nil }
}

func WithSpoolRedactor(r types.Redactor, p types.RedactionPolicy) SpoolOption {
	return func(c *spoolConfig) { c.redactor = r; c.policy = p }
}

func WithSpoolContentCapture(content ContentMapping) SpoolOption {
	return func(c *spoolConfig) { c.content = content }
}

func WithSpoolAdmissionDepth(n int) SpoolOption {
	return func(c *spoolConfig) { c.admission = n }
}

const (
	spoolHeaderSize    = 20
	maxSpoolFrameBytes = 64 << 20
	spoolSegmentGlob   = "seg-*"
	spoolStateFile     = "state.json"
)

// spoolInventory lists every stream directory under the spool root: the
// durable stream inventory is the directory listing, so a retained backlog
// survives even when no destination supplies its name.
func spoolInventory(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("read spool dir: %w", err)
	}
	var names []string
	for _, e := range entries {
		if !e.IsDir() || !filepath.IsLocal(e.Name()) {
			continue
		}
		names = append(names, e.Name())
	}
	return names, nil
}

// persistSpoolState durably records the sequence high-water when a
// compaction discards records no cursor proves, so recovery never
// reuses a sequence number.
func persistSpoolState(dir string, seq uint64) error {
	data, err := json.Marshal(spoolMeta{Seq: seq})
	if err != nil {
		return fmt.Errorf("gohan/telemetry: spool: marshal state: %w", err)
	}
	tmp := filepath.Join(dir, spoolStateFile+".tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return fmt.Errorf("gohan/telemetry: spool: write state: %w", err)
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return fmt.Errorf("gohan/telemetry: spool: write state: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("gohan/telemetry: spool: sync state: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("gohan/telemetry: spool: close state: %w", err)
	}
	if err := os.Rename(tmp, filepath.Join(dir, spoolStateFile)); err != nil {
		return fmt.Errorf("gohan/telemetry: spool: persist state: %w", err)
	}
	return syncDir(dir)
}

func loadSpoolState(dir string) (uint64, bool) {
	f, err := os.OpenFile(filepath.Join(dir, spoolStateFile), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return 0, false
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(f)
	if err != nil {
		return 0, false
	}
	var m spoolMeta
	if err := json.Unmarshal(data, &m); err != nil {
		return 0, false
	}
	return m.Seq, true
}

type spoolMeta struct {
	Seq uint64 `json:"seq"`
}

func OpenSpool(dir string, dests []types.ExportDestination, cfg SpoolConfig, opts ...SpoolOption) (*Spool, error) {
	sc := spoolConfig{content: ContentNone, admission: DefaultSpoolAdmissionDepth}
	for _, opt := range opts {
		opt(&sc)
	}
	if !sc.diagGiven {
		sc.diag = defaultDiagnostics()
	}
	if err := validateSpoolConfig(cfg); err != nil {
		return nil, err
	}
	names := make([]string, 0, len(dests))
	seen := make(map[string]bool, len(dests))
	for _, dest := range dests {
		if dest == nil {
			return nil, fmt.Errorf("gohan/telemetry: OpenSpool needs a non-nil destination")
		}
		name := dest.Name()
		if name == "" {
			return nil, fmt.Errorf("gohan/telemetry: OpenSpool needs a non-empty destination name")
		}
		if !filepath.IsLocal(name) {
			return nil, fmt.Errorf("gohan/telemetry: invalid destination name %q", name)
		}
		if seen[name] {
			return nil, fmt.Errorf("gohan/telemetry: duplicate destination %q", name)
		}
		seen[name] = true
		names = append(names, name)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("open spool dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("open spool dir: %w", err)
	}
	lock, err := os.OpenFile(filepath.Join(dir, "lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open spool lock: %w", err)
	}
	if err := os.Chmod(filepath.Join(dir, "lock"), 0o600); err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("open spool lock: %w", err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close()
		return nil, fmt.Errorf("gohan/telemetry: open spool %s: %w", dir, ErrSpoolLocked)
	}
	s := &Spool{
		dir:   dir,
		cfg:   cfg,
		sc:    sc,
		lock:  lock,
		dests: make(map[string]*spoolStream, len(names)),
		dds:   make(map[string]*destDelivery, len(names)),
	}
	destIfc := make(map[string]types.ExportDestination, len(dests))
	for _, dest := range dests {
		destIfc[dest.Name()] = dest
	}
	inventory, err := spoolInventory(dir)
	if err != nil {
		_ = lock.Close()
		return nil, err
	}
	names = append(names, inventory...)
	slices.Sort(names)
	names = slices.Compact(names)
	var maxAcked uint64
	for _, name := range names {
		st, acked, err := s.recoverStream(name)
		if err != nil {
			s.sc.diag.Report(context.Background(), types.ExportDiagnostic{Kind: DiagSpoolCorrupt, Name: name, Err: err})
			_ = lock.Close()
			return nil, err
		}
		s.dests[name] = st
		if dest, ok := destIfc[name]; ok {
			s.dds[name] = newDestDelivery(dest, st, acked)
		}
		if seq := uint64(acked); seq > maxAcked {
			maxAcked = seq
		}
	}
	if metaSeq, ok := loadSpoolState(dir); ok && metaSeq > s.seq {
		s.seq = metaSeq
	}
	if maxAcked > s.seq {
		s.seq = maxAcked
	}
	rule, hasTombstone, err := loadErasure(dir)
	if err != nil {
		s.sc.diag.Report(context.Background(), types.ExportDiagnostic{Kind: DiagSpoolCorrupt, Err: err})
		_ = lock.Close()
		return nil, err
	}
	if hasTombstone {
		s.walMu.Lock()
		_, cerr := s.compactErasure(context.Background(), rule)
		s.walMu.Unlock()
		if cerr != nil {
			_ = lock.Close()
			return nil, fmt.Errorf("gohan/telemetry: open spool %s: complete interrupted erasure: %w", dir, cerr)
		}
		if err := clearErasureTombstone(dir); err != nil {
			_ = lock.Close()
			return nil, err
		}
	}
	for _, dd := range s.dds {
		go s.workDest(dd)
	}
	return s, nil
}

func validateSpoolConfig(cfg SpoolConfig) error {
	switch {
	case cfg.ByteQuota <= 0:
		return spoolConfigErr("ByteQuota")
	case cfg.SegmentBytes <= 0:
		return spoolConfigErr("SegmentBytes")
	case cfg.MaxPendingAge <= 0:
		return spoolConfigErr("MaxPendingAge")
	case cfg.Retry.MaxAttempts <= 0:
		return spoolConfigErr("Retry.MaxAttempts")
	case cfg.Retry.Backoff <= 0:
		return spoolConfigErr("Retry.Backoff")
	case cfg.Retry.MaxBackoff <= 0:
		return spoolConfigErr("Retry.MaxBackoff")
	case cfg.Workers <= 0:
		return spoolConfigErr("Workers")
	case cfg.RequestDeadline <= 0:
		return spoolConfigErr("RequestDeadline")
	}
	return nil
}

func spoolConfigErr(field string) error {
	return fmt.Errorf("gohan/telemetry: spool config: %s must be positive: %w", field, ErrSpoolConfig)
}

type spoolStream struct {
	name string
	dir  string

	mu   sync.Mutex
	f    *os.File
	size int64
	next int

	pending []spoolRec

	// fault, set only by fault-injection tests, fails every frame write
	// while armed so the rollback path is reachable without a full disk.
	fault func() error
	// dirDirty records that the open segment's directory entry is not yet
	// durable; the next commit must sync the stream directory.
	dirDirty bool
}

type admittedRec struct {
	dest string
	rec  types.ExportRecord
	orig types.ExportRecord
}

type Spool struct {
	dir   string
	cfg   SpoolConfig
	sc    spoolConfig
	lock  *os.File
	dests map[string]*spoolStream
	dds   map[string]*destDelivery

	walMu        sync.Mutex
	opMu         sync.Mutex
	shutdownMu   sync.Mutex
	shutdownDone bool
	shutdownWork types.UnresolvedWork
	shutdownErr  error

	mu       sync.Mutex
	seq      uint64
	pending  int64
	admitted []admittedRec
	rejected int64
	corrupt  CorruptionReport
	shutdown bool
	erasing  *SubjectErasure

	// failRemove, set only by fault-injection tests, fails every
	// retired-segment unlink so the persist-before-unlink window is
	// reachable.
	failRemove func(name string) error
	// syncDirHook, set only by fault-injection tests, observes or fails
	// stream directory syncs.
	syncDirHook func(path string) error
	// beforeHandoff, set only by fault-injection tests, runs after a
	// delivery batch is selected and before the handoff check.
	beforeHandoff func()
}

func (s *Spool) fsyncDir(path string) error {
	if s.syncDirHook != nil {
		return s.syncDirHook(path)
	}
	return syncDir(path)
}

type SubjectErasure struct {
	Attr   string   `json:"attr"`   // attribute key identifying the subject
	Values []string `json:"values"` // matching string values are erased
}

type ErasureResult struct {
	Records int64 `json:"records"`
	Bytes   int64 `json:"bytes"`
}

type CorruptionKind string

const (
	CorruptionTail     CorruptionKind = "incomplete_tail"
	CorruptionChecksum CorruptionKind = "checksum"
	CorruptionFraming  CorruptionKind = "framing"
	CorruptionVersion  CorruptionKind = "version"
)

type CorruptionError struct {
	Kind   CorruptionKind
	Path   string
	Offset int64
	Err    error
}

func (e *CorruptionError) Error() string {
	return fmt.Sprintf("gohan/telemetry: spool segment %s: %s corruption at offset %d: %v", e.Path, e.Kind, e.Offset, e.Err)
}

func (e *CorruptionError) Unwrap() error { return e.Err }

var (
	ErrSpoolLocked   = errors.New("gohan: spool is owned by another writer")
	ErrSpoolConfig   = errors.New("gohan: spool configuration is invalid")
	ErrSpoolQuota    = errors.New("gohan: spool byte quota exceeded")
	ErrSpoolDiskFull = errors.New("gohan: spool device is out of space")
)

const (
	DiagSpoolCorrupt  types.DiagnosticKind = "spool_corrupt"
	DiagSpoolRepaired types.DiagnosticKind = "spool_repaired"
)

type DestinationCursor struct {
	Name  string `json:"name"`
	Acked int64  `json:"acked"`
}

type DestinationHealth struct {
	Name    string            `json:"name"`
	Cursor  DestinationCursor `json:"cursor"`
	Pending int64             `json:"pending"`
	Lag     time.Duration     `json:"lag"`
	Retries int64             `json:"retries"`
	Parked  []types.RecordID  `json:"parked,omitempty"`
	Expired int64             `json:"expired"`
}

type CorruptionReport struct {
	RepairedTails int64 `json:"repaired_tails"`
	RepairedBytes int64 `json:"repaired_bytes"`
}

type SpoolHealth struct {
	PendingBytes     int64               `json:"pending_bytes"`
	AdmissionQueued  int64               `json:"admission_queued"`
	OldestPendingAge time.Duration       `json:"oldest_pending_age"`
	RejectedAppends  int64               `json:"rejected_appends"`
	Corruption       CorruptionReport    `json:"corruption"`
	Destinations     []DestinationHealth `json:"destinations"`
}

// destinationAdmits reports whether the destination accepts the record's
// signal. Legacy span and metric signals keep their admission; an eval
// record needs the destination to declare SignalEval. A recovered stream
// without a live destination keeps the legacy admission.
func destinationAdmits(dd *destDelivery, sig types.ExportSignalKind) bool {
	if sig == types.SignalSpan || sig == types.SignalMetric {
		return true
	}
	if dd == nil {
		return false
	}
	for _, ds := range dd.dest.Capabilities().Signals {
		if ds == sig {
			return true
		}
	}
	return false
}

// Append is the explicit durable append: it returns nil only after the
// record data and the segment creation and rotation metadata are synced.
func (s *Spool) Append(ctx context.Context, dest string, recs []types.ExportRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.walMu.Lock()
	defer s.walMu.Unlock()

	s.mu.Lock()
	if s.shutdown {
		s.mu.Unlock()
		return fmt.Errorf("gohan/telemetry: spool append: %w", types.ErrExportShutdown)
	}
	st, ok := s.dests[dest]
	if !ok {
		s.mu.Unlock()
		return fmt.Errorf("gohan/telemetry: spool append %q: %w", dest, types.ErrUnknownDestination)
	}
	dd := s.dds[dest]
	rule := activeErasureLocked(s)
	s.mu.Unlock()

	if rule != nil {
		kept := make([]types.ExportRecord, 0, len(recs))
		orig := make([]types.ExportRecord, 0, len(recs))
		for _, rec := range recs {
			if matchErasure(*rule, rec) {
				continue
			}
			kept = append(kept, rec)
			orig = append(orig, erasureIdentity(rec))
		}
		recs = kept
		if len(recs) == 0 {
			return nil
		}
		for i := range recs {
			if !destinationAdmits(dd, recs[i].Signal) {
				return fmt.Errorf("gohan/telemetry: record %s: %w: %s", recs[i].ID, types.ErrExportUnsupportedSignal, recs[i].Signal)
			}
			if err := validateRecord(&recs[i]); err != nil {
				return err
			}
			s.admitOne(ctx, &recs[i])
		}
		s.mu.Lock()
		if s.shutdown {
			s.mu.Unlock()
			return fmt.Errorf("gohan/telemetry: spool append: %w", types.ErrExportShutdown)
		}
		if _, ok := s.dests[dest]; !ok {
			s.mu.Unlock()
			return fmt.Errorf("gohan/telemetry: spool append %q: %w", dest, types.ErrUnknownDestination)
		}
		s.mu.Unlock()
		kept = kept[:0]
		for i := range recs {
			if !matchErasure(*rule, orig[i]) {
				kept = append(kept, recs[i])
			}
		}
		recs = kept
		if len(recs) == 0 {
			return nil
		}
	} else {
		for i := range recs {
			if !destinationAdmits(dd, recs[i].Signal) {
				return fmt.Errorf("gohan/telemetry: record %s: %w: %s", recs[i].ID, types.ErrExportUnsupportedSignal, recs[i].Signal)
			}
			if err := validateRecord(&recs[i]); err != nil {
				return err
			}
			s.admitOne(ctx, &recs[i])
		}
		s.mu.Lock()
		if s.shutdown {
			s.mu.Unlock()
			return fmt.Errorf("gohan/telemetry: spool append: %w", types.ErrExportShutdown)
		}
		if _, ok := s.dests[dest]; !ok {
			s.mu.Unlock()
			return fmt.Errorf("gohan/telemetry: spool append %q: %w", dest, types.ErrUnknownDestination)
		}
		s.mu.Unlock()
	}
	if _, err := s.writeRecords(ctx, st, recs); err != nil {
		s.mu.Lock()
		s.rejected++
		s.mu.Unlock()
		return err
	}
	return nil
}

// Admit is bounded queue acceptance: no sync promise, refused with
// ErrExportQueueFull past the admission depth. Only synced records replay.
func (s *Spool) Admit(ctx context.Context, dest string, recs []types.ExportRecord) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	s.walMu.Lock()
	defer s.walMu.Unlock()

	s.mu.Lock()
	if s.shutdown {
		s.mu.Unlock()
		return fmt.Errorf("gohan/telemetry: spool admit: %w", types.ErrExportShutdown)
	}
	if _, ok := s.dests[dest]; !ok {
		s.mu.Unlock()
		return fmt.Errorf("gohan/telemetry: spool admit %q: %w", dest, types.ErrUnknownDestination)
	}
	dd := s.dds[dest]
	rule := activeErasureLocked(s)
	s.mu.Unlock()
	if rule != nil {
		kept := make([]types.ExportRecord, 0, len(recs))
		for _, rec := range recs {
			if !matchErasure(*rule, rec) {
				kept = append(kept, rec)
			}
		}
		recs = kept
	}
	if len(recs) == 0 {
		return nil
	}
	kept := make([]admittedRec, 0, len(recs))
	for i := range recs {
		if !destinationAdmits(dd, recs[i].Signal) {
			return fmt.Errorf("gohan/telemetry: record %s: %w: %s", recs[i].ID, types.ErrExportUnsupportedSignal, recs[i].Signal)
		}
		if err := validateRecord(&recs[i]); err != nil {
			return err
		}
		orig := erasureIdentity(recs[i])
		s.admitOne(ctx, &recs[i])
		if hasPayload(recs[i]) {
			kept = append(kept, admittedRec{dest: dest, rec: recs[i], orig: orig})
		}
	}

	s.mu.Lock()
	if s.shutdown {
		s.mu.Unlock()
		return fmt.Errorf("gohan/telemetry: spool admit: %w", types.ErrExportShutdown)
	}
	if _, ok := s.dests[dest]; !ok {
		s.mu.Unlock()
		return fmt.Errorf("gohan/telemetry: spool admit %q: %w", dest, types.ErrUnknownDestination)
	}
	if rule != nil {
		filtered := kept[:0]
		for _, a := range kept {
			if !matchErasure(*rule, a.orig) {
				filtered = append(filtered, a)
			}
		}
		kept = filtered
	}
	if len(s.admitted)+len(kept) > s.sc.admission {
		s.rejected++
		s.mu.Unlock()
		return fmt.Errorf("gohan/telemetry: spool admit %q: %w", dest, types.ErrExportQueueFull)
	}
	s.admitted = append(s.admitted, kept...)
	s.mu.Unlock()
	return nil
}

// admitOne runs admission over rec and reports every content key it
// removed; redaction refusals are reported as they happen.
func (s *Spool) admitOne(ctx context.Context, rec *types.ExportRecord) {
	for _, key := range admitRecord(ctx, rec, s.sc.content, s.sc.redactor, s.sc.policy, s.sc.diag) {
		s.sc.diag.Report(ctx, types.ExportDiagnostic{Kind: types.DiagAdmissionRejected, Name: key})
	}
}

// writeRecords frames and persists recs into the destination stream. The
// caller holds walMu. The quota check runs before any byte is written, so
// a refusal leaves the stream unchanged; a failed write rolls the stream
// back to its group boundary. committed is the number of records made
// durable by earlier committed groups.
func (s *Spool) writeRecords(ctx context.Context, st *spoolStream, recs []types.ExportRecord) (committed int, err error) {
	if len(recs) == 0 {
		return 0, nil
	}
	bodies := make([][]byte, len(recs))
	var total int64
	for i, rec := range recs {
		body, merr := json.Marshal(rec)
		if merr != nil {
			return 0, fmt.Errorf("gohan/telemetry: spool %s: marshal record: %w", st.name, merr)
		}
		if len(body) > maxSpoolFrameBytes {
			return 0, fmt.Errorf("gohan/telemetry: spool %s: record %s: body size %d exceeds maximum %d", st.name, rec.ID, len(body), maxSpoolFrameBytes)
		}
		bodies[i] = body
		total += int64(spoolHeaderSize + len(body))
	}
	s.mu.Lock()
	pending := s.pending
	s.mu.Unlock()
	if pending+total > s.cfg.ByteQuota {
		return 0, fmt.Errorf("gohan/telemetry: spool append %q: %w", st.name, ErrSpoolQuota)
	}

	st.mu.Lock()
	boundary := st.size
	basePending := len(st.pending)
	st.mu.Unlock()
	var groupBytes int64
	groupRecs := 0
	commitGroup := func() error {
		if err := st.f.Sync(); err != nil {
			return diskFullErr(st.name, err)
		}
		if st.dirDirty {
			if err := s.fsyncDir(st.dir); err != nil {
				return diskFullErr(st.name, err)
			}
			st.dirDirty = false
		}
		s.mu.Lock()
		s.pending += groupBytes
		s.mu.Unlock()
		groupBytes = 0
		committed += groupRecs
		groupRecs = 0
		st.mu.Lock()
		basePending = len(st.pending)
		boundary = st.size
		st.mu.Unlock()
		return nil
	}
	for i, body := range bodies {
		framed := int64(spoolHeaderSize + len(body))
		if st.f != nil && st.size > 0 && st.size+framed > s.cfg.SegmentBytes {
			if cerr := commitGroup(); cerr != nil {
				return committed, st.rollback(boundary, basePending, cerr)
			}
			if rerr := st.roll(); rerr != nil {
				return committed, st.rollback(boundary, basePending, rerr)
			}
			// The new segment starts empty: a later rollback must never
			// truncate it toward the old segment's size.
			boundary = 0
		}
		if st.f == nil {
			if oerr := st.openSegment(); oerr != nil {
				return committed, st.rollback(boundary, basePending, oerr)
			}
			boundary = 0
		}
		if st.fault != nil {
			if ferr := st.fault(); ferr != nil {
				return committed, st.rollback(boundary, basePending, diskFullErr(st.name, ferr))
			}
		}
		s.mu.Lock()
		s.seq++
		seq := s.seq
		s.mu.Unlock()
		frame := spoolFrame(seq, body)
		if _, werr := st.f.Write(frame); werr != nil {
			return committed, st.rollback(boundary, basePending, diskFullErr(st.name, werr))
		}
		st.size += framed
		st.mu.Lock()
		st.pending = append(st.pending, spoolRec{seq: seq, rec: recs[i], bytes: framed, at: time.Now()})
		st.mu.Unlock()
		groupBytes += framed
		groupRecs++
	}
	if cerr := commitGroup(); cerr != nil {
		return committed, st.rollback(boundary, basePending, cerr)
	}
	return committed, nil
}

func diskFullErr(name string, err error) error {
	if errors.Is(err, syscall.ENOSPC) {
		return fmt.Errorf("gohan/telemetry: spool append %q: %w: %w", name, ErrSpoolDiskFull, err)
	}
	return err
}

func spoolFrame(seq uint64, body []byte) []byte {
	buf := make([]byte, spoolHeaderSize+len(body))
	binary.LittleEndian.PutUint32(buf[0:4], CurrentSpoolRecordVersion)
	binary.LittleEndian.PutUint64(buf[4:12], seq)
	binary.LittleEndian.PutUint32(buf[12:16], uint32(len(body)))
	binary.LittleEndian.PutUint32(buf[16:20], crc32.Checksum(body, crc32.MakeTable(crc32.Castagnoli)))
	copy(buf[spoolHeaderSize:], body)
	return buf
}

func (st *spoolStream) openSegment() error {
	path := filepath.Join(st.dir, fmt.Sprintf("seg-%08d", st.next))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL|syscall.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("open segment: %w", err)
	}
	st.f = f
	st.size = 0
	st.dirDirty = true
	return nil
}

func (st *spoolStream) roll() error {
	if err := st.f.Close(); err != nil {
		st.f = nil
		st.next++
		return fmt.Errorf("gohan/telemetry: spool %s: close segment before rotate: %w", st.name, err)
	}
	st.f = nil
	st.next++
	return st.openSegment()
}

// rollback undoes a failed append: the pending list is trimmed to the
// pre-call length and the current segment is truncated back to boundary,
// which is always inside the segment a rollback sees — boundary resets to
// the segment start after every roll. The caller returns the write error;
// the rollback error only overrides it if the undo itself failed.
func (st *spoolStream) rollback(boundary int64, pendingTo int, werr error) error {
	st.mu.Lock()
	if len(st.pending) > pendingTo {
		st.pending = st.pending[:pendingTo]
	}
	st.size = boundary
	st.mu.Unlock()
	if st.f == nil {
		return werr
	}
	if _, err := st.f.Seek(boundary, io.SeekStart); err != nil {
		return fmt.Errorf("gohan/telemetry: spool rollback: %v (write error: %w)", err, werr)
	}
	if err := st.f.Truncate(boundary); err != nil {
		return fmt.Errorf("gohan/telemetry: spool rollback: %v (write error: %w)", err, werr)
	}
	if err := st.f.Sync(); err != nil {
		return fmt.Errorf("gohan/telemetry: spool rollback: %v (write error: %w)", diskFullErr(st.name, err), werr)
	}
	return werr
}

// Health snapshots the spool locally; it never enqueues records.
func (s *Spool) Health() SpoolHealth {
	type healthRef struct {
		name string
		st   *spoolStream
		dd   *destDelivery
	}
	s.mu.Lock()
	h := SpoolHealth{
		PendingBytes:    s.pending,
		AdmissionQueued: int64(len(s.admitted)),
		RejectedAppends: s.rejected,
		Corruption:      s.corrupt,
		Destinations:    make([]DestinationHealth, 0, len(s.dests)),
	}
	refs := make([]healthRef, 0, len(s.dests))
	for _, name := range slices.Sorted(maps.Keys(s.dests)) {
		refs = append(refs, healthRef{name: name, st: s.dests[name], dd: s.dds[name]})
	}
	s.mu.Unlock()
	var oldest time.Time
	for _, ref := range refs {
		dh := DestinationHealth{Name: ref.name}
		if ref.dd != nil {
			ref.dd.mu.Lock()
			dh.Cursor = DestinationCursor{Name: ref.name, Acked: ref.dd.acked}
			dh.Retries = ref.dd.retries
			dh.Parked = sortedIDs(ref.dd.parked)
			dh.Expired = int64(len(ref.dd.expired))
			ref.dd.mu.Unlock()
		}
		if ref.st != nil {
			ref.st.mu.Lock()
			dh.Pending = int64(len(ref.st.pending))
			for _, r := range ref.st.pending {
				if oldest.IsZero() || r.at.Before(oldest) {
					oldest = r.at
				}
				if age := time.Since(r.at); age > dh.Lag {
					dh.Lag = age
				}
			}
			ref.st.mu.Unlock()
		}
		h.Destinations = append(h.Destinations, dh)
	}
	if !oldest.IsZero() {
		h.OldestPendingAge = time.Since(oldest)
	}
	return h
}

// recoverStream replays the destination's segment files, verifies every
// record, repairs an incomplete final record and fails open on any
// interior corruption. Pending records are the sequence range above the
// durable cursor.
func (s *Spool) recoverStream(name string) (*spoolStream, int64, error) {
	dir := filepath.Join(s.dir, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, 0, fmt.Errorf("open stream dir: %w", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, 0, fmt.Errorf("open stream dir: %w", err)
	}
	acked, _ := loadCursor(dir)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, 0, fmt.Errorf("read stream dir: %w", err)
	}
	var segs []string
	var tmps []string
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		switch {
		case strings.HasPrefix(e.Name(), "seg-"):
			segs = append(segs, e.Name())
		case strings.HasPrefix(e.Name(), "tmpseg-"):
			tmps = append(tmps, e.Name())
		}
	}
	sort.Strings(segs)
	sort.Strings(tmps)
	next := 0
	for _, seg := range segs {
		n, perr := strconv.Atoi(strings.TrimPrefix(seg, "seg-"))
		if perr == nil && n >= next {
			next = n + 1
		}
	}
	st := &spoolStream{name: name, dir: dir, next: next}
	var recs []spoolRec
	for i, seg := range segs {
		path := filepath.Join(dir, seg)
		if err := os.Chmod(path, 0o600); err != nil {
			return nil, 0, fmt.Errorf("open segment: %w", err)
		}
		at, serr := os.Stat(path)
		if serr != nil {
			return nil, 0, fmt.Errorf("stat segment: %w", serr)
		}
		_, maxSeq, repaired, segRecs, err := scanSegment(path, i == len(segs)-1)
		if repaired > 0 {
			s.corrupt.RepairedTails++
			s.corrupt.RepairedBytes += repaired
			s.sc.diag.Report(context.Background(), types.ExportDiagnostic{Kind: DiagSpoolRepaired, Name: name, Dropped: repaired})
		}
		if err != nil {
			return nil, 0, err
		}
		for _, r := range segRecs {
			r.at = at.ModTime()
			recs = append(recs, r)
		}
		if maxSeq > s.seq {
			s.seq = maxSeq
		}
	}
	// tmpseg files are crashed-compaction leftovers. A torn-tail or clean
	// tmpseg next to surviving seg files is redundant: compaction writes
	// temp segments before unlinking the originals, so the originals hold
	// every record the temp file does. Their records are recovered above;
	// retiring the files keeps them from shadowing later compaction
	// output. Without seg files the tmpsegs are the only copy and stay.
	for i, tmp := range tmps {
		path := filepath.Join(dir, tmp)
		if err := os.Chmod(path, 0o600); err != nil {
			return nil, 0, fmt.Errorf("open segment: %w", err)
		}
		at, serr := os.Stat(path)
		if serr != nil {
			return nil, 0, fmt.Errorf("stat segment: %w", serr)
		}
		_, maxSeq, repaired, segRecs, err := scanSegment(path, i == len(tmps)-1)
		if repaired > 0 {
			s.corrupt.RepairedTails++
			s.corrupt.RepairedBytes += repaired
			s.sc.diag.Report(context.Background(), types.ExportDiagnostic{Kind: DiagSpoolRepaired, Name: name, Dropped: repaired})
		}
		if err != nil {
			return nil, 0, err
		}
		for _, r := range segRecs {
			r.at = at.ModTime()
			recs = append(recs, r)
		}
		if maxSeq > s.seq {
			s.seq = maxSeq
		}
		if len(segs) > 0 {
			if err := os.Remove(path); err != nil {
				return nil, 0, fmt.Errorf("retire compacted temp segment: %w", err)
			}
		}
	}
	slices.SortFunc(recs, func(a, b spoolRec) int { return cmp.Compare(a.seq, b.seq) })
	recs = slices.CompactFunc(recs, func(a, b spoolRec) bool { return a.seq == b.seq })
	var bytes int64
	for _, r := range recs {
		if int64(r.seq) > acked {
			st.pending = append(st.pending, r)
			bytes += r.bytes
		}
	}
	s.pending += bytes
	return st, acked, nil
}

// scanSegment verifies one segment file. A truncated final record is
// repaired in place and its lost byte count returned; any interior
// checksum, framing or version failure fails the open with a
// *CorruptionError and is never skipped.
func scanSegment(path string, final bool) (bytes int64, maxSeq uint64, repaired int64, recs []spoolRec, err error) {
	f, err := os.OpenFile(path, os.O_RDWR|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return 0, 0, 0, nil, fmt.Errorf("open segment: %w", err)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return 0, 0, 0, nil, fmt.Errorf("stat segment: %w", err)
	}
	size := info.Size()
	table := crc32.MakeTable(crc32.Castagnoli)
	offset := int64(0)
	for {
		if offset == size {
			return offset, maxSeq, 0, recs, nil
		}
		header := make([]byte, spoolHeaderSize)
		n, rerr := f.ReadAt(header, offset)
		if n < spoolHeaderSize {
			if final {
				lost, terr := repairTail(f, offset, size)
				return offset, maxSeq, lost, recs, terr
			}
			return 0, 0, 0, nil, corruptErr(CorruptionFraming, path, offset, rerr)
		}
		if rerr != nil {
			return 0, 0, 0, nil, rerr
		}
		version := binary.LittleEndian.Uint32(header[0:4])
		seq := binary.LittleEndian.Uint64(header[4:12])
		bodyLen := int64(binary.LittleEndian.Uint32(header[12:16]))
		crc := binary.LittleEndian.Uint32(header[16:20])
		if version != CurrentSpoolRecordVersion {
			return 0, 0, 0, nil, corruptErr(CorruptionVersion, path, offset, fmt.Errorf("envelope version %d, want %d", version, CurrentSpoolRecordVersion))
		}
		remaining := size - offset - spoolHeaderSize
		if bodyLen > maxSpoolFrameBytes || bodyLen > remaining {
			if final {
				lost, terr := repairTail(f, offset, size)
				return offset, maxSeq, lost, recs, terr
			}
			return 0, 0, 0, nil, corruptErr(CorruptionFraming, path, offset, fmt.Errorf("body length %d exceeds segment size", bodyLen))
		}
		body := make([]byte, bodyLen)
		n, rerr = f.ReadAt(body, offset+spoolHeaderSize)
		if int64(n) < bodyLen {
			if final {
				lost, terr := repairTail(f, offset, size)
				return offset, maxSeq, lost, recs, terr
			}
			return 0, 0, 0, nil, corruptErr(CorruptionFraming, path, offset, fmt.Errorf("body length %d exceeds segment size", bodyLen))
		}
		if rerr != nil {
			return 0, 0, 0, nil, rerr
		}
		if crc32.Checksum(body, table) != crc {
			return 0, 0, 0, nil, corruptErr(CorruptionChecksum, path, offset, fmt.Errorf("crc %08x mismatch", crc))
		}
		var rec types.ExportRecord
		if uerr := json.Unmarshal(body, &rec); uerr != nil {
			return 0, 0, 0, nil, corruptErr(CorruptionFraming, path, offset, fmt.Errorf("decode body: %w", uerr))
		}
		if rec.SchemaVersion != types.CurrentExportSchemaVersion {
			return 0, 0, 0, nil, corruptErr(CorruptionVersion, path, offset, fmt.Errorf("schema version %d, want %d", rec.SchemaVersion, types.CurrentExportSchemaVersion))
		}
		if seq > maxSeq {
			maxSeq = seq
		}
		recs = append(recs, spoolRec{seq: seq, rec: rec, bytes: spoolHeaderSize + bodyLen})
		offset += spoolHeaderSize + bodyLen
	}
}

func repairTail(f *os.File, offset, size int64) (int64, error) {
	lost := size - offset
	if err := f.Truncate(offset); err != nil {
		return 0, fmt.Errorf("repair tail: %w", err)
	}
	if err := f.Sync(); err != nil {
		return 0, fmt.Errorf("repair tail: %w", err)
	}
	return lost, nil
}

func corruptErr(kind CorruptionKind, path string, offset int64, err error) error {
	return &CorruptionError{Kind: kind, Path: path, Offset: offset, Err: err}
}

func syncDir(path string) error {
	d, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open stream dir: %w", err)
	}
	defer func() { _ = d.Close() }()
	if err := syscall.Fsync(int(d.Fd())); err != nil {
		return fmt.Errorf("sync stream dir: %w", err)
	}
	return nil
}
