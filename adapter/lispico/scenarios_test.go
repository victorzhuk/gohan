package lispico_test

import (
	"bytes"
	"context"
	"encoding/json"
	"iter"
	"os"
	"os/exec"
	"testing"
	"time"

	lispico "github.com/victorzhuk/gohan/adapter/lispico"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/flowdef"
	"github.com/victorzhuk/gohan/core/types"
	flow "github.com/victorzhuk/gohan/std/flow"
	stdflowdef "github.com/victorzhuk/gohan/std/flowdef"
)

const scenarioLisp = `(flow "greeting" (version "1")
  (call "greet" (kind "tool") (name "users.fetch")
    (in (doc "{\"type\":\"object\"}"))
    (out (doc "{\"type\":\"object\"}")))
  (do "block"
    (do
      (for "loop" (max 5)
        (body (wait "beat" (duration "1.5s"))))
      (fork "fan" (parallelism 2) (onError "collect")
        (body (set "tune" (expr "1"))))
      (switch "route"
        (expr "1")
        (cases
          (case (match "1")
            (body (listen "listen-stop" (event "stop") (key "reason"))))))
      (switch "intent"
        (classify (profile "intent") (labels "sales" "support"))
        (cases
          (case (match "sales")
            (body (raise "sorry" (message "hand off to support"))))))
      (try "guard"
        (body (wait "probe" (duration 2000000)))
        (catch (set "log" (expr "0")))))))
`

const scenarioYAML = `name: greeting
version: "1"
steps:
  - id: greet
    kind: call
    call:
      kind: tool
      name: users.fetch
      in:
        doc:
          type: object
      out:
        doc:
          type: object
  - id: block
    kind: do
    do:
      - id: loop
        kind: for
        for:
          max: 5
          body:
            - id: beat
              kind: wait
              wait:
                duration: 1500000000
      - id: fan
        kind: fork
        fork:
          parallelism: 2
          onError: collect
          body:
            - id: tune
              kind: set
              set:
                expr: "1"
      - id: route
        kind: switch
        switch:
          expr: "1"
          cases:
            - match: "1"
              body:
                - id: listen-stop
                  kind: listen
                  listen:
                    event: stop
                    key: reason
      - id: intent
        kind: switch
        switch:
          classify:
            profile: intent
            labels:
              - sales
              - support
          cases:
            - match: sales
              body:
                - id: sorry
                  kind: raise
                  raise:
                    message: hand off to support
      - id: guard
        kind: try
        try:
          body:
            - id: probe
              kind: wait
              wait:
                duration: 2000000
          catch:
            - id: log
              kind: set
              set:
                expr: "0"
`

const approvalRequiredLisp = `(flow "gate" (version "1") (call "ask" (kind "tool") (name "users.fetch") (approval "required")))`

// helperHashEnv carries the expected manifest hash into the helper process
// the cross-process check re-executes.
const helperHashEnv = "GOHAN_TEST_LISPICO_MANIFEST_HASH"

// fakeTool satisfies the tool port for build-time call resolution; the
// scenarios never execute it.
type fakeTool struct{}

func (fakeTool) Spec() types.ToolSpec {
	return types.ToolSpec{Name: "users.fetch", Description: "fake tool", Effect: types.ReadOnly}
}

func (fakeTool) Call(context.Context, json.RawMessage) (types.ToolResult, error) {
	return types.ToolResult{}, nil
}

// fakeModel satisfies the model port with a profile only; Build resolves
// flows against it and never generates during admission.
type fakeModel struct{ profile types.ModelProfile }

func (m fakeModel) Profile() types.ModelProfile { return m.profile }

func (m fakeModel) Generate(context.Context, types.ModelRequest) iter.Seq2[types.ModelChunk, error] {
	return func(func(types.ModelChunk, error) bool) {}
}

func scenarioProfile() types.ModelProfile {
	return types.ModelProfile{Name: "intent", Version: "1"}
}

// testRunLimits is permissive: stacks that do not exercise limits keep
// their previous unbounded behavior.
var testRunLimits = types.RunLimits{
	MaxTurns:            1 << 20,
	MaxToolCalls:        1 << 20,
	MaxCost:             1e9,
	MaxWallClock:        time.Hour,
	SoftRatio:           0.8,
	MaxDepth:            16,
	MaxParallelChildren: 64,
	MaxParallelTools:    16,
}

func buildStack(t *testing.T, parser flowdef.DefinitionParser, src []byte) *gohan.Stack {
	t.Helper()
	s, err := gohan.Build(
		gohan.WithModels(fakeModel{profile: scenarioProfile()}),
		gohan.WithNativeAgent(gohan.NativeSpec{
			Request: gohan.FlowRequest{Name: "toolhost"},
			Profile: "intent",
			Tools:   []types.Tool{fakeTool{}},
		}),
		gohan.WithLimitBaseline(testRunLimits),
		gohan.WithExprLang(lispico.NewExpression()),
		gohan.WithExprEnv(flowdef.ExprEnv{}),
		gohan.WithDefinitions(gohan.DefinitionSource{Parser: parser, Src: src}),
		gohan.WithDefinitionCompiler(flow.Compiler()),
	)
	if err != nil {
		t.Fatalf("Build() err = %v", err)
	}
	return s
}

func manifestHash(s *gohan.Stack, name string) string {
	return s.Manifest().Definitions[name]
}

func TestScenarios(t *testing.T) {
	t.Run("languages.same-definition-two-front-ends", func(t *testing.T) {
		fromLisp, err := lispico.New().Parse([]byte(scenarioLisp))
		if err != nil {
			t.Fatalf("lisp Parse() err = %v", err)
		}
		fromYAML, err := stdflowdef.New().Parse([]byte(scenarioYAML))
		if err != nil {
			t.Fatalf("yaml Parse() err = %v", err)
		}
		lispCanon, err := flowdef.CanonicalJSON(fromLisp)
		if err != nil {
			t.Fatalf("CanonicalJSON(lisp) err = %v", err)
		}
		yamlCanon, err := flowdef.CanonicalJSON(fromYAML)
		if err != nil {
			t.Fatalf("CanonicalJSON(yaml) err = %v", err)
		}
		if !bytes.Equal(lispCanon, yamlCanon) {
			t.Fatalf("canonical bytes differ:\n%s\n%s", lispCanon, yamlCanon)
		}
		want := manifestHash(buildStack(t, lispico.New(), []byte(scenarioLisp)), "greeting@1")
		got := manifestHash(buildStack(t, stdflowdef.New(), []byte(scenarioYAML)), "greeting@1")
		if want == "" || got == "" {
			t.Fatalf("manifest hashes empty: lisp %q, yaml %q", want, got)
		}
		if want != got {
			t.Fatalf("manifest hashes differ: lisp %q, yaml %q", want, got)
		}
	})
}

func TestApprovalRequiredBuilds(t *testing.T) {
	def, err := lispico.New().Parse([]byte(approvalRequiredLisp))
	if err != nil {
		t.Fatalf("Parse() err = %v", err)
	}
	if def.Steps[0].Call == nil || !def.Steps[0].Call.Approval {
		t.Fatalf(`(approval "required") mapped to %v, want true`, def.Steps[0].Call)
	}
	buildStack(t, lispico.New(), []byte(approvalRequiredLisp))
}

// TestHelperManifestHash is the helper process of
// TestManifestHashAcrossProcesses. Normal runs skip it; the parent re-runs
// the test binary with the expected hash in the environment.
func TestHelperManifestHash(t *testing.T) {
	want := os.Getenv(helperHashEnv)
	if want == "" {
		t.Skip("helper process for the cross-process hash check")
	}
	got := manifestHash(buildStack(t, lispico.New(), []byte(scenarioLisp)), "greeting@1")
	if got != want {
		t.Fatalf("manifest hash %q, want %q", got, want)
	}
}

func TestManifestHashAcrossProcesses(t *testing.T) {
	want := manifestHash(buildStack(t, lispico.New(), []byte(scenarioLisp)), "greeting@1")
	if want == "" {
		t.Fatal("manifest hash is empty")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable() err = %v", err)
	}
	cmd := exec.Command(exe, "-test.run=TestHelperManifestHash", "-test.timeout=60s")
	cmd.Env = append(os.Environ(), helperHashEnv+"="+want)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("helper process err = %v\n%s", err, out)
	}
}
