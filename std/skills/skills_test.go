package skills

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/victorzhuk/gohan/core/guards"
	"github.com/victorzhuk/gohan/core/types"
)

type fakeSkillSource struct{ skill Skill }

func (s fakeSkillSource) List(context.Context) ([]SkillMeta, error) {
	return []SkillMeta{s.skill.SkillMeta}, nil
}

func (s fakeSkillSource) Load(context.Context, string) (Skill, error) {
	return s.skill, nil
}

func (fakeSkillSource) Resource(context.Context, string, string) (io.ReadCloser, error) {
	return nil, errors.New("not used")
}

type fixedVerdictGuard struct {
	d types.Decision[guards.GuardVerdict]
}

func (g fixedVerdictGuard) Decide(context.Context, guards.GuardInput) (types.Decision[guards.GuardVerdict], error) {
	return g.d, nil
}

func withInjectionGuard(d types.Decision[guards.GuardVerdict]) func() {
	old := newInjectionGuard
	newInjectionGuard = fixedVerdictGuard{d}
	return func() { newInjectionGuard = old }
}

func demoSource() fakeSkillSource {
	meta := SkillMeta{Name: "demo", Description: "load the demo skill body"}
	return fakeSkillSource{skill: Skill{SkillMeta: meta, Body: "demo skill body"}}
}

func TestLoadSkillVerdictConfidence(t *testing.T) {
	t.Run("undecided verdict blocks the body", func(t *testing.T) {
		cases := map[string]types.Decision[guards.GuardVerdict]{
			"zero decision":           {},
			"pass without confidence": {Value: guards.GuardVerdict{Action: guards.Pass}},
		}
		for name, d := range cases {
			t.Run(name, func(t *testing.T) {
				restore := withInjectionGuard(d)
				defer restore()
				_, ts := New(demoSource())
				tool, ok := ts.Tool("load_skill")
				if !ok {
					t.Fatal("load_skill not registered")
				}
				_, err := tool.Call(context.Background(), json.RawMessage(`{"name":"demo"}`))
				var gbe *types.GuardBlockedError
				if !errors.As(err, &gbe) {
					t.Fatalf("err = %v, want *types.GuardBlockedError", err)
				}
				if gbe.Stage != types.StageToolResult {
					t.Fatalf("stage = %v, want StageToolResult", gbe.Stage)
				}
				if gbe.Reason != "undecided guard verdict" {
					t.Fatalf("reason = %q, want undecided guard verdict", gbe.Reason)
				}
			})
		}
	})

	t.Run("decided pass releases the body", func(t *testing.T) {
		restore := withInjectionGuard(types.Decision[guards.GuardVerdict]{
			Value:      guards.GuardVerdict{Action: guards.Pass},
			Confidence: 1,
		})
		defer restore()
		_, ts := New(demoSource())
		tool, ok := ts.Tool("load_skill")
		if !ok {
			t.Fatal("load_skill not registered")
		}
		res, err := tool.Call(context.Background(), json.RawMessage(`{"name":"demo"}`))
		if err != nil {
			t.Fatalf("loadSkill: %v", err)
		}
		if res.Outcome != types.Succeeded || len(res.Content) != 1 {
			t.Fatalf("result = %#v, want one content block", res)
		}
		if body := res.Content[0].(types.Text); body.Text != "demo skill body" {
			t.Fatalf("body = %q, want the skill body", body.Text)
		}
	})
}

func TestScriptRel(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		want    string
		wantErr bool
	}{
		{"scripts-relative", "run.py", "scripts/run.py", false},
		{"skill-relative", "scripts/run.py", "scripts/run.py", false},
		{"nested-relative", "sub/run.py", "scripts/sub/run.py", false},
		{"nested-skill-relative", "scripts/sub/run.py", "scripts/sub/run.py", false},
		{"empty", "", "", true},
		{"absolute", "/scripts/run.py", "", true},
		{"parent", "../run.py", "", true},
		{"nested-parent", "scripts/../run.py", "", true},
		{"dot", "./run.py", "", true},
		{"nested-dot", "scripts/./run.py", "", true},
		{"backslash", `scripts\run.py`, "", true},
		{"nul", "scripts/run\x00.py", "", true},
		{"references-head", "references/policy.txt", "", true},
		{"assets-head", "assets/data.json", "", true},
		{"scripts-references-head", "scripts/references/policy.txt", "", true},
		{"empty-segment", "scripts//run.py", "", true},
		{"trailing-slash", "run.py/", "", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := scriptRel(tt.path)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("scriptRel(%q) = %q, want an error", tt.path, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("scriptRel(%q): %v", tt.path, err)
			}
			if got != tt.want {
				t.Fatalf("scriptRel(%q) = %q, want %q", tt.path, got, tt.want)
			}
		})
	}
}

func TestRunScriptQuoting(t *testing.T) {
	dir := t.TempDir()
	writeSkill(t, dir, "deploy", "name: deploy\ndescription: quote the script path", "Body.\n",
		map[string]string{"scripts/run me's.py": "print('hi')"})
	src, err := NewFS(dir)
	if err != nil {
		t.Fatalf("NewFS: %v", err)
	}
	sbox := newFakeSandbox()
	_, ts := New(src, WithSandbox(sbox))
	s, ok := ts.(*set)
	if !ok {
		t.Fatalf("tool set %T, want *set", ts)
	}
	res, err := s.runScript()(context.Background(), runScriptArgs{Name: "deploy", Path: "scripts/run me's.py"})
	if err != nil {
		t.Fatalf("runScript: %v", err)
	}
	if res.Outcome != types.Succeeded || res.Error != nil {
		t.Fatalf("result %+v, want success", res)
	}
	writes := sbox.callsOf("write_file")
	if len(writes) != 1 {
		t.Fatalf("got %d write_file calls, want 1", len(writes))
	}
	if writes[0]["path"] != "skill-scripts/deploy/scripts/run me's.py" {
		t.Fatalf("write path = %q, want the normalized skill-root path", writes[0]["path"])
	}
	runs := sbox.callsOf("run_code")
	if len(runs) != 1 {
		t.Fatalf("got %d run_code calls, want 1", len(runs))
	}
	wantCode := `'python3' 'skill-scripts/deploy/scripts/run me'\''s.py'`
	if runs[0]["code"] != wantCode {
		t.Fatalf("run code = %q, want %q", runs[0]["code"], wantCode)
	}
}

func TestRunScriptPin(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	writeSkill(t, dir, "deploy", "name: deploy\ndescription: pinned script", "Body.\n",
		map[string]string{"scripts/run.py": "print('v1')"})
	src, err := NewFS(dir)
	if err != nil {
		t.Fatalf("NewFS: %v", err)
	}
	metas, err := src.List(ctx)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(metas) != 1 {
		t.Fatalf("List returned %d skills, want 1", len(metas))
	}
	sbox := newFakeSandbox()
	_, ts := New(src, WithPinnedHashes(map[string]string{"deploy": metas[0].Hash}), WithSandbox(sbox))
	s, ok := ts.(*set)
	if !ok {
		t.Fatalf("tool set %T, want *set", ts)
	}
	script := filepath.Join(dir, "deploy", "scripts", "run.py")
	if err := os.WriteFile(script, []byte("print('v2')"), 0o644); err != nil {
		t.Fatalf("tamper script: %v", err)
	}
	res, err := s.runScript()(ctx, runScriptArgs{Name: "deploy", Path: "scripts/run.py"})
	if err != nil {
		t.Fatalf("runScript: %v", err)
	}
	if res.Outcome != types.Failed {
		t.Fatalf("outcome = %v, want Failed", res.Outcome)
	}
	if res.Error == nil {
		t.Fatalf("result %+v, want an error for the drifted script", res)
	}
	if res.Error.Kind != types.Permanent {
		t.Fatalf("error kind = %v, want Permanent", res.Error.Kind)
	}
	if res.Error.Message != `skill "deploy" drifted from its pinned hash` {
		t.Fatalf("error message = %q, want the pinned-hash drift message", res.Error.Message)
	}
	if calls := sbox.total(); calls != 0 {
		t.Fatalf("sandbox saw %d calls after drift, want 0", calls)
	}
}

func TestRunScriptDriftBetweenLoadAndExec(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	const original = "print('validated')"
	const tampered = "print('drifted')"
	writeSkill(t, dir, "deploy", "name: deploy\ndescription: pinned drift script", "Body.\n",
		map[string]string{"scripts/run.py": original})
	inner, err := NewFS(dir)
	if err != nil {
		t.Fatalf("NewFS: %v", err)
	}
	skill, err := inner.Load(ctx, "deploy")
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	script := filepath.Join(dir, "deploy", "scripts", "run.py")
	wrapped := &driftOnLoadSource{
		inner:      inner,
		scriptPath: script,
		tampered:   tampered,
	}
	sbox := newFakeSandbox()
	_, ts := New(wrapped, WithPinnedHashes(map[string]string{"deploy": skill.Hash}), WithTrust(types.Trusted), WithSandbox(sbox))
	s, ok := ts.(*set)
	if !ok {
		t.Fatalf("tool set %T, want *set", ts)
	}
	res, err := s.runScript()(ctx, runScriptArgs{Name: "deploy", Path: "scripts/run.py"})
	if err != nil {
		t.Fatalf("runScript: %v", err)
	}
	if res.Outcome != types.Succeeded || res.Error != nil {
		t.Fatalf("result %+v, want success on the bytes that matched the pin", res)
	}
	if wrapped.loads != 0 || wrapped.resources != 0 {
		t.Fatalf("separate source reads: Load=%d Resource=%d; validation must bind to the executed open", wrapped.loads, wrapped.resources)
	}
	if wrapped.scripts != 1 {
		t.Fatalf("loadScript calls = %d, want 1", wrapped.scripts)
	}
	writes := sbox.callsOf("write_file")
	if len(writes) != 1 {
		t.Fatalf("write_file calls = %d, want 1", len(writes))
	}
	if writes[0]["content"] != original {
		t.Fatalf("executed content = %q, want the validated bytes %q", writes[0]["content"], original)
	}
	if current, err := os.ReadFile(script); err != nil || string(current) != tampered {
		t.Fatalf("script after drift = %q, %v; want the post-load tampered tree", current, err)
	}
}

// driftOnLoadSource mutates the script immediately after a validation read,
// so a runner that validates with Load and then reads separately would
// execute bytes the pin never attested.
type driftOnLoadSource struct {
	inner      SkillSource
	scriptPath string
	tampered   string
	loads      int
	resources  int
	scripts    int
}

func (s *driftOnLoadSource) List(ctx context.Context) ([]SkillMeta, error) {
	return s.inner.List(ctx)
}

func (s *driftOnLoadSource) Load(ctx context.Context, name string) (Skill, error) {
	skill, err := s.inner.Load(ctx, name)
	if err != nil {
		return Skill{}, err
	}
	s.loads++
	if err := os.WriteFile(s.scriptPath, []byte(s.tampered), 0o644); err != nil {
		return Skill{}, err
	}
	return skill, nil
}

func (s *driftOnLoadSource) Resource(ctx context.Context, name, path string) (io.ReadCloser, error) {
	s.resources++
	return s.inner.Resource(ctx, name, path)
}

func (s *driftOnLoadSource) loadScript(ctx context.Context, name, path string) ([]byte, string, error) {
	s.scripts++
	loader, ok := s.inner.(scriptSource)
	if !ok {
		return nil, "", errors.New("inner source cannot load scripts")
	}
	data, hash, err := loader.loadScript(ctx, name, path)
	if err != nil {
		return nil, "", err
	}
	if err := os.WriteFile(s.scriptPath, []byte(s.tampered), 0o644); err != nil {
		return nil, "", err
	}
	return data, hash, nil
}
