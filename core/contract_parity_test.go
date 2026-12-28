package gohan

import (
	"context"
	"encoding/json/v2"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func TestContractParity(t *testing.T) {
	readRepoFile := func(t *testing.T, rel string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join("..", rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		return string(b)
	}

	t.Run("assembly.function-seam-contract", func(t *testing.T) {
		var fn func(context.Context, types.AssembleInput) (types.ModelRequest, error)
		var ns NativeSpec
		var ar runtime.AgentRun
		ns.Assemble = fn
		ar.Assemble = fn
		_ = ns.Assemble
		_ = ar.Assemble
		index := readRepoFile(t, "docs/design/types.md")
		if strings.Contains(index, "| `Assembler` |") {
			t.Fatal("docs/design/types.md still declares unshipped Assembler interface")
		}
	})

	t.Run("flags.snapshot-type-parity", func(t *testing.T) {
		var snap runtime.FlagSnapshot = map[string]any{"k": true}
		if snap["k"] != true {
			t.Fatalf("snap[k] = %v, want true", snap["k"])
		}
		var _ types.Flags
		index := readRepoFile(t, "docs/design/types.md")
		if !strings.Contains(index, "| `Flags` | `flags` | `Bool`, `String`, `Int` | `Bool`, `Int`, `String` | match |") {
			t.Fatal("docs/design/types.md does not report Flags as match")
		}
	})

	t.Run("flow.handoff-and-flowfunc-parity", func(t *testing.T) {
		f := FlowFunc[string, string]("echo", func(_ context.Context, in string) (string, error) {
			return in, nil
		}, AllowAnonymousFlow())
		got, err := f.Invoke(context.Background(), "ok")
		if err != nil || got != "ok" {
			t.Fatalf("FlowFunc.Invoke = %q, %v; want ok, nil", got, err)
		}
		tool, err := NewRequestHumanTool()
		if err != nil {
			t.Fatalf("NewRequestHumanTool: %v", err)
		}
		_, err = tool.Call(context.Background(), []byte(`{"reason":"escalate"}`))
		he, ok := errors.AsType[*types.HandoffError](err)
		if !ok || he.Context.Reason != "escalate" {
			t.Fatalf("request_human err = %T %v, want *types.HandoffError{Reason: escalate}", err, err)
		}
	})

	t.Run("identity.approval-and-context-parity", func(t *testing.T) {
		at := reflect.TypeFor[types.Approval]()
		if _, hasVerdict := at.FieldByName("Verdict"); hasVerdict {
			t.Fatal("types.Approval unexpectedly exposes Verdict")
		}
		if _, ok := at.FieldByName("Approver"); !ok {
			t.Fatal("types.Approval missing Approver")
		}
		if _, ok := at.FieldByName("At"); !ok {
			t.Fatal("types.Approval missing At")
		}
		rt := reflect.TypeFor[stores.ResumeInput]()
		if _, ok := rt.FieldByName("Verdict"); !ok {
			t.Fatal("stores.ResumeInput missing Verdict")
		}
		if _, ok := rt.FieldByName("ScopeTTL"); !ok {
			t.Fatal("stores.ResumeInput missing ScopeTTL")
		}
	})

	t.Run("permission.grantstore-unfenced", func(t *testing.T) {
		var _ permission.GrantStore
		index := readRepoFile(t, "docs/design/types.md")
		if !strings.Contains(index, "| `GrantStore` | `permission` | `Put`, `Find` | `Find`, `Put` | match |") {
			t.Fatal("docs/design/types.md does not report GrantStore as match")
		}
	})

	t.Run("runtime.ports-and-foreign-state-parity", func(t *testing.T) {
		var st runtime.State
		st.Foreign = &runtime.ForeignProgress{Version: 1, AdmittedTotal: 2, ReplayCallIDs: []string{"c1"}}
		if st.Foreign.AdmittedTotal != 2 {
			t.Fatalf("Foreign.AdmittedTotal = %d, want 2", st.Foreign.AdmittedTotal)
		}
		var ar runtime.AgentRun
		ar.ModelEffect = func(_ context.Context, s runtime.State) (runtime.State, []types.Event, runtime.Status, error) {
			return s, nil, runtime.DoneStatus, nil
		}
		ar.BatchEffect = ar.ModelEffect
		var _ runtime.Runtime
		var _ runtime.Stepper
		index := readRepoFile(t, "docs/design/types.md")
		for _, row := range []string{
			"| `Runtime` | `runtime` | `Name`, `Granularity` | `Granularity`, `Name` | match |",
			"| `Stepper` | `runtime` | `Start`, `Step` | `Start`, `Step` | match |",
		} {
			if !strings.Contains(index, row) {
				t.Fatalf("docs/design/types.md missing row %q", row)
			}
		}
	})

	t.Run("stores.spend-and-checkpoint-contract-parity", func(t *testing.T) {
		runs := stores.NewMemoryRuns()
		var _ stores.RunSpendRecorder = runs
		r := stores.Run{SessionID: "s1", RunID: "r1", Flow: "f", State: stores.Running, Tokens: 42}
		if r.Tokens != 42 {
			t.Fatalf("Run.Tokens = %d, want 42", r.Tokens)
		}
		lease, err := runs.Start(context.Background(), r, time.Minute)
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		if err := runs.RecordSpend(context.Background(), lease, 0.25, 100); err != nil {
			t.Fatalf("RecordSpend: %v", err)
		}
		gotRun, err := runs.ByID(context.Background(), "r1")
		if err != nil {
			t.Fatalf("ByID: %v", err)
		}
		if gotRun.Cost != 0.25 || gotRun.Tokens != 100 {
			t.Fatalf("Run spend = (%g, %d), want (0.25, 100)", gotRun.Cost, gotRun.Tokens)
		}
		const checkpointRef = "discovery-ref"
		cp := stores.Checkpoint{RunID: "r1", Token: checkpointRef}
		if cp.RunID != "r1" || cp.Token != checkpointRef {
			t.Fatalf("unexpected checkpoint identity: %+v", cp)
		}
		index := readRepoFile(t, "docs/design/types.md")
		if !strings.Contains(index, "| `RunSpendRecorder` | `stores` | `RecordSpend` | `RecordSpend` | match |") {
			t.Fatal("docs/design/types.md does not report RunSpendRecorder as match")
		}
	})

	t.Run("subflows.max-total-tokens-per-tree", func(t *testing.T) {
		s := subflowBuild(t, func(l *types.RunLimits) { l.MaxTotalTokens = 100 })
		child := FlowFunc[subflowIn, subflowOut]("child_tok", func(ctx context.Context, _ subflowIn) (subflowOut, error) {
			subflowChargeTokens(ctx, 60)
			return subflowOut{}, nil
		}, AllowAnonymousFlow())
		tool, err := s.FlowAsTool("child_tok", child, WithDescription("child"), WithChildEffect(types.ReadOnly))
		if err != nil {
			t.Fatalf("FlowAsTool: %v", err)
		}
		parentLedger := chains.NewLimitsState()
		ctx := chains.WithLimitsState(subflowParentCtx(0, "run-tok-parent"), parentLedger)
		parentLedger.Charge(types.Usage{InputTokens: 50}, types.Pricing{})
		_, err = tool.Call(ctx, nil)
		over, ok := errors.AsType[*types.LimitExceededError](err)
		if !ok || over.Limit != "MaxTotalTokens" {
			t.Fatalf("err = %v, want *types.LimitExceededError{Limit: MaxTotalTokens}", err)
		}
		if got := parentLedger.TreeTokens(); got != 110 {
			t.Fatalf("tree tokens = %d, want 110", got)
		}
	})

	t.Run("suspension.resume-input-and-handoff-parity", func(t *testing.T) {
		in := ApproveScope(2 * time.Hour)
		if in.Verdict != stores.VerdictApprove || in.ScopeTTL != 2*time.Hour {
			t.Fatalf("ApproveScope = %+v, want VerdictApprove and 2h ScopeTTL", in)
		}
		tool, err := NewRequestHumanTool()
		if err != nil {
			t.Fatalf("NewRequestHumanTool: %v", err)
		}
		_, err = tool.Call(context.Background(), []byte(`{"reason":"review"}`))
		if _, ok := errors.AsType[*types.HandoffError](err); !ok {
			t.Fatalf("request_human err = %T %v, want *types.HandoffError", err, err)
		}
	})

	t.Run("telemetry.eval-export-contract-parity", func(t *testing.T) {
		if types.CurrentExportSchemaVersion != 1 {
			t.Fatalf("CurrentExportSchemaVersion = %d, want 1", types.CurrentExportSchemaVersion)
		}
		rec := types.ExportRecord{
			SchemaVersion: types.CurrentExportSchemaVersion,
			ID:            "eval-1",
			Signal:        types.SignalEval,
			Eval: &types.EvalRecord{
				EvaluationID: "e1",
				RunID:        "r1",
				Results:      []types.EvalDimensionResult{{Dimension: types.EvalQuality, Status: types.EvalScored, Score: 1, Scale: types.ScaleUnit}},
				Sampling:     types.EvalSampling{Probability: 1, Reason: "always", Policy: "test"},
				StartedAt:    time.Unix(1, 0).UTC(),
				CompletedAt:  time.Unix(2, 0).UTC(),
			},
		}
		data, err := json.Marshal(rec)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var out types.ExportRecord
		if err := json.Unmarshal(data, &out); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if out.Signal != types.SignalEval || out.Eval == nil || out.Span != nil || out.Metric != nil {
			t.Fatalf("round-tripped record violates exclusivity: %+v", out)
		}
	})

	t.Run("tools.port-unfenced", func(t *testing.T) {
		var _ types.Tool
		index := readRepoFile(t, "docs/design/types.md")
		if !strings.Contains(index, "| `Tool` | `tools` | `Spec`, `Call` | `Call`, `Spec` | match |") {
			t.Fatal("docs/design/types.md does not report Tool as match")
		}
		spec := readRepoFile(t, "openspec/specs/tools/spec.md")
		for _, id := range []string{"tools.activation-persists-across-resume", "tools.governed-while-deferred"} {
			pos := strings.Index(spec, id)
			if pos < 0 {
				t.Fatalf("tools/spec.md missing %s", id)
			}
			tail := spec[pos:min(len(spec), pos+200)]
			if !strings.Contains(tail, "post-v1") {
				t.Fatalf("tools/spec.md %s missing post-v1 deferral note", id)
			}
		}
	})
}
