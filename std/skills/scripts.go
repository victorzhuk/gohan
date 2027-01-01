package skills

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/sandbox"
)

type runScriptArgs struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

type scriptSource interface {
	loadScript(ctx context.Context, name, path string) ([]byte, string, error)
}

// runScriptTool builds the sandbox-backed script runner with the effect
// the sandbox's run_code declares. A sandbox set without run_code still
// registers the tool under the default side effect; Call then reports
// the missing tool permanently, like a missing write_file.
func (s *set) runScriptTool() types.Tool {
	effect := types.SideEffect
	if runTool, ok := sandboxTool(s.cfg.sandbox, "run_code"); ok {
		effect = runTool.Spec().Effect
	}
	tool, err := gohan.NewTool("run_skill_script",
		"Run one script bundled with a trusted skill inside the sandbox.",
		s.runScript(),
		gohan.WithEffect(effect))
	if err != nil {
		panic(fmt.Sprintf("skills: run_skill_script: %v", err))
	}
	return tool
}

// runScript gates on trust before any sandbox call: the registration and
// the available skill itself must both be trusted, so an untrusted or
// unknown skill is instructions-only and its scripts never execute.
func (s *set) runScript() func(context.Context, runScriptArgs) (types.ToolResult, error) {
	return func(ctx context.Context, a runScriptArgs) (types.ToolResult, error) {
		meta, ok := s.available(a.Name)
		trusted := ok && s.trust() == types.Trusted && (s.cfg.trustSet || meta.Trust == types.Trusted)
		if !trusted {
			return s.rejectScript(ctx, a.Name)
		}
		rel, err := scriptRel(a.Path)
		if err != nil {
			return types.ToolResult{}, err
		}
		var data []byte
		if pin, pinned := s.cfg.pinned[a.Name]; pinned {
			loader, ok := s.src.(scriptSource)
			if !ok {
				return types.ToolResult{}, fmt.Errorf("skill script %s/%s: source cannot bind validation to executed bytes", a.Name, a.Path)
			}
			loaded, hash, loadErr := loader.loadScript(ctx, a.Name, rel)
			if loadErr != nil {
				return types.ToolResult{}, fmt.Errorf("skill script %s/%s: %w", a.Name, a.Path, loadErr)
			}
			if hash != pin {
				return types.ToolResult{Outcome: types.Failed, Error: &types.ToolError{
					Kind:    types.Permanent,
					Message: fmt.Sprintf("skill %q drifted from its pinned hash", a.Name),
				}}, nil
			}
			data = loaded
		} else {
			rc, err := s.src.Resource(ctx, a.Name, rel)
			if err != nil {
				return types.ToolResult{}, fmt.Errorf("skill script %s/%s: %w", a.Name, a.Path, err)
			}
			var readErr error
			data, readErr = readBounded(rc, maxResourceBytes)
			closeErr := rc.Close()
			if readErr != nil {
				return types.ToolResult{}, fmt.Errorf("skill script %s/%s: %w", a.Name, a.Path, readErr)
			}
			if closeErr != nil {
				return types.ToolResult{}, fmt.Errorf("skill script %s/%s: %w", a.Name, a.Path, closeErr)
			}
		}

		writeTool, ok := sandboxTool(s.cfg.sandbox, "write_file")
		if !ok {
			return missingSandboxTool(a.Name, a.Path, "write_file")
		}
		wsPath := "skill-scripts/" + a.Name + "/" + rel
		args, _ := json.Marshal(map[string]string{"path": wsPath, "content": string(data)})
		res, err := writeTool.Call(ctx, args)
		if err != nil {
			return types.ToolResult{}, fmt.Errorf("skill script %s/%s: %w", a.Name, a.Path, err)
		}
		if res.Error != nil {
			return res, nil
		}

		runTool, ok := sandboxTool(s.cfg.sandbox, "run_code")
		if !ok {
			return missingSandboxTool(a.Name, a.Path, "run_code")
		}
		code, _ := json.Marshal(map[string]string{"code": shellQuote(interpreter(rel)) + " " + shellQuote(wsPath)})
		res, err = runTool.Call(ctx, code)
		if err != nil {
			return types.ToolResult{}, fmt.Errorf("skill script %s/%s: %w", a.Name, a.Path, err)
		}
		return res, nil
	}
}

// rejectScript counts the refusal once per name and answers the model;
// the skill source is never touched and no sandbox call happens.
func (s *set) rejectScript(ctx context.Context, name string) (types.ToolResult, error) {
	if tel := types.TelemetryFrom(ctx); tel != nil {
		s.mu.Lock()
		first := s.countOnceLocked("rejected:script:" + name)
		s.mu.Unlock()
		if first {
			tel.Count(ctx, metricSkillRejected, 1, types.String("reason", "script"))
		}
	}
	return types.ToolResult{Outcome: types.Failed, Error: &types.ToolError{
		Kind:    types.Permanent,
		Message: fmt.Sprintf("skill %q is untrusted: scripts are instructions-only", name),
	}}, nil
}

// scriptRel resolves the model path against the skill's scripts
// directory. The path may arrive scripts-relative ("run.py") or in the
// skill-relative form the Resources listing shows ("scripts/run.py");
// both normalize to a skill-root-relative path under scripts/, so
// reference and asset locations and any parent segment are refused
// before the source sees the path.
func scriptRel(path string) (string, error) {
	const refused = "skill script path %q escapes the skill scripts directory"
	if path == "" || filepath.IsAbs(path) || strings.ContainsAny(path, "\\\x00") {
		return "", fmt.Errorf(refused, path)
	}
	rel := strings.TrimPrefix(path, "scripts/")
	segments := strings.Split(rel, "/")
	for _, seg := range segments {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf(refused, path)
		}
	}
	switch segments[0] {
	case "references", "assets":
		return "", fmt.Errorf(refused, path)
	}
	return "scripts/" + rel, nil
}

// shellQuote wraps an argument in POSIX single quotes so the sandbox
// shell treats it as one literal word.
func shellQuote(arg string) string {
	return "'" + strings.ReplaceAll(arg, "'", `'\''`) + "'"
}

// interpreter picks the sandbox runner from the script suffix.
func interpreter(rel string) string {
	if filepath.Ext(rel) == ".py" {
		return "python3"
	}
	return "sh"
}

// sandboxTool finds one tool of the sandbox set by name.
func sandboxTool(sb sandbox.ToolSet, name string) (types.Tool, bool) {
	for _, t := range sb.Tools() {
		if t.Spec().Name == name {
			return t, true
		}
	}
	return nil, false
}

// missingSandboxTool reports a sandbox set without one of the two tools
// the runner needs; permanent, because wiring cannot heal mid-run.
func missingSandboxTool(name, path, tool string) (types.ToolResult, error) {
	return types.ToolResult{Outcome: types.Failed, Error: &types.ToolError{
		Kind:    types.Permanent,
		Message: fmt.Sprintf("skill script %s/%s: sandbox tool %q not registered", name, path, tool),
	}}, nil
}
