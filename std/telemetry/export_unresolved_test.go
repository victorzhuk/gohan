package telemetry_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/victorzhuk/gohan/core/types"
	telemetry "github.com/victorzhuk/gohan/std/telemetry"
)

type inflightExportDest struct {
	name    string
	once    sync.Once
	entered chan struct{}
	release chan struct{}
}

func newInflightExportDest(name string) *inflightExportDest {
	return &inflightExportDest{
		name:    name,
		entered: make(chan struct{}),
		release: make(chan struct{}),
	}
}

func (d *inflightExportDest) Name() string { return d.name }

func (d *inflightExportDest) Capabilities() types.DestinationCapabilities {
	return types.DestinationCapabilities{
		Signals:     []types.ExportSignalKind{types.SignalSpan, types.SignalMetric, types.SignalEval},
		Replay:      types.ReplayDedupByID,
		Temporality: types.TemporalityCumulative,
	}
}

func (d *inflightExportDest) Export(_ context.Context, recs []types.ExportRecord) ([]types.RecordOutcome, error) {
	d.once.Do(func() { close(d.entered) })
	<-d.release
	out := make([]types.RecordOutcome, 0, len(recs))
	for _, rec := range recs {
		out = append(out, types.RecordOutcome{ID: rec.ID, Status: types.OutcomeAccepted})
	}
	return out, nil
}

type payloadDest struct {
	name string

	mu  sync.Mutex
	got []types.ExportRecord
}

func newPayloadDest(name string) *payloadDest {
	return &payloadDest{name: name}
}

func (d *payloadDest) Name() string { return d.name }

func (d *payloadDest) Capabilities() types.DestinationCapabilities {
	return types.DestinationCapabilities{
		Signals:     []types.ExportSignalKind{types.SignalSpan, types.SignalMetric, types.SignalEval},
		Replay:      types.ReplayDedupByID,
		Temporality: types.TemporalityCumulative,
	}
}

func (d *payloadDest) Export(_ context.Context, recs []types.ExportRecord) ([]types.RecordOutcome, error) {
	d.mu.Lock()
	d.got = append(d.got, recs...)
	d.mu.Unlock()
	out := make([]types.RecordOutcome, 0, len(recs))
	for _, rec := range recs {
		out = append(out, types.RecordOutcome{ID: rec.ID, Status: types.OutcomeAccepted})
	}
	return out, nil
}

func (d *payloadDest) records() []types.ExportRecord {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]types.ExportRecord(nil), d.got...)
}

type tokenRedactor struct{}

func (tokenRedactor) Redact(_ context.Context, blocks []types.Block, _ types.RedactionPolicy) ([]types.Block, types.RedactionMap, error) {
	out := make([]types.Block, len(blocks))
	for i, block := range blocks {
		if text, ok := block.(types.Text); ok {
			out[i] = types.Text{Text: strings.ReplaceAll(text.Text, "secret-eval-reason", "[redacted]")}
			continue
		}
		out[i] = block
	}
	return out, types.RedactionMap{}, nil
}

func (tokenRedactor) Rehydrate(_ context.Context, blocks []types.Block, _ types.RedactionMap) ([]types.Block, error) {
	return blocks, nil
}

func exportSpan(id string) types.ExportRecord {
	return types.ExportRecord{
		SchemaVersion: types.CurrentExportSchemaVersion,
		ID:            types.RecordID(id),
		Resource:      types.ResourceIdentity{Name: "gohan"},
		Signal:        types.SignalSpan,
		Span:          &types.SpanRecord{Name: "chat", Outcome: types.SpanOK},
	}
}

func TestExportUnresolved(t *testing.T) {
	t.Run("telemetry.export-unresolved-includes-inflight", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx := context.Background()
			dest := newInflightExportDest("blocked")
			p, err := telemetry.NewPipeline([]types.ExportDestination{dest})
			if err != nil {
				t.Fatalf("NewPipeline: %v", err)
			}
			var releaseOnce sync.Once
			release := func() { releaseOnce.Do(func() { close(dest.release) }) }
			t.Cleanup(func() {
				release()
				_, _ = p.Shutdown(context.Background())
			})

			ids := []string{"i1", "i2", "i3"}
			for _, id := range ids {
				if err := p.Ingest(ctx, dest.name, []types.ExportRecord{exportSpan(id)}); err != nil {
					t.Fatalf("Ingest %s: %v", id, err)
				}
			}

			cancelCtx, cancel := context.WithCancel(ctx)
			type shutdownResult struct {
				work types.UnresolvedWork
				err  error
			}
			done := make(chan shutdownResult, 1)
			go func() {
				work, err := p.Shutdown(cancelCtx)
				done <- shutdownResult{work: work, err: err}
			}()

			<-dest.entered
			cancel()
			synctest.Wait()
			time.Sleep(time.Second)
			synctest.Wait()
			release()

			res := <-done
			if res.work.Records != int64(len(ids)) || res.work.ByDestination[dest.name] != int64(len(ids)) {
				t.Fatalf("unresolved after grace expiry = %+v, want %d at %s", res.work, len(ids), dest.name)
			}
			if !errors.Is(res.err, context.Canceled) {
				t.Fatalf("Shutdown err = %v, want context.Canceled", res.err)
			}
		})
	})

	t.Run("telemetry.eval-reason-redacted-before-export", func(t *testing.T) {
		ctx := t.Context()
		dest := newPayloadDest("evals")
		p, err := telemetry.NewPipeline([]types.ExportDestination{dest},
			telemetry.WithExportSignals(types.SignalEval),
			telemetry.WithRedactor(tokenRedactor{}, types.RedactionPolicy{}),
		)
		if err != nil {
			t.Fatalf("NewPipeline: %v", err)
		}

		results := []types.EvalDimensionResult{{
			Dimension: types.EvalQuality,
			Status:    types.EvalScored,
			Score:     1,
			Reason:    "model leaked secret-eval-reason here",
		}}
		now := time.Now().UTC()
		rec := types.ExportRecord{
			SchemaVersion: types.CurrentExportSchemaVersion,
			ID:            "eval-rec-1",
			Resource:      types.ResourceIdentity{Name: "gohan"},
			Signal:        types.SignalEval,
			Eval: &types.EvalRecord{
				EvaluationID: "eval-1",
				RunID:        "run-1",
				Results:      results,
				StartedAt:    now,
				CompletedAt:  now,
			},
		}
		if err := p.Ingest(ctx, dest.name, []types.ExportRecord{rec}); err != nil {
			t.Fatalf("Ingest: %v", err)
		}
		if _, err := p.Flush(ctx); err != nil {
			t.Fatalf("Flush: %v", err)
		}
		if _, err := p.Shutdown(ctx); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}

		got := dest.records()
		if len(got) != 1 {
			t.Fatalf("exporter received %d records, want 1", len(got))
		}
		if got[0].Eval == nil || len(got[0].Eval.Results) != 1 {
			t.Fatalf("exporter record eval payload = %+v, want one result", got[0].Eval)
		}
		reason := got[0].Eval.Results[0].Reason
		if reason != "model leaked [redacted] here" {
			t.Fatalf("exporter reason = %q, want redacted text", reason)
		}
		if strings.Contains(reason, "secret-eval-reason") {
			t.Fatalf("exporter reason %q contains the original secret", reason)
		}
		if results[0].Reason != "model leaked secret-eval-reason here" {
			t.Fatalf("caller results slice was mutated to %q", results[0].Reason)
		}
	})
}
