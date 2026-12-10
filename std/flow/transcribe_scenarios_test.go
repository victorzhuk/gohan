package flow_test

import (
	"context"
	"testing"
	"time"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std"
)

const (
	transcribeServedVersion = "gpt-transcribe"
	transcribeKeyID         = "key-transcribe-1"
)

func transcribeScenarioProfile() types.ModelProfile {
	return types.ModelProfile{
		Name:     "transcribe-small",
		Version:  "gpt-transcribe-v2",
		Endpoint: "https://api.provider.test/v1",
		Caps:     types.Caps{Speech: types.SpeechCaps{MaxAudioBytes: 25 << 20}},
		Pricing:  types.Pricing{AudioSecond: 0.000075},
	}
}

func transcribeChain(p types.ModelProfile, tr types.Transcriber) std.TranscribeFunc {
	return std.TranscribeTelemetry(p)(std.TranscribeCost(p)(tr.Transcribe))
}

func transcribeRequest() types.TranscribeRequest {
	return types.TranscribeRequest{
		Audio:    types.Audio{MIME: "audio/mp3", Data: []byte("audio-bytes")},
		Language: "en",
		Prompt:   "glossary",
	}
}

// transcribedMinute scripts one provider response for twelve billed
// seconds of audio.
func transcribedMinute() types.Transcript {
	return types.Transcript{
		Text:     "hello there",
		Language: "en",
		Duration: 12 * time.Second,
		Usage:    types.SpeechUsage{AudioSeconds: 12, KeyID: transcribeKeyID, ModelVersion: transcribeServedVersion},
	}
}

// transcribeStub answers every call with its scripted result.
type transcribeStub struct {
	profile types.ModelProfile
	resp    types.Transcript
	err     error
	calls   int
}

func (s *transcribeStub) Profile() types.ModelProfile { return s.profile }

func (s *transcribeStub) Transcribe(_ context.Context, _ types.TranscribeRequest) (types.Transcript, error) {
	s.calls++
	return s.resp, s.err
}

func TestTranscribeScenarios(t *testing.T) {
	p := transcribeScenarioProfile()
	wantCost := 12 * p.Pricing.AudioSecond

	t.Run("model.transcribe-span-usage", func(t *testing.T) {
		rec := &embedSpanRecorder{}
		tr := &transcribeStub{profile: p, resp: transcribedMinute()}
		ctx := types.WithTelemetry(embedTestCtx(t), rec)
		resp, err := transcribeChain(p, tr)(ctx, transcribeRequest())
		if err != nil {
			t.Fatalf("transcribe: %v", err)
		}
		if resp.Text != "hello there" || resp.Language != "en" || resp.Duration != 12*time.Second {
			t.Fatalf("transcript = %+v, want the stubbed twelve-second text", resp)
		}
		if tr.calls != 1 {
			t.Fatalf("transcriber calls = %d, want one", tr.calls)
		}
		spans := rec.spansNamed(gohan.SpanTranscribe)
		if len(spans) != 1 {
			t.Fatalf("transcribe spans = %d, want exactly one per wrapped call", len(spans))
		}
		sp := spans[0]
		if v, ok := embedAttrString(sp.start, types.KeyModelProfile); !ok || v != p.Name {
			t.Fatalf("start profile attr = %q (ok %v), want %q", v, ok, p.Name)
		}
		if sp.ends != 1 {
			t.Fatalf("span ends = %d, want exactly one", sp.ends)
		}
		if v, ok := embedAttrString(sp.end, types.KeyModelEndpoint); !ok || v != p.Endpoint {
			t.Fatalf("end endpoint attr = %q (ok %v), want %q", v, ok, p.Endpoint)
		}
		if v, ok := embedAttrString(sp.end, types.KeyModelVersion); !ok || v != transcribeServedVersion {
			t.Fatalf("end version attr = %q (ok %v), want the served model %q", v, ok, transcribeServedVersion)
		}
		if v, ok := embedAttrString(sp.end, types.KeyModelKeyID); !ok || v != transcribeKeyID {
			t.Fatalf("end key-id attr = %q (ok %v), want %q", v, ok, transcribeKeyID)
		}
		if v, ok := embedAttrFloat(sp.end, types.KeyUsageAudioSeconds); !ok || !costClose(v, 12) {
			t.Fatalf("end audio seconds = %v (ok %v), want 12", v, ok)
		}
		if v, ok := embedAttrFloat(sp.end, types.KeyCost); !ok || !costClose(v, wantCost) {
			t.Fatalf("end cost = %v (ok %v), want %v", v, ok, wantCost)
		}

		bareRec := &embedSpanRecorder{}
		bare := &transcribeStub{profile: p, resp: transcribedMinute()}
		bareCtx := types.WithTelemetry(embedTestCtx(t), bareRec)
		if _, err := bare.Transcribe(bareCtx, transcribeRequest()); err != nil {
			t.Fatalf("bare transcribe: %v", err)
		}
		if n := len(bareRec.spansNamed(gohan.SpanTranscribe)); n != 0 {
			t.Fatalf("bare transcribe spans = %d, want none without middleware", n)
		}
	})

	t.Run("model.transcribe-cost-run-ledger", func(t *testing.T) {
		t.Run("success charges once", func(t *testing.T) {
			st := chains.NewLimitsState()
			urec := &embedUsageRecorder{}
			srec := &embedSpanRecorder{}
			tr := &transcribeStub{profile: p, resp: transcribedMinute()}
			ctx := embedRunCtx(t, st, urec, srec)
			if _, err := transcribeChain(p, tr)(ctx, transcribeRequest()); err != nil {
				t.Fatalf("transcribe: %v", err)
			}
			if tr.calls != 1 {
				t.Fatalf("transcriber calls = %d, want one", tr.calls)
			}
			if !costClose(st.Cost(), wantCost) {
				t.Fatalf("ledger cost = %v, want %v", st.Cost(), wantCost)
			}
			snap := st.Snapshot()
			if !costClose(snap.Cost, wantCost) || !costClose(snap.AudioSeconds, 12) {
				t.Fatalf("snapshot = cost %v, audio seconds %v, want cost %v and 12", snap.Cost, snap.AudioSeconds, wantCost)
			}
			recs := urec.snapshot()
			if len(recs) != 1 {
				t.Fatalf("settlement records = %d, want one", len(recs))
			}
			if !recs[0].Reported || !costClose(recs[0].Usage.AudioSeconds, 12) || recs[0].Profile != p.Name {
				t.Fatalf("record 0 = %+v, want the reported twelve-second usage for %q", recs[0], p.Name)
			}
			if !costClose(recs[0].Cost, wantCost) {
				t.Fatalf("record 0 cost = %v, want %v", recs[0].Cost, wantCost)
			}
			if recs[0].Usage.KeyID != "" {
				t.Fatalf("record 0 usage carries key id %q, want it dropped", recs[0].Usage.KeyID)
			}
			spans := srec.spansNamed(gohan.SpanTranscribe)
			if len(spans) != 1 || spans[0].ends != 1 {
				t.Fatalf("transcribe spans = %d, want one closed span", len(spans))
			}
			if v, ok := embedAttrFloat(spans[0].end, types.KeyUsageAudioSeconds); !ok || !costClose(v, 12) {
				t.Fatalf("end audio seconds = %v (ok %v), want 12", v, ok)
			}
			if v, ok := embedAttrFloat(spans[0].end, types.KeyCost); !ok || !costClose(v, wantCost) {
				t.Fatalf("end cost = %v (ok %v), want %v", v, ok, wantCost)
			}
		})

		t.Run("no run context charges nothing and still spans", func(t *testing.T) {
			st := chains.NewLimitsState()
			urec := &embedUsageRecorder{}
			srec := &embedSpanRecorder{}
			tr := &transcribeStub{profile: p, resp: transcribedMinute()}
			ctx := types.WithTelemetry(chains.WithUsageRecorder(chains.WithLimitsState(embedTestCtx(t), st), urec), srec)
			if _, err := transcribeChain(p, tr)(ctx, transcribeRequest()); err != nil {
				t.Fatalf("transcribe: %v", err)
			}
			if st.Cost() != 0 || st.Snapshot().AudioSeconds != 0 {
				t.Fatalf("ledger charged %v cost, %v audio seconds, want nothing without run info", st.Cost(), st.Snapshot().AudioSeconds)
			}
			if recs := urec.snapshot(); len(recs) != 0 {
				t.Fatalf("settlement records = %d, want none without run info", len(recs))
			}
			if n := len(srec.spansNamed(gohan.SpanTranscribe)); n != 1 {
				t.Fatalf("transcribe spans = %d, want the span outside a run too", n)
			}
		})
	})
}
