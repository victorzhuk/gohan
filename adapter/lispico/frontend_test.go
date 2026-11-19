package lispico_test

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	lispico "github.com/victorzhuk/gohan/adapter/lispico"
	"github.com/victorzhuk/gohan/core/flowdef"
	stdflowdef "github.com/victorzhuk/gohan/std/flowdef"
)

const everyVerbLisp = `(flow "greeting" (version "1")
  (call "fetch" (kind "tool") (name "users.fetch")
    (in (name "FetchIn"))
    (out (name "FetchOut"))
    (approval true))
  (do "block"
    (do
      (for "loop" (max 5)
        (body (wait "beat" (duration "1.5s"))))
      (fork "fan" (parallelism 2) (onError "collect")
        (body (set "tune" (expr "x + 1"))))
      (switch "route"
        (classify (profile "intent") (labels "sales" "support"))
        (cases
          (case (match "sales")
            (body (listen "listen-stop" (event "stop") (key "reason"))))
          (case (match "support")
            (body (raise "sorry" (message "hand off to support"))))))
      (try "guard"
        (body (wait "probe" (duration 2000000)))
        (catch (set "log" (expr "0")))))))
`

const everyVerbYAML = `name: greeting
version: "1"
steps:
  - id: fetch
    kind: call
    call:
      kind: tool
      name: users.fetch
      in:
        name: FetchIn
      out:
        name: FetchOut
      approval: true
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
                expr: "x + 1"
      - id: route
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
                - id: listen-stop
                  kind: listen
                  listen:
                    event: stop
                    key: reason
            - match: support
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

func everyVerbDef() flowdef.Definition {
	return flowdef.Definition{
		Name:    "greeting",
		Version: "1",
		Steps: []flowdef.Step{
			{
				ID:   "fetch",
				Kind: flowdef.StepCall,
				Call: &flowdef.CallStep{
					Kind:     flowdef.CallTool,
					Name:     "users.fetch",
					In:       flowdef.Schema{Name: "FetchIn"},
					Out:      flowdef.Schema{Name: "FetchOut"},
					Approval: true,
				},
			},
			{
				ID:   "block",
				Kind: flowdef.StepDo,
				Do: []flowdef.Step{
					{
						ID:   "loop",
						Kind: flowdef.StepFor,
						For: &flowdef.ForStep{
							Max: 5,
							Body: []flowdef.Step{
								{
									ID:   "beat",
									Kind: flowdef.StepWait,
									Wait: &flowdef.WaitStep{Duration: 1500000000},
								},
							},
						},
					},
					{
						ID:   "fan",
						Kind: flowdef.StepFork,
						Fork: &flowdef.ForkStep{
							Parallelism: 2,
							OnError:     flowdef.Collect,
							Body: []flowdef.Step{
								{
									ID:   "tune",
									Kind: flowdef.StepSet,
									Set:  &flowdef.SetStep{Expr: "x + 1"},
								},
							},
						},
					},
					{
						ID:   "route",
						Kind: flowdef.StepSwitch,
						Switch: &flowdef.SwitchStep{
							Classify: &flowdef.ClassifyStep{
								Profile: "intent",
								Labels:  []string{"sales", "support"},
							},
							Cases: []flowdef.Case{
								{
									Match: "sales",
									Body: []flowdef.Step{
										{
											ID:     "listen-stop",
											Kind:   flowdef.StepListen,
											Listen: &flowdef.ListenStep{Event: "stop", Key: "reason"},
										},
									},
								},
								{
									Match: "support",
									Body: []flowdef.Step{
										{
											ID:    "sorry",
											Kind:  flowdef.StepRaise,
											Raise: &flowdef.RaiseStep{Message: "hand off to support"},
										},
									},
								},
							},
						},
					},
					{
						ID:   "guard",
						Kind: flowdef.StepTry,
						Try: &flowdef.TryStep{
							Body: []flowdef.Step{
								{
									ID:   "probe",
									Kind: flowdef.StepWait,
									Wait: &flowdef.WaitStep{Duration: 2000000},
								},
							},
							Catch: []flowdef.Step{
								{
									ID:   "log",
									Kind: flowdef.StepSet,
									Set:  &flowdef.SetStep{Expr: "0"},
								},
							},
						},
					},
				},
			},
		},
	}
}

func TestCapabilities(t *testing.T) {
	want := flowdef.Deterministic | flowdef.StepLimit
	fe := lispico.New()
	if got := fe.Name(); got != "lisp" {
		t.Fatalf("Name() = %q, want %q", got, "lisp")
	}
	if got := fe.Capabilities(); got != want {
		t.Fatalf("Frontend Capabilities() = %d, want %d", got, want)
	}
	ex := lispico.NewExpression()
	if got := ex.Name(); got != "lisp" {
		t.Fatalf("Name() = %q, want %q", got, "lisp")
	}
	if got := ex.Capabilities(); got != want {
		t.Fatalf("Expression Capabilities() = %d, want %d", got, want)
	}
}

func TestParseAllVerbs(t *testing.T) {
	def, err := lispico.New().Parse([]byte(everyVerbLisp))
	if err != nil {
		t.Fatalf("Parse() error = %v", err)
	}
	want := everyVerbDef()
	if !reflect.DeepEqual(def, want) {
		t.Fatalf("Parse() = %+v, want %+v", def, want)
	}
	fromYAML, err := stdflowdef.New().Parse([]byte(everyVerbYAML))
	if err != nil {
		t.Fatalf("yaml Parse() error = %v", err)
	}
	lispCanon, err := flowdef.CanonicalJSON(def)
	if err != nil {
		t.Fatalf("CanonicalJSON(lisp) error = %v", err)
	}
	yamlCanon, err := flowdef.CanonicalJSON(fromYAML)
	if err != nil {
		t.Fatalf("CanonicalJSON(yaml) error = %v", err)
	}
	if !bytes.Equal(lispCanon, yamlCanon) {
		t.Fatalf("canonical bytes differ:\n%s\n%s", lispCanon, yamlCanon)
	}
}

func TestParseApprovalForms(t *testing.T) {
	parse := func(t *testing.T, approval string) flowdef.CallStep {
		t.Helper()
		src := `(flow "gate" (call "ask" (kind "flow") (name "gate") (approval ` + approval + `)))`
		def, err := lispico.New().Parse([]byte(src))
		if err != nil {
			t.Fatalf("Parse(approval %s) error = %v", approval, err)
		}
		if def.Steps[0].Call == nil {
			t.Fatalf("Parse(approval %s) left no call payload", approval)
		}
		return *def.Steps[0].Call
	}
	if call := parse(t, `"required"`); !call.Approval {
		t.Fatalf(`(approval "required") mapped to false, want true`)
	}
	if call := parse(t, `"optional"`); call.Approval {
		t.Fatalf(`(approval "optional") mapped to true, want false`)
	}
	if call := parse(t, `true`); !call.Approval {
		t.Fatalf(`(approval true) mapped to false, want true`)
	}
	if call := parse(t, `false`); call.Approval {
		t.Fatalf(`(approval false) mapped to true, want false`)
	}
}

func TestParseRejects(t *testing.T) {
	for _, tc := range []struct {
		name string
		src  string
		want []string
	}{
		{"empty document", "", []string{"form 1", "empty document"}},
		{
			"trailing form",
			`(flow "f" (wait "a" (duration "1s"))) (set "b" (expr "0"))`,
			[]string{"form 2", "trailing form"},
		},
		{
			"root not a flow form",
			`(zap "f")`,
			[]string{`root form must start with the "flow" symbol`},
		},
		{
			"unknown verb names position",
			`(flow "f" (wait "a" (duration "1s")) (zap "z"))`,
			[]string{`form 2: step "z": unknown verb "zap"`},
		},
		{
			"unknown nested verb names body position",
			`(flow "f" (do "d" (do (zap "z"))))`,
			[]string{`form 1: step "z": unknown verb "zap"`},
		},
		{
			"missing step id",
			`(flow "f" (wait))`,
			[]string{`verb "wait": step id is missing`},
		},
		{
			"unknown field",
			`(flow "f" (fork "fan" (parallelism 2) (parallel 3) (body (wait "b" (duration "1s")))))`,
			[]string{`step "fan": unknown field "parallel"`},
		},
		{
			"duplicate field",
			`(flow "f" (wait "w" (duration "1s") (duration "2s")))`,
			[]string{`duplicate field "duration"`},
		},
		{
			"wrong value kind",
			`(flow "f" (for "l" (max "5") (body (wait "b" (duration "1s")))))`,
			[]string{`field "max" is a string, want an integer`},
		},
		{
			"missing mandatory payload",
			`(flow "f" (listen "l"))`,
			[]string{`step "l": missing field "event"`},
		},
		{
			"missing body",
			`(flow "f" (for "l" (max 5)))`,
			[]string{`step "l": missing field "body"`},
		},
		{
			"switch carries both selectors",
			`(flow "f" (switch "s" (expr "1") (classify (profile "p") (labels "a")) (cases (case (match "1") (body (wait "b" (duration "1s")))))))`,
			[]string{`step "s": switch carries both "expr" and "classify"`},
		},
		{
			"invalid schema doc JSON",
			`(flow "f" (call "c" (kind "tool") (name "t") (in (doc "{oops"))))`,
			[]string{`field "in": invalid JSON`},
		},
		{
			"unparsable duration",
			`(flow "f" (wait "w" (duration "nope")))`,
			[]string{`field "duration"`},
		},
		{
			"do step without a do field",
			`(flow "f" (do "x"))`,
			[]string{`step "x": missing field "do"`},
		},
		{
			"do step with an empty do field",
			`(flow "f" (do "x" (do)))`,
			[]string{`step "x": field "do" takes at least 1 steps, got 0`},
		},
		{
			"reader error wraps position",
			"(flow \"f\" (wait \"w\" (duration \"unterminated)))",
			[]string{"lispico: parse:"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := lispico.New().Parse([]byte(tc.src))
			if err == nil {
				t.Fatalf("Parse(%s) = nil error, want rejection", tc.name)
			}
			for _, part := range tc.want {
				if !strings.Contains(err.Error(), part) {
					t.Fatalf("Parse(%s) err = %v, want %q named", tc.name, err, part)
				}
			}
		})
	}
}
