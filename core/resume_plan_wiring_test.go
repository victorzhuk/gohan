package gohan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/flowdef"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// planRT is a minimal foreign runtime that declares the optional resume
// identity: the flow kind its checkpoints resume as, the backend version
// it writes and the decoder that validates checkpointed backend bytes.
// Steps finish at once, so a replay drive completes without a backend.
type planRT struct {
	name    string
	kind    stores.FlowKind
	version string
	decode  func([]byte) error
}

func (r *planRT) Name() string                         { return r.name }
func (r *planRT) Granularity() runtime.StepGranularity { return runtime.GranularityTurn }
func (r *planRT) Start(context.Context, runtime.AgentRun) (runtime.State, error) {
	return runtime.State{}, nil
}
func (r *planRT) Step(ctx context.Context, st runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
	return st, []types.Event{types.Done{}}, runtime.DoneStatus, nil
}
func (r *planRT) FlowKind() stores.FlowKind { return r.kind }
func (r *planRT) BackendVersion() string    { return r.version }

// DecodeBackend consults the injected decoder; without one the bytes
// pass, matching a runtime whose decoder is absent.
func (r *planRT) DecodeBackend(b []byte) error {
	if r.decode == nil {
		return nil
	}
	return r.decode(b)
}

// innerVersionDecoder accepts empty bytes and the json object whose
// version field equals want; every other payload the backend rejects.
func innerVersionDecoder(want string) func([]byte) error {
	return func(b []byte) error {
		if len(b) == 0 {
			return nil
		}
		var payload struct {
			Version string `json:"version"`
		}
		if err := json.Unmarshal(b, &payload); err != nil {
			return fmt.Errorf("inner version %q: %w", want, err)
		}
		if payload.Version != want {
			return fmt.Errorf("inner version %q, want %q", payload.Version, want)
		}
		return nil
	}
}

// planSeed carries the seed one wiring fixture writes: the stored
// checkpoint's backend version, the backend bytes the envelope carries,
// the definition version the envelope pins and, when set, raw checkpoint
// data that replaces the encoded envelope.
type planSeed struct {
	storedVersion     string
	backend           []byte
	definitionVersion string
	data              []byte
}

// planFixture carries the stores and conversation one seeded resume
// shares across refusals and retries.
type planFixture struct {
	stack *Stack
	runs  *stores.MemoryRuns
	cps   stores.Checkpoints
	el    stores.EventLog
	conv  Conversation
	token types.ResumeToken
	sink  *planTel
}

// retry builds a fresh conversation over the fixture's stores, so a
// retry resumes the still-pending token under another runtime.
func (f planFixture) retry(rt *planRT) Conversation {
	conv, err := NewConversation(f.stack, "chat", rt,
		WithConversationRuns(f.runs),
		WithConversationEventLog(f.el),
		WithConversationCheckpoints(f.cps),
	)
	if err != nil {
		panic("retry conversation: " + err.Error())
	}
	return conv
}

// seedSuspendedRun seeds session s1, run run-1 and its checkpoint from
// the seed, suspending the run on the token the checkpoint minted. The
// token-fenced lease refuses a suspension parked on another token.
func seedSuspendedRun(t *testing.T, stack *Stack, runs *stores.MemoryRuns, cps stores.Checkpoints, backend string, seed planSeed) types.ResumeToken {
	t.Helper()
	alice := types.Principal{Subject: "alice", Tenant: "t1", Scopes: []string{"flow:run"}}
	ownCtx := types.WithPrincipal(context.Background(), alice)
	const sessionID = "s1"
	if _, err := stack.stores.SessionLog.Append(ownCtx, sessionID, 0, types.Message{
		Role:   types.RoleUser,
		Blocks: []types.Block{types.Text{Text: "hi"}},
	}); err != nil {
		t.Fatalf("seed session: %v", err)
	}
	lease, err := runs.Start(ownCtx, stores.Run{
		RunID:       "run-1",
		Flow:        "chat",
		SessionID:   sessionID,
		OperationID: "op-1",
	}, stores.LeaseTTL)
	if err != nil {
		t.Fatalf("seed run: %v", err)
	}
	data := seed.data
	if data == nil {
		data, err = encodeCheckpoint(checkpointEnvelope{
			Version:    checkpointEnvelopeVersion,
			Run:        types.RunInfo{RunID: "run-1", SessionID: sessionID, Flow: "chat", DefinitionVersion: seed.definitionVersion},
			Generation: 1,
			State:      runtime.State{Turn: 1, HistoryVersion: 1, Backend: seed.backend},
		})
		if err != nil {
			t.Fatalf("encode checkpoint: %v", err)
		}
	}
	tok, err := cps.Put(ownCtx, stores.Checkpoint{
		RunID:          "run-1",
		SessionID:      sessionID,
		Flow:           "chat",
		SchemaVersion:  stores.CurrentSchemaVersion,
		Backend:        backend,
		BackendVersion: seed.storedVersion,
		Reason:         types.Preempted,
		Originator:     alice,
		Data:           data,
		ExpiresAt:      time.Now().Add(time.Hour),
	})
	if err != nil {
		t.Fatalf("seed checkpoint: %v", err)
	}
	if err := runs.Suspend(ownCtx, lease, tok); err != nil {
		t.Fatalf("seed suspend: %v", err)
	}
	return tok
}

// seedPlan builds the wiring fixture over a bare stack: a conversation
// on rt, one suspended run and its checkpoint seeded from the seed, and
// the telemetry sink the resume decision reports to.
func seedPlan(t *testing.T, rt *planRT, seed planSeed) planFixture {
	t.Helper()
	sink := newPlanTel()
	stack, err := testBuild()
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	stack.telemetry = sink
	stack.stores = stores.Stores{
		SessionLog: stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
	}
	runs := stores.NewMemoryRuns()
	cps := stores.NewMemoryCheckpoints()
	el := stores.NewMemoryEventLog()
	conv, err := NewConversation(stack, "chat", rt,
		WithConversationRuns(runs),
		WithConversationEventLog(el),
		WithConversationCheckpoints(cps),
	)
	if err != nil {
		t.Fatalf("NewConversation: %v", err)
	}
	tok := seedSuspendedRun(t, stack, runs, cps, rt.name, seed)
	return planFixture{stack: stack, runs: runs, cps: cps, el: el, conv: conv, token: tok, sink: sink}
}

// versionOf maps a definition version to the backend version the
// compiled runtime reports.
func versionOf(v string) string {
	if v == "1" {
		return "adapter-x"
	}
	return "adapter-y"
}

// pinnedChatDefinition admits the foreign flow "chat" as a definition of
// the given version; its call steps call a leaf flow.
func pinnedChatDefinition(version string) DefinitionSource {
	return DefinitionSource{Def: flowdef.Definition{
		Name:    "chat",
		Version: version,
		Steps: []flowdef.Step{
			{
				ID:   "fetch",
				Kind: flowdef.StepCall,
				Call: &flowdef.CallStep{
					Kind: flowdef.CallFlow,
					Name: "leaf",
					Out:  flowdef.Schema{Doc: json.RawMessage(`{"type":"object"}`)},
				},
			},
			{
				ID:   "charge",
				Kind: flowdef.StepCall,
				Call: &flowdef.CallStep{
					Kind: flowdef.CallFlow,
					Name: "leaf",
					In:   flowdef.Schema{Doc: json.RawMessage(`{"type":"object"}`)},
				},
			},
		},
	}}
}

func pinnedChatLeaf() DefinitionSource {
	return DefinitionSource{Def: flowdef.Definition{
		Name:    "leaf",
		Version: "1",
		Steps: []flowdef.Step{{
			ID: "stop", Kind: flowdef.StepRaise, Raise: &flowdef.RaiseStep{Message: "leaf"},
		}},
	}}
}

// seedPinnedPlan builds the pinned-definition fixture: the foreign flow
// "chat" is the admitted definition itself, versions 1 and 2 compile to
// runtimes reporting adapter-x and adapter-y, and the conversation's
// prototype runs the current version 2.
func seedPinnedPlan(t *testing.T, seed planSeed) planFixture {
	t.Helper()
	sink := newPlanTel()
	compile := func(_ *Stack, def flowdef.Definition) (CompiledDefinition, error) {
		return CompiledDefinition{NewRuntime: func() runtime.Runtime {
			return &planRT{name: "pinned", kind: stores.FlowAgent, version: versionOf(def.Version)}
		}}, nil
	}
	runs := stores.NewMemoryRuns()
	cps := stores.NewMemoryCheckpoints()
	stack, err := testBuild(
		WithModels(foreignFlowModel{}),
		WithStores(stores.Stores{
			SessionLog:  stores.NewMemorySessionLog(stores.WithSessionPrincipals(types.PrincipalFrom)),
			Runs:        runs,
			Checkpoints: cps,
		}),
		WithApprovalPolicySource(&roundtripPolicy{}),
		WithCredentialSource(&authCreds{}),
		WithDefinitions(pinnedChatDefinition("1"), pinnedChatDefinition("2"), pinnedChatLeaf()),
		WithDefinitionCompiler(compile),
	)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	stack.telemetry = sink
	el := stores.NewMemoryEventLog()
	conv, err := NewForeignConversation(stack, "chat",
		WithConversationRuns(runs),
		WithConversationEventLog(el),
		WithConversationCheckpoints(cps),
	)
	if err != nil {
		t.Fatalf("NewForeignConversation: %v", err)
	}
	tok := seedSuspendedRun(t, stack, runs, cps, "pinned", seed)
	return planFixture{stack: stack, runs: runs, cps: cps, el: el, conv: conv, token: tok, sink: sink}
}

// seedPlanHarness builds a conversation over rt whose flow "chat" holds
// one suspended run with a token for a checkpoint written under the
// stored version. The telemetry sink records the counters the resume
// path emits.
func seedPlanHarness(t *testing.T, rt *planRT, storedVersion string) (Conversation, types.ResumeToken, *planTel) {
	f := seedPlan(t, rt, planSeed{storedVersion: storedVersion})
	return f.conv, f.token, f.sink
}

// planTel records the counters the resume decision emits.
type planTel struct {
	counts map[string]int64
}

func newPlanTel() *planTel { return &planTel{counts: map[string]int64{}} }

func (t *planTel) StartSpan(ctx context.Context, name string, attrs ...types.Attr) (context.Context, func(...types.Attr)) {
	return ctx, func(...types.Attr) {}
}
func (t *planTel) Count(_ context.Context, name string, n int64, _ ...types.Attr) {
	t.counts[name] += n
}
func (*planTel) Record(context.Context, string, float64, ...types.Attr) {}

func TestResumePlanWiring(t *testing.T) {
	ctx := context.Background()
	alice := types.Principal{Subject: "alice", Tenant: "t1"}

	t.Run("stores.graph-checkpoint-incompatible", func(t *testing.T) {
		rt := &planRT{name: "eino", kind: stores.FlowGraph, version: "adapter-y"}
		conv, tok, _ := seedPlanHarness(t, rt, "adapter-x")
		var got error
		for _, err := range conv.Resume(types.WithPrincipal(ctx, alice), tok, stores.ResumeInput{}) {
			if err != nil {
				got = err
			}
		}
		if !errors.Is(got, types.ErrCheckpointIncompatible) {
			t.Fatalf("resume err = %v, want ErrCheckpointIncompatible", got)
		}
	})

	t.Run("stores.native-checkpoint-after-adapter-upgrade", func(t *testing.T) {
		rt := &planRT{name: "eino", kind: stores.FlowAgent, version: "adapter-y"}
		conv, tok, sink := seedPlanHarness(t, rt, "adapter-x")
		var done bool
		for ev, err := range conv.Resume(types.WithPrincipal(ctx, alice), tok, stores.ResumeInput{}) {
			if err != nil {
				t.Fatalf("resume: %v", err)
			}
			if _, ok := ev.(types.Done); ok {
				done = true
			}
		}
		if !done {
			t.Fatal("replayed resume produced no Done")
		}
		if n := sink.counts["gohan.resume.fallback_replay"]; n != 1 {
			t.Fatalf("gohan.resume.fallback_replay = %d, want 1", n)
		}
	})

	t.Run("same_version_resumes_natively", func(t *testing.T) {
		rt := &planRT{name: "eino", kind: stores.FlowGraph, version: "adapter-x"}
		conv, tok, sink := seedPlanHarness(t, rt, "adapter-x")
		var done bool
		for ev, err := range conv.Resume(types.WithPrincipal(ctx, alice), tok, stores.ResumeInput{}) {
			if err != nil {
				t.Fatalf("resume: %v", err)
			}
			if _, ok := ev.(types.Done); ok {
				done = true
			}
		}
		if !done {
			t.Fatal("native resume produced no Done")
		}
		if n := sink.counts["gohan.resume.fallback_replay"]; n != 0 {
			t.Fatalf("gohan.resume.fallback_replay = %d, want 0", n)
		}
	})

	t.Run("runtime.foreign-resume-same-version-native", func(t *testing.T) {
		agentRT := func(version string, decode func([]byte) error) *planRT {
			return &planRT{name: "adapter-x", kind: stores.FlowAgent, version: version, decode: decode}
		}
		graphRT := func(version string, decode func([]byte) error) *planRT {
			return &planRT{name: "adapter-x", kind: stores.FlowGraph, version: version, decode: decode}
		}
		acceptAll := func([]byte) error { return nil }
		rejectAll := func([]byte) error { return errors.New("backend bytes rejected") }

		resume := func(t *testing.T, f planFixture, conv Conversation) (bool, error) {
			t.Helper()
			var done bool
			var got error
			for ev, err := range conv.Resume(types.WithPrincipal(ctx, alice), f.token, stores.ResumeInput{}) {
				if err != nil {
					got = err
					continue
				}
				if _, ok := ev.(types.Done); ok {
					done = true
				}
			}
			return done, got
		}
		wantNative := func(t *testing.T, f planFixture, conv Conversation) {
			t.Helper()
			done, err := resume(t, f, conv)
			if err != nil {
				t.Fatalf("resume: %v", err)
			}
			if !done {
				t.Fatal("native resume produced no Done")
			}
			if n := f.sink.counts["gohan.resume.fallback_replay"]; n != 0 {
				t.Fatalf("gohan.resume.fallback_replay = %d, want 0", n)
			}
		}
		wantReplay := func(t *testing.T, f planFixture, conv Conversation) {
			t.Helper()
			done, err := resume(t, f, conv)
			if err != nil {
				t.Fatalf("resume: %v", err)
			}
			if !done {
				t.Fatal("replayed resume produced no Done")
			}
			if n := f.sink.counts["gohan.resume.fallback_replay"]; n != 1 {
				t.Fatalf("gohan.resume.fallback_replay = %d, want 1", n)
			}
		}
		assertRefused := func(t *testing.T, f planFixture, got, want error) {
			t.Helper()
			if !errors.Is(got, want) {
				t.Fatalf("resume err = %v, want %v", got, want)
			}
			if _, err := f.cps.(stores.CheckpointResumer).Peek(ctx, f.token); err != nil {
				t.Fatalf("refused resume consumed the token: %v", err)
			}
			row, err := f.runs.ByID(ctx, "run-1")
			if err != nil {
				t.Fatalf("run row: %v", err)
			}
			if row.State != stores.Suspended {
				t.Fatalf("run state = %v, want suspended", row.State)
			}
			events := 0
			for _, err := range f.el.Read(ctx, "run-1", 0) {
				if err != nil {
					t.Fatalf("event log read: %v", err)
				}
				events++
			}
			if events != 0 {
				t.Fatalf("refused resume wrote %d event log entries, want 0", events)
			}
			if n := f.sink.counts["gohan.resume.fallback_replay"]; n != 0 {
				t.Fatalf("gohan.resume.fallback_replay = %d, want 0", n)
			}
		}
		wantConsumed := func(t *testing.T, f planFixture) {
			t.Helper()
			if _, err := f.cps.(stores.CheckpointResumer).Peek(ctx, f.token); !errors.Is(err, types.ErrTokenConsumed) {
				t.Fatalf("peek after a native resume err = %v, want ErrTokenConsumed", err)
			}
		}

		t.Run("agent-valid-bytes-native", func(t *testing.T) {
			f := seedPlan(t, agentRT("adapter-x", innerVersionDecoder("adapter-x")),
				planSeed{storedVersion: "adapter-x", backend: []byte(`{"version":"adapter-x"}`)})
			wantNative(t, f, f.conv)
		})

		t.Run("agent-empty-bytes-native", func(t *testing.T) {
			f := seedPlan(t, agentRT("adapter-x", innerVersionDecoder("adapter-x")),
				planSeed{storedVersion: "adapter-x"})
			wantNative(t, f, f.conv)
		})

		t.Run("graph-empty-bytes-native", func(t *testing.T) {
			f := seedPlan(t, graphRT("adapter-x", innerVersionDecoder("adapter-x")),
				planSeed{storedVersion: "adapter-x"})
			wantNative(t, f, f.conv)
		})

		t.Run("native-empty-empty-bypasses-decoder", func(t *testing.T) {
			f := seedPlan(t, agentRT("", rejectAll), planSeed{})
			wantNative(t, f, f.conv)
		})

		t.Run("legacy-empty-replays", func(t *testing.T) {
			f := seedPlan(t, agentRT("adapter-x", nil), planSeed{})
			wantReplay(t, f, f.conv)
		})

		t.Run("legacy-empty-graph-refused", func(t *testing.T) {
			f := seedPlan(t, graphRT("adapter-x", nil), planSeed{})
			_, err := resume(t, f, f.conv)
			assertRefused(t, f, err, types.ErrCheckpointIncompatible)
			wantNative(t, f, f.retry(graphRT("", nil)))
			wantConsumed(t, f)
		})

		t.Run("malformed-backend-replays", func(t *testing.T) {
			f := seedPlan(t, agentRT("adapter-x", innerVersionDecoder("adapter-x")),
				planSeed{storedVersion: "adapter-x", backend: []byte("not-json")})
			wantReplay(t, f, f.conv)
		})

		t.Run("malformed-backend-graph-refused", func(t *testing.T) {
			f := seedPlan(t, graphRT("adapter-x", innerVersionDecoder("adapter-x")),
				planSeed{storedVersion: "adapter-x", backend: []byte("not-json")})
			_, err := resume(t, f, f.conv)
			assertRefused(t, f, err, types.ErrCheckpointIncompatible)
			wantNative(t, f, f.retry(graphRT("adapter-x", acceptAll)))
			wantConsumed(t, f)
		})

		t.Run("wrong-inner-version-replays", func(t *testing.T) {
			f := seedPlan(t, agentRT("adapter-x", innerVersionDecoder("adapter-x")),
				planSeed{storedVersion: "adapter-x", backend: []byte(`{"version":"adapter-z"}`)})
			wantReplay(t, f, f.conv)
		})

		t.Run("wrong-inner-version-graph-refused", func(t *testing.T) {
			f := seedPlan(t, graphRT("adapter-x", innerVersionDecoder("adapter-x")),
				planSeed{storedVersion: "adapter-x", backend: []byte(`{"version":"adapter-z"}`)})
			_, err := resume(t, f, f.conv)
			assertRefused(t, f, err, types.ErrCheckpointIncompatible)
			wantNative(t, f, f.retry(graphRT("adapter-x", acceptAll)))
			wantConsumed(t, f)
		})

		t.Run("corrupt-envelope-refused", func(t *testing.T) {
			f := seedPlan(t, agentRT("adapter-x", innerVersionDecoder("adapter-x")),
				planSeed{storedVersion: "adapter-x", data: []byte(`{"version":2,"run":`)})
			_, err := resume(t, f, f.conv)
			assertRefused(t, f, err, types.ErrCheckpointIncompatible)
			cp, err := f.cps.(stores.CheckpointResumer).Peek(ctx, f.token)
			if err != nil {
				t.Fatalf("peek: %v", err)
			}
			fixed, err := encodeCheckpoint(checkpointEnvelope{
				Version:    checkpointEnvelopeVersion,
				Run:        types.RunInfo{RunID: "run-1", SessionID: "s1", Flow: "chat"},
				Generation: 1,
				State:      runtime.State{Turn: 1, HistoryVersion: 1, Backend: []byte(`{"version":"adapter-x"}`)},
			})
			if err != nil {
				t.Fatalf("encode fixed checkpoint: %v", err)
			}
			repair := cp
			repair.Data = fixed
			if err := f.cps.(stores.CheckpointResumer).UpdatePending(ctx, f.token, cp, repair); err != nil {
				t.Fatalf("update pending: %v", err)
			}
			wantNative(t, f, f.conv)
		})

		t.Run("pinned-definition-resumes-its-version", func(t *testing.T) {
			t.Run("pinned-version-native", func(t *testing.T) {
				f := seedPinnedPlan(t, planSeed{storedVersion: "adapter-x", backend: []byte("pinned"), definitionVersion: "1"})
				wantNative(t, f, f.conv)
			})

			t.Run("pinned-current-replays", func(t *testing.T) {
				f := seedPinnedPlan(t, planSeed{storedVersion: "adapter-x", backend: []byte("pinned"), definitionVersion: "2"})
				wantReplay(t, f, f.conv)
			})
		})

		t.Run("missing-pinned-version-refused", func(t *testing.T) {
			f := seedPinnedPlan(t, planSeed{storedVersion: "adapter-x", backend: []byte("pinned"), definitionVersion: "9"})
			_, err := resume(t, f, f.conv)
			assertRefused(t, f, err, types.ErrCheckpointIncompatible)
		})
	})
}
