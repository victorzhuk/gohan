package redis

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

type scriptFakeClient struct {
	goredis.UniversalClient
	reply    any
	evalKeys [][]string
	evalArgs [][]any
}

func (c *scriptFakeClient) Eval(_ context.Context, _ string, keys []string, args ...any) *goredis.Cmd {
	c.evalKeys = append(c.evalKeys, append([]string(nil), keys...))
	c.evalArgs = append(c.evalArgs, append([]any(nil), args...))
	return goredis.NewCmdResult(c.reply, nil)
}

type readFakeClient struct {
	goredis.UniversalClient
	first   []any
	entries []goredis.XMessage
	starts  []string
}

func (c *readFakeClient) Eval(_ context.Context, _ string, _ []string, _ ...any) *goredis.Cmd {
	return goredis.NewCmdResult(c.first, nil)
}

func (c *readFakeClient) XRangeN(_ context.Context, _, start, _ string, _ int64) *goredis.XMessageSliceCmd {
	c.starts = append(c.starts, start)
	return goredis.NewXMessageSliceCmdResult(c.entries, nil)
}

func TestTimePartsKeepsSubMillisecondPrecision(t *testing.T) {
	base := time.Date(2026, 3, 1, 12, 0, 0, 500_000, time.UTC)
	event := timePartsOf(base)
	cutoff := timePartsOf(base.Add(200 * time.Microsecond))
	if event.ms != cutoff.ms || event.ns != 500_000 || cutoff.ns != 700_000 {
		t.Fatalf("time parts = %+v and %+v, want shared millisecond with nanosecond remainders", event, cutoff)
	}
	before := event.ms < cutoff.ms || (event.ms == cutoff.ms && event.ns < cutoff.ns)
	if !before {
		t.Fatal("event instant must compare strictly before a later sub-millisecond cutoff")
	}
}

func TestReadNegativeCursorStartsAtStreamHead(t *testing.T) {
	client := &readFakeClient{first: []any{int64(-1), int64(0)}}
	log := NewEventLog(client)
	for _, err := range log.Read(t.Context(), "run-1", -5) {
		t.Fatalf("Read(-5) error = %v, want none", err)
	}
	if !slices.Equal(client.starts, []string{"-"}) {
		t.Fatalf("read cursors = %v, want [-]", client.starts)
	}
}

func TestReadDetectsInteriorGap(t *testing.T) {
	client := &readFakeClient{
		first:   []any{int64(1), int64(3)},
		entries: []goredis.XMessage{{ID: "3-0"}},
	}
	log := NewEventLog(client)
	var errs []error
	for _, err := range log.Read(t.Context(), "run-1", 0) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	if len(errs) != 1 || !errors.Is(errs[0], stores.ErrStaleCursor) {
		t.Fatalf("Read errors = %v, want one stores.ErrStaleCursor", errs)
	}
}

func TestExpireRunsPassesFullPrecisionCutoff(t *testing.T) {
	client := &scriptFakeClient{reply: int64(2)}
	log := NewEventLog(client)
	cutoff := time.Date(2026, 3, 1, 12, 0, 0, 700_000, time.UTC)
	n, err := log.ExpireRuns(t.Context(), []string{"run-a", "run-b"}, cutoff)
	if err != nil || n != 4 {
		t.Fatalf("ExpireRuns = (%d, %v), want (4, nil)", n, err)
	}
	if len(client.evalKeys) != 2 || len(client.evalArgs) != 2 {
		t.Fatalf("script calls = %d, want one per run", len(client.evalKeys))
	}
	if got := client.evalKeys[0]; len(got) != 2 || !strings.Contains(got[0], eventHashTag) || !strings.Contains(got[1], eventHashTag) {
		t.Fatalf("expire keys = %v, want stream and index under the event hash tag", got)
	}
	args := client.evalArgs[0]
	if args[0] != "run-a" || args[1] != strconv.FormatInt(cutoff.UnixMilli(), 10) || args[2] != "700000" {
		t.Fatalf("expire args = %v, want full-precision cutoff", args)
	}
}

func TestEraseRunsRemovesRunStateTogether(t *testing.T) {
	client := &scriptFakeClient{reply: int64(3)}
	log := NewEventLog(client)
	n, err := log.EraseRuns(t.Context(), []string{"run-a"})
	if err != nil || n != 3 {
		t.Fatalf("EraseRuns = (%d, %v), want (3, nil)", n, err)
	}
	keys := client.evalKeys[0]
	if len(keys) != 4 {
		t.Fatalf("erase keys = %v, want stream, seq, pubs and index", keys)
	}
	for _, key := range keys {
		if !strings.Contains(key, eventHashTag) {
			t.Fatalf("erase key %q lacks the event hash tag", key)
		}
	}
}

func TestEventRecordKindRoundTrip(t *testing.T) {
	now := time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
	events := []types.Event{
		types.TextDelta{Turn: 1, MessageID: "m1", Delta: "he"},
		types.ToolFinished{
			Turn: 2,
			Result: types.ToolResult{
				ID:      "t1",
				Content: []types.Block{types.Text{Text: "out"}},
				Outcome: types.Succeeded,
			},
			Replayed: true,
		},
		types.Compacted{FromVersion: 3, ToVersion: 7, TokensBefore: 900, TokensAfter: 120, Policy: "auto", PublicationID: "pub-1"},
		types.Done{},
	}
	for _, payload := range events {
		kind, err := eventKind(payload)
		if err != nil {
			t.Fatalf("eventKind(%T): %v", payload, err)
		}
		raw, err := encodeEventRecord(stores.Event{Payload: payload, Meta: types.EventMeta{Seq: 4, Time: now, SessionID: "s1"}})
		if err != nil {
			t.Fatalf("encodeEventRecord(%T): %v", payload, err)
		}
		got, err := decodeEventRecord(context.Background(), stores.NewSchemaRegistry(), raw)
		if err != nil {
			t.Fatalf("decodeEventRecord(%T): %v", payload, err)
		}
		if kind, _ := eventKind(got.Payload); kind == "" {
			t.Fatalf("decoded %T has no kind", got.Payload)
		}
		want, err := encodeEventRecord(got)
		if err != nil {
			t.Fatalf("re-encode %T: %v", payload, err)
		}
		if !bytes.Equal(raw, want) {
			t.Fatalf("%s record changed through a decode and re-encode cycle", kind)
		}
		if got.Meta != (types.EventMeta{Seq: 4, Time: now, SessionID: "s1"}) {
			t.Fatalf("%s meta did not survive the cycle: %+v", kind, got.Meta)
		}
	}
}

func TestToolFinishedWireProjection(t *testing.T) {
	e := stores.Event{
		Payload: types.ToolFinished{
			Turn: 1,
			Result: types.ToolResult{
				ID: "t1",
				Content: []types.Block{
					types.Text{Text: "keep"},
					types.Raw{Provider: "p", Value: func() {}},
				},
			},
		},
	}
	raw, err := encodeEventRecord(e)
	if err != nil {
		t.Fatalf("encodeEventRecord: %v", err)
	}
	got, err := decodeEventRecord(context.Background(), stores.NewSchemaRegistry(), raw)
	if err != nil {
		t.Fatalf("decodeEventRecord: %v", err)
	}
	fin, ok := got.Payload.(types.ToolFinished)
	if !ok {
		t.Fatalf("payload %#v, want types.ToolFinished", got.Payload)
	}
	if len(fin.Result.Content) != 1 {
		t.Fatalf("wire projection kept %d blocks, want the one representable block", len(fin.Result.Content))
	}
}

func TestCompactionSemanticProjection(t *testing.T) {
	e := stores.Event{
		Payload: types.Compacted{FromVersion: 2, PublicationID: "pub"},
		Meta: types.EventMeta{
			SessionID: "s1", RunID: "wrong", RootRunID: "r0", ParentRunID: "r1",
			Depth: 2, Flow: "main", Seq: 9, Time: time.Now(),
		},
	}
	got := compactionEventSemantic(e, "run-7")
	if got.Meta.RunID != "run-7" {
		t.Fatalf("semantic RunID = %q, want the forced partition", got.Meta.RunID)
	}
	if got.Meta.Seq != 0 || !got.Meta.Time.IsZero() {
		t.Fatalf("semantic meta keeps sink-owned fields: %+v", got.Meta)
	}
	want := types.EventMeta{SessionID: "s1", RunID: "run-7", RootRunID: "r0", ParentRunID: "r1", Depth: 2, Flow: "main"}
	if got.Meta != want {
		t.Fatalf("semantic meta = %+v, want %+v", got.Meta, want)
	}
}

func TestCompactionFingerprintDeterminism(t *testing.T) {
	e := stores.Event{
		Payload: types.Compacted{FromVersion: 2, ToVersion: 5, PublicationID: "pub"},
		Meta:    types.EventMeta{SessionID: "s1", RunID: "ignored", Depth: 1, Seq: 3, Time: time.Now()},
	}
	semantic := compactionEventSemantic(e, "run-1")
	a, err := compactionEventFingerprint(semantic)
	if err != nil {
		t.Fatalf("compactionEventFingerprint: %v", err)
	}
	b, err := compactionEventFingerprint(compactionEventSemantic(e, "run-1"))
	if err != nil {
		t.Fatalf("compactionEventFingerprint: %v", err)
	}
	if !bytes.Equal(a, b) {
		t.Fatalf("fingerprint is not deterministic for the same identity: %x != %x", a, b)
	}
	other, err := compactionEventFingerprint(compactionEventSemantic(e, "other"))
	if err != nil {
		t.Fatalf("compactionEventFingerprint: %v", err)
	}
	if bytes.Equal(a, other) {
		t.Fatalf("fingerprint ignored the run partition: %x == %x", a, other)
	}
	changed := semantic
	changed.Payload = types.Compacted{FromVersion: 2, ToVersion: 6, PublicationID: "pub"}
	c, err := compactionEventFingerprint(changed)
	if err != nil {
		t.Fatalf("compactionEventFingerprint: %v", err)
	}
	if bytes.Equal(a, c) {
		t.Fatalf("fingerprint ignored a payload change")
	}
}
