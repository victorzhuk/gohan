// Package skills turns a SkillSource of SKILL.md procedural knowledge
// into one Build registration: a byte-stable catalog in the static
// context, guarded on-demand skill bodies, contained resource reads and
// trusted-only script execution.
package skills

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/guards"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/guard"
	"github.com/victorzhuk/gohan/std/outputs"
)

// newInjectionGuard is the tool-result guard for skill bodies. It is a
// variable so tests can inject verdicts at this boundary.
var newInjectionGuard guards.Guard = guard.NewInjectionGuard()

// SkillMeta is one catalog entry: identity, prompt-safe description,
// required-tool declaration, trust and the content hash a release
// manifest pins.
type SkillMeta struct {
	Name          string
	Description   string
	RequiredTools []string
	Trust         types.Trust
	Hash          string
}

// Skill is one loaded skill: its metadata, the SKILL.md body and the
// resource paths read_skill_resource serves.
type Skill struct {
	SkillMeta
	Body      string
	Resources []string
}

// SkillSource supplies the catalog and skill content. The filesystem
// source NewFS adapts a SKILL.md directory tree to it; any other
// implementation stays untrusted unless WithTrust says otherwise.
type SkillSource interface {
	List(ctx context.Context) ([]SkillMeta, error)
	Load(ctx context.Context, name string) (Skill, error)
	Resource(ctx context.Context, name, path string) (io.ReadCloser, error)
}

// set owns one registration: the source, the derived catalog state and
// the tools exposed to Build. All mutable state sits behind one mutex,
// because every run shares one Tool value.
type set struct {
	src      SkillSource
	cfg      config
	buildErr error
	tools    []types.Tool

	mu      sync.Mutex
	metas   map[string]SkillMeta // available catalog from the last successful refresh
	hashes  map[string]string    // name→hash of the available catalog
	counted map[string]bool      // metric dedupe keys
}

// New builds the skills registration from src: a static-slot catalog
// provider plus its tools. One eager refresh seeds the catalog, so
// Build's required-tool check and the release-manifest hashes read the
// available catalog before any run; a source that cannot list fails
// closed at run time.
func New(src SkillSource, opts ...Option) (gohan.ContextProvider, gohan.ToolSet) {
	var cfg config
	for _, opt := range opts {
		opt(&cfg)
	}
	s := &set{
		src:     src,
		cfg:     cfg,
		metas:   map[string]SkillMeta{},
		hashes:  map[string]string{},
		counted: map[string]bool{},
	}
	if src == nil {
		s.buildErr = fmt.Errorf("skills: nil source")
	} else {
		s.mu.Lock()
		err := s.refreshLocked(context.Background())
		s.mu.Unlock()
		if err != nil {
			s.buildErr = fmt.Errorf("skills: source list: %w", err)
		}
	}
	s.tools = []types.Tool{s.loadSkillTool(), s.readResourceTool()}
	if cfg.sandbox != nil {
		s.tools = append(s.tools, s.runScriptTool())
	}
	return s, s
}

// Tool returns the named registration tool.
func (s *set) Tool(name string) (types.Tool, bool) {
	for _, t := range s.tools {
		if t.Spec().Name == name {
			return t, true
		}
	}
	return nil, false
}

// Tools returns a copy of the tools in registration order.
func (s *set) Tools() []types.Tool {
	out := make([]types.Tool, len(s.tools))
	copy(out, s.tools)
	return out
}

// SkillHashes projects the available catalog's name→hash map for Build's
// release manifest. Always non-nil: an empty map means nothing available,
// not a missing registration.
func (s *set) SkillHashes() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string]string, len(s.hashes))
	for k, v := range s.hashes {
		out[k] = v
	}
	return out
}

// RequiredTools projects each available skill's tool declarations for
// Build's required-tools check; skills without requirements stay out.
func (s *set) RequiredTools() map[string][]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string][]string, len(s.metas))
	for name, meta := range s.metas {
		if len(meta.RequiredTools) == 0 {
			continue
		}
		tools := make([]string, len(meta.RequiredTools))
		copy(tools, meta.RequiredTools)
		out[name] = tools
	}
	return out
}

// trust resolves the registration's trust level. An explicit option
// wins; otherwise the filesystem source is trusted and any other source
// implementation is not.
func (s *set) trust() types.Trust {
	if s.cfg.trustSet {
		return s.cfg.trust
	}
	if _, ok := s.src.(*fsSource); ok {
		return types.Trusted
	}
	return types.Untrusted
}

// Wire converts the ToolSet New returned into the Build option that
// registers the catalog. Anything else is a wiring mistake worth
// stopping on, not an error to carry forward.
func Wire(set gohan.ToolSet) gohan.Option {
	ss, ok := set.(gohan.SkillSet)
	if !ok {
		panic("skills: Wire requires the set returned by New")
	}
	return gohan.WithSkillSet(ss)
}

type loadSkillArgs struct {
	Name string `json:"name"`
}

type readResourceArgs struct {
	Name string `json:"name"`
	Path string `json:"path"`
}

func (s *set) loadSkillTool() types.Tool {
	t, err := gohan.NewTool("load_skill",
		"Load one skill's full body by name. The catalog of available skills with their descriptions is listed in the context.",
		s.loadSkill,
		gohan.WithEffect(types.ReadOnly),
	)
	if err != nil {
		panic(fmt.Sprintf("skills: build load_skill tool: %v", err))
	}
	return t
}

func (s *set) readResourceTool() types.Tool {
	t, err := gohan.NewTool("read_skill_resource",
		"Read one file from a skill's resources: scripts, references or assets.",
		s.readResource,
		gohan.WithEffect(types.ReadOnly),
	)
	if err != nil {
		panic(fmt.Sprintf("skills: build read_skill_resource tool: %v", err))
	}
	return t
}

// loadSkill serves one skill body through the tool-result boundary: the
// body travels as a skill-named content block so history keeps a
// re-fetchable origin, past the injection guard, before it can reach the
// model.
func (s *set) loadSkill(ctx context.Context, a loadSkillArgs) (types.ToolResult, error) {
	meta, ok := s.available(a.Name)
	if !ok {
		return types.ToolResult{Outcome: types.Failed, Error: &types.ToolError{Kind: types.Permanent, Message: fmt.Sprintf("skill %q is not available", a.Name)}}, nil
	}
	skill, err := s.src.Load(ctx, a.Name)
	if err != nil {
		return types.ToolResult{}, fmt.Errorf("load skill %q: %w", a.Name, err)
	}
	// Load already hashed the tree: a body is served only while that hash
	// is the pin, so an edit between refresh and load never reaches the model.
	if pin, ok := s.cfg.pinned[a.Name]; ok && skill.Hash != pin {
		return types.ToolResult{Outcome: types.Failed, Error: &types.ToolError{Kind: types.Permanent, Message: fmt.Sprintf("skill %q drifted from its pinned hash", a.Name)}}, nil
	}
	origin := types.Origin{Kind: types.OriginTool, Name: "skill/" + a.Name}
	body := types.Text{BlockBase: types.BlockBase{Origin: origin}, Text: skill.Body}
	d, err := gohan.ConsultGuard(ctx, newInjectionGuard, guards.GuardInput{
		Stage:  types.StageToolResult,
		Blocks: []types.Block{body},
		Origin: origin,
	})
	if err != nil {
		return types.ToolResult{}, err
	}
	if guards.Undecided(d) {
		d.Value.Action = guards.Block
		d.Value.Reason = "undecided guard verdict"
	}
	var blocks []types.Block
	switch d.Value.Action {
	case guards.Block:
		return types.ToolResult{}, &types.GuardBlockedError{Stage: types.StageToolResult, Reason: d.Value.Reason}
	case guards.Rewrite:
		blocks = d.Value.Blocks
	default:
		blocks = []types.Block{body}
	}
	if tel := types.TelemetryFrom(ctx); tel != nil {
		tel.Count(ctx, "gohan.skill.loaded", 1, types.String("name", a.Name))
	}
	if audit, ok := gohan.AuditLogFrom(ctx); ok {
		s.appendSkillAudit(ctx, audit, meta, a.Name)
	}
	return types.ToolResult{Content: blocks, Outcome: types.Succeeded}, nil
}

// appendSkillAudit records the load in the decision trail. The trail is
// evidence, not a gate: an append failure warns and leaves the load
// standing rather than failing the tool call.
func (s *set) appendSkillAudit(ctx context.Context, audit stores.AuditLog, meta SkillMeta, name string) {
	ri, _ := types.RunInfoFrom(ctx)
	rec := stores.AuditRecord{
		Kind:         stores.AuditSkillLoaded,
		SessionID:    ri.SessionID,
		RunID:        ri.RunID,
		RootRunID:    ri.RootRunID,
		Flow:         ri.Flow,
		ReleaseID:    ri.ReleaseID,
		Subject:      ri.Principal.Subject,
		Tenant:       ri.Principal.Tenant,
		Tool:         "skill/" + name,
		Effect:       types.ReadOnly,
		ManifestHash: meta.Hash,
	}
	if err := audit.Append(ctx, rec); err != nil {
		slog.WarnContext(ctx, "skill audit append", "skill", name, "error", err)
	}
}

// readResource serves one contained skill file through the output
// boundary, so oversized payloads spill into the store instead of
// history.
func (s *set) readResource(ctx context.Context, a readResourceArgs) (types.ToolResult, error) {
	if _, ok := s.available(a.Name); !ok {
		return types.ToolResult{Outcome: types.Failed, Error: &types.ToolError{Kind: types.Permanent, Message: fmt.Sprintf("skill %q is not available", a.Name)}}, nil
	}
	if resourceEscapes(a.Path) {
		return types.ToolResult{}, fmt.Errorf("skill resource path %q escapes the skill directory", a.Path)
	}
	rc, err := s.src.Resource(ctx, a.Name, a.Path)
	if err != nil {
		return types.ToolResult{}, fmt.Errorf("read skill resource %q/%q: %w", a.Name, a.Path, err)
	}
	data, readErr := readBounded(rc, maxResourceBytes)
	closeErr := rc.Close()
	if readErr != nil {
		return types.ToolResult{}, fmt.Errorf("read skill resource %q/%q: %w", a.Name, a.Path, readErr)
	}
	if closeErr != nil {
		return types.ToolResult{}, fmt.Errorf("read skill resource %q/%q: %w", a.Name, a.Path, closeErr)
	}
	ri, _ := types.RunInfoFrom(ctx)
	blocks, ref, err := outputs.StoreOutput(ctx, outputs.OutputStoreParams{
		Store:  s.cfg.store,
		Run:    ri,
		Tool:   "read_skill_resource",
		Max:    s.cfg.maxOutput,
		Stream: a.Path,
		Data:   data,
		Tel:    types.TelemetryFrom(ctx),
	})
	if err != nil {
		return types.ToolResult{}, fmt.Errorf("read skill resource %q/%q: %w", a.Name, a.Path, err)
	}
	if tel := types.TelemetryFrom(ctx); tel != nil {
		tel.Count(ctx, "gohan.skill.resource_reads", 1)
	}
	return types.ToolResult{Content: blocks, Ref: ref, Outcome: types.Succeeded}, nil
}

// resourceEscapes rejects paths that leave the skill directory:
// absolute paths and any ".." segment.
func resourceEscapes(path string) bool {
	if filepath.IsAbs(path) {
		return true
	}
	for _, seg := range strings.Split(filepath.ToSlash(path), "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}
