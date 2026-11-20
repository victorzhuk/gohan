package stores

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

type upcastMetricSink struct {
	counts map[string]int64
}

func (s *upcastMetricSink) Count(_ context.Context, name string, n int64, _ ...types.Attr) {
	s.counts[name] += n
}

func (s *upcastMetricSink) StartSpan(ctx context.Context, _ string, _ ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}

func (s *upcastMetricSink) Record(context.Context, string, float64, ...types.Attr) {}

func TestUpcastMetricAfterDecode(t *testing.T) {
	reg := NewSchemaRegistryFor(2)
	if err := reg.Declare("Message", 1); err != nil {
		t.Fatalf("Declare: %v", err)
	}
	if err := reg.Register("Message", 1, func(raw []byte) ([]byte, error) { return raw, nil }); err != nil {
		t.Fatalf("Register: %v", err)
	}

	t.Run("failed final decode does not count", func(t *testing.T) {
		sink := &upcastMetricSink{counts: map[string]int64{}}
		ctx := types.WithTelemetry(context.Background(), sink)
		_, err := DecodeRecord[struct{ Name int }](ctx, reg, RecordEnvelope{
			Shape: "Message", SchemaVersion: 1, Payload: json.RawMessage(`"notanobject"`),
		})
		if err == nil {
			t.Fatal("decode of a malformed payload must fail")
		}
		if sink.counts["gohan.schema.upcast"] != 0 {
			t.Fatalf("upcast metric counted %d times for a failed decode, want 0", sink.counts["gohan.schema.upcast"])
		}
	})

	t.Run("successful upcast counts once", func(t *testing.T) {
		sink := &upcastMetricSink{counts: map[string]int64{}}
		ctx := types.WithTelemetry(context.Background(), sink)
		if _, err := DecodeRecord[struct{ Name int }](ctx, reg, RecordEnvelope{
			Shape: "Message", SchemaVersion: 1, Payload: json.RawMessage(`{"Name":7}`),
		}); err != nil {
			t.Fatalf("DecodeRecord: %v", err)
		}
		if sink.counts["gohan.schema.upcast"] != 1 {
			t.Fatalf("upcast metric counted %d times, want 1", sink.counts["gohan.schema.upcast"])
		}
	})
}
