package gohan

import (
	"context"
	"errors"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/stores"
)

type failingLeaseRuns struct {
	*stores.MemoryRuns
	calls   int
	got     []stores.Lease
	returns []stores.Lease
}

func (f *failingLeaseRuns) Heartbeat(ctx context.Context, l stores.Lease) (stores.Lease, error) {
	f.calls++
	f.got = append(f.got, l)
	if f.calls <= 3 {
		return stores.Lease{}, errors.New("lease store down")
	}
	next, err := f.MemoryRuns.Heartbeat(ctx, l)
	f.returns = append(f.returns, next)
	return next, err
}

type slogRecordSink struct {
	records []slog.Record
}

func (s *slogRecordSink) Enabled(context.Context, slog.Level) bool { return true }

func (s *slogRecordSink) Handle(_ context.Context, r slog.Record) error {
	s.records = append(s.records, r.Clone())
	return nil
}

func (s *slogRecordSink) WithAttrs([]slog.Attr) slog.Handler { return s }

func (s *slogRecordSink) WithGroup(string) slog.Handler { return s }

func TestSubflowHeartbeatFailure(t *testing.T) {
	t.Run("subflows.heartbeat-failure-recorded", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx := context.Background()
			runs := stores.NewMemoryRuns()
			// The witness forces three renewals to fail; a LeaseTTL start
			// expires inside that window, so the row starts with a TTL
			// wide enough for the later successful renewals to land.
			lease, err := runs.Start(ctx, stores.Run{SessionID: "s1", RunID: "run-1", Flow: "parent"}, 12*stores.HeartbeatEvery)
			if err != nil {
				t.Fatalf("start run: %v", err)
			}
			cell := newLeaseCell(lease)
			hb := &failingLeaseRuns{MemoryRuns: runs}
			tel := &subflowTaintTelemetry{}
			logs := &slogRecordSink{}
			prev := slog.Default()
			slog.SetDefault(slog.New(logs))
			t.Cleanup(func() { slog.SetDefault(prev) })

			stop := startLeaseHeartbeat(ctx, hb, tel, lease, "s1", cell)
			time.Sleep(5 * stores.HeartbeatEvery)
			synctest.Wait()
			stop()

			if hb.calls != 5 {
				t.Fatalf("heartbeat calls %d, want 5", hb.calls)
			}
			var dropped int64
			for _, m := range tel.metrics {
				if m.name != "gohan.writes.dropped" {
					continue
				}
				dropped += m.value
				var op string
				for _, a := range m.attrs {
					if a.Key == "op" {
						op, _ = a.Value.(string)
					}
				}
				if op != "subflow lease heartbeat" {
					t.Errorf("dropped write op %q: want subflow lease heartbeat", op)
				}
			}
			if dropped != 3 {
				t.Errorf("dropped writes %d, want 3", dropped)
			}
			warns := 0
			for _, r := range logs.records {
				var runID, session string
				r.Attrs(func(a slog.Attr) bool {
					switch a.Key {
					case "run":
						runID = a.Value.String()
					case "session":
						session = a.Value.String()
					}
					return true
				})
				if runID == "run-1" && session == "s1" {
					warns++
				}
			}
			if warns != 3 {
				t.Errorf("log records naming run run-1 in session s1: %d, want 3", warns)
			}
			for i := range 4 {
				if hb.got[i] != lease {
					t.Errorf("heartbeat call %d used lease %+v, want the original", i+1, hb.got[i])
				}
			}
			if got := cell.get(); got != hb.returns[len(hb.returns)-1] {
				t.Errorf("cell lease %+v, want the latest renewal %+v", got, hb.returns[len(hb.returns)-1])
			}
			if hb.got[4] != hb.returns[0] {
				t.Errorf("heartbeat call 5 used lease %+v, want call 4's renewal %+v", hb.got[4], hb.returns[0])
			}
		})
	})
}
