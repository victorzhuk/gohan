package gohan

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	"github.com/victorzhuk/gohan/core/flowdef"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/types"
)

// DefinitionSource carries one flow definition into Build: either Def
// already parsed, or Parser with Src for Build to parse. Setting both
// forms, or neither, fails Build.
type DefinitionSource struct {
	Parser flowdef.DefinitionParser
	Src    []byte
	Def    flowdef.Definition
}

// CompiledDefinition is what a DefinitionCompiler produces for one
// admitted definition: a runtime constructor and the flow to drive.
type CompiledDefinition struct {
	NewRuntime func() runtime.Runtime
	Flow       Flow[flowdef.Data, flowdef.Data]
}

// DefinitionCompiler compiles one admitted definition. Build calls it for
// every admitted version once the admission checks pass.
type DefinitionCompiler func(s *Stack, def flowdef.Definition) (CompiledDefinition, error)

// WithDefinitions registers flow definitions for admission at Build.
func WithDefinitions(sources ...DefinitionSource) Option {
	return func(c *config) error {
		c.definitions = append(c.definitions, sources...)
		return nil
	}
}

// WithDefinitionCompiler binds the compiler admitted definitions compile
// with. A build that registers definitions without one fails.
func WithDefinitionCompiler(compiler DefinitionCompiler) Option {
	return func(c *config) error {
		c.definitionCompiler = compiler
		return nil
	}
}

// WithExprLang admits the expression language definition expressions
// resolve with. A language without the Deterministic and StepLimit
// capabilities fails Build.
func WithExprLang(l flowdef.ExprLang) Option {
	return func(c *config) error {
		c.exprLang = l
		return nil
	}
}

// WithExprEnv names the variables and functions definition expressions
// resolve against.
func WithExprEnv(env flowdef.ExprEnv) Option {
	return func(c *config) error {
		c.exprEnv = env
		return nil
	}
}

// WithExprBudget bounds definition expressions at compile and at
// evaluation: the static cost must fit at Build, and compiled definitions
// evaluate under the steps and duration fields.
func WithExprBudget(b flowdef.ExprBudget) Option {
	return func(c *config) error {
		c.exprBudget = b
		return nil
	}
}

// WithSchemas registers the named schemas definition call steps resolve
// their in and out contracts through.
func WithSchemas(schemas map[string]json.RawMessage) Option {
	return func(c *config) error {
		c.schemas = schemas
		return nil
	}
}

// WithScriptLang registers a language for the script role. Core admits no
// script role, so a build that sets one fails.
func WithScriptLang(l flowdef.Lang) Option {
	return func(c *config) error {
		c.scriptLang = l
		return nil
	}
}

// resolvedDefinition holds every admitted version of one definition name;
// current names the version the last admitted source carried.
type resolvedDefinition struct {
	current  string
	versions map[string]*compiledVersion
}

// compiledVersion is one admitted definition and its canonical identity.
type compiledVersion struct {
	def       flowdef.Definition
	canonical []byte
	hash      string
	rt        CompiledDefinition
}

// admittedDefinition is one parsed source pending the admission checks.
type admittedDefinition struct {
	def       flowdef.Definition
	canonical []byte
	hash      string
}

// DefinitionFlow returns the compiled flow of the definition's current
// version, or false when no such definition is admitted.
func (s *Stack) DefinitionFlow(name string) (Flow[flowdef.Data, flowdef.Data], bool) {
	resolved, ok := s.definitions[name]
	if !ok {
		return nil, false
	}
	compiled, ok := resolved.versions[resolved.current]
	if !ok {
		return nil, false
	}
	return compiled.rt.Flow, true
}

// definitionRuntime returns the runtime factory of the definition's named
// version; an empty version resolves to the current one, and an unknown
// name or version returns false.
func (s *Stack) definitionRuntime(name, version string) (func() runtime.Runtime, bool) {
	resolved, ok := s.definitions[name]
	if !ok {
		return nil, false
	}
	if version == "" {
		version = resolved.current
	}
	compiled, ok := resolved.versions[version]
	if !ok {
		return nil, false
	}
	return compiled.rt.NewRuntime, true
}

// pinnedRuntime resolves the runtime factory a definition's pinned
// version selects: a flow that is no definition keeps registered, and a
// version Build never admitted refuses.
func (s *Stack) pinnedRuntime(name, version string, registered func() runtime.Runtime) (func() runtime.Runtime, error) {
	if _, isDef := s.definitions[name]; !isDef {
		return registered, nil
	}
	factory, ok := s.definitionRuntime(name, version)
	if !ok {
		return nil, fmt.Errorf("%w: definition %q version %q is not registered", types.ErrCheckpointIncompatible, name, version)
	}
	return factory, nil
}

// DefinitionVersion returns the version retained as the definition's
// current one, or false when no such definition is admitted.
func (s *Stack) DefinitionVersion(name string) (string, bool) {
	resolved, ok := s.definitions[name]
	if !ok {
		return "", false
	}
	return resolved.current, true
}

// admitDefinitions runs definition admission after native and foreign
// resolution: language admission, parse, structural validation, name
// collisions, call resolution, schema compatibility and expression
// coverage, then compilation of every admitted version with the bound
// compiler, retention of every version on the stack and registration of
// every definition under its current version through the foreign path.
func (s *Stack) admitDefinitions(cfg *config, profiles map[string]types.ModelProfile) error {
	if cfg.scriptLang != nil {
		return fmt.Errorf("%w: script role", types.ErrLangNotAdmitted)
	}
	if cfg.exprLang != nil {
		want := flowdef.Deterministic | flowdef.StepLimit
		if cfg.exprLang.Capabilities()&want != want {
			return fmt.Errorf("%w: %s", types.ErrLangNotAdmitted, cfg.exprLang.Name())
		}
	}
	if len(cfg.definitions) == 0 {
		return nil
	}

	flows := make(map[string]struct{}, len(cfg.native)+len(cfg.foreign))
	tools := make(map[string]struct{})
	for _, spec := range cfg.native {
		flows[spec.Request.Name] = struct{}{}
		for _, tool := range spec.Tools {
			tools[tool.Spec().Name] = struct{}{}
		}
	}
	for _, spec := range cfg.foreign {
		flows[spec.Request.Name] = struct{}{}
		for _, tool := range spec.Tools {
			tools[tool.Spec().Name] = struct{}{}
		}
	}
	models := make(map[string]struct{}, len(profiles))
	for name := range profiles {
		models[name] = struct{}{}
	}

	defNames := make(map[string]struct{}, len(cfg.definitions))
	versions := make(map[string]map[string]struct{}, len(cfg.definitions))
	admitted := make([]admittedDefinition, len(cfg.definitions))
	for i, src := range cfg.definitions {
		def, carried, err := parseDefinitionSource(i, src)
		if err != nil {
			return err
		}
		if err := flowdef.Validate(def); err != nil {
			return err
		}
		if _, used := flows[def.Name]; used {
			return fmt.Errorf("flow %q: already registered", def.Name)
		}
		seen := versions[def.Name]
		if seen == nil {
			seen = make(map[string]struct{})
			versions[def.Name] = seen
			defNames[def.Name] = struct{}{}
		}
		if _, dup := seen[def.Version]; dup {
			return fmt.Errorf("definition %q version %q: already registered", def.Name, def.Version)
		}
		seen[def.Version] = struct{}{}
		canonical, err := flowdef.CanonicalJSON(def)
		if err != nil {
			return err
		}
		if carried {
			owned, err := flowdef.DecodeJSON(canonical)
			if err != nil {
				return fmt.Errorf("definition %q: canonical decode: %w", def.Name, err)
			}
			def = owned
		}
		sum := sha256.Sum256(canonical)
		admitted[i] = admittedDefinition{
			def:       def,
			canonical: canonical,
			hash:      hex.EncodeToString(sum[:]),
		}
	}

	checker := definitionChecker{
		defs:        defNames,
		tools:       tools,
		models:      models,
		schemas:     cfg.schemas,
		hasExprLang: cfg.exprLang != nil,
	}
	for _, a := range admitted {
		if err := checker.body(a.def.Name, a.def.Steps); err != nil {
			return err
		}
		if a.def.Version == "" {
			return fmt.Errorf("definition %q: version is empty", a.def.Name)
		}
	}
	if err := checkCallCycles(admitted); err != nil {
		return err
	}
	if cfg.definitionCompiler == nil {
		return fmt.Errorf("definition %q: no definition compiler bound", admitted[0].def.Name)
	}

	s.definitions = make(map[string]*resolvedDefinition, len(admitted))
	for _, a := range admitted {
		resolved, ok := s.definitions[a.def.Name]
		if !ok {
			resolved = &resolvedDefinition{versions: make(map[string]*compiledVersion)}
			s.definitions[a.def.Name] = resolved
		}
		rt, err := cfg.definitionCompiler(s, a.def)
		if err != nil {
			return fmt.Errorf("definition %q version %q: compile: %w", a.def.Name, a.def.Version, err)
		}
		resolved.versions[a.def.Version] = &compiledVersion{
			def:       a.def,
			canonical: a.canonical,
			hash:      a.hash,
			rt:        rt,
		}
		resolved.current = a.def.Version
	}
	return s.registerDefinitionFlows(cfg, profiles, admitted)
}

// registerDefinitionFlows registers every admitted definition under its
// current version through the foreign path, so a definition's flow resolves
// with the same model, strategy, fidelity and chain governance a native
// definition gets. The flow declares the tools its call-tool steps name and
// the profile its call-model steps run on.
func (s *Stack) registerDefinitionFlows(cfg *config, profiles map[string]types.ModelProfile, admitted []admittedDefinition) error {
	registered := make(map[string]types.Tool)
	for _, spec := range cfg.native {
		for _, tool := range spec.Tools {
			registered[tool.Spec().Name] = tool
		}
	}
	for _, spec := range cfg.foreign {
		for _, tool := range spec.Tools {
			registered[tool.Spec().Name] = tool
		}
	}
	specs := make([]ForeignSpec, 0, len(admitted))
	seen := make(map[string]struct{}, len(admitted))
	for _, a := range admitted {
		if _, dup := seen[a.def.Name]; dup {
			continue
		}
		seen[a.def.Name] = struct{}{}
		tools, profile, err := definitionEndpoints(a.def.Name, admitted, registered)
		if err != nil {
			return err
		}
		if profile == "" {
			profile = s.titleProfile
		}
		if profile == "" {
			// Compatibility exception: a definition with no explicit
			// profile keeps the implicit cheapest-profile selection even
			// when no hook is installed and titling is disabled, so a
			// bare build does not silently change a definition's
			// execution model. The title rule itself lives in
			// std/flow.TitleProfile.
			profile = cheapestProfile(profiles)
			if profile == "" {
				return fmt.Errorf("definition %q: no model profile is configured", a.def.Name)
			}
		}
		resolved := s.definitions[a.def.Name]
		reqTools := make([]types.ToolSpec, len(tools))
		for i, tool := range tools {
			reqTools[i] = tool.Spec()
		}
		specs = append(specs, ForeignSpec{
			Request: FlowRequest{Name: a.def.Name, Tools: reqTools},
			Profile: profile,
			Tools:   tools,
			Assemble: func(_ context.Context, in types.AssembleInput) (types.ModelRequest, error) {
				msgs := make([]types.Message, 0, len(in.History)+len(in.Input))
				msgs = append(msgs, in.History...)
				msgs = append(msgs, in.Input...)
				return types.ModelRequest{Messages: msgs, Tools: in.Tools}, nil
			},
			NewRuntime: resolved.versions[resolved.current].rt.NewRuntime,
		})
	}
	return s.resolveForeign(specs, profiles, cfg.redactor, cfg.redactionPolicy)
}

// cheapestProfile names the profile with the lowest uncached input and
// output price, ties going to the lexicographically smaller name. It
// survives only as the definition fallback's compatibility exception above;
// the title rule itself lives in std/flow.TitleProfile.
func cheapestProfile(profiles map[string]types.ModelProfile) string {
	best := ""
	var bestCost float64
	for name, p := range profiles {
		cost := p.Pricing.Input + p.Pricing.Output
		if best == "" || cost < bestCost || (cost == bestCost && name < best) {
			best, bestCost = name, cost
		}
	}
	return best
}

// definitionEndpoints walks every admitted version of one definition and
// every definition reachable through its call-flow steps and returns the
// union of the tools those call-tool steps name, deduped by name, and the
// first root call-model profile named in source order.
func definitionEndpoints(name string, admitted []admittedDefinition, registered map[string]types.Tool) ([]types.Tool, string, error) {
	var tools []types.Tool
	profile := ""
	seen := make(map[string]struct{})
	seenDefs := make(map[string]struct{})
	var walkDef func(defName string, root bool) error
	walkDef = func(defName string, root bool) error {
		if _, dup := seenDefs[defName]; dup {
			return nil
		}
		seenDefs[defName] = struct{}{}
		for _, a := range admitted {
			if a.def.Name != defName {
				continue
			}
			var walk func(steps []flowdef.Step) error
			walk = func(steps []flowdef.Step) error {
				for i := range steps {
					st := steps[i]
					if st.Call != nil {
						switch st.Call.Kind {
						case flowdef.CallFlow:
							if err := walkDef(st.Call.Name, false); err != nil {
								return err
							}
						case flowdef.CallTool:
							if _, dup := seen[st.Call.Name]; !dup {
								seen[st.Call.Name] = struct{}{}
								tool, ok := registered[st.Call.Name]
								if !ok {
									return fmt.Errorf("definition %q step %q: tool %q is not registered", defName, st.ID, st.Call.Name)
								}
								tools = append(tools, tool)
							}
						case flowdef.CallModel:
							if root && profile == "" {
								profile = st.Call.Name
							}
						}
					}
					for _, inner := range stepBodies(st) {
						if err := walk(inner); err != nil {
							return err
						}
					}
				}
				return nil
			}
			if err := walk(a.def.Steps); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walkDef(name, true); err != nil {
		return nil, "", err
	}
	return tools, profile, nil
}

// checkCallCycles rejects a cyclic CallFlow graph across the admitted
// definitions before any step executes.
func checkCallCycles(admitted []admittedDefinition) error {
	edges := make(map[string][]string, len(admitted))
	for _, a := range admitted {
		var walk func(steps []flowdef.Step)
		walk = func(steps []flowdef.Step) {
			for i := range steps {
				if st := steps[i]; st.Call != nil && st.Call.Kind == flowdef.CallFlow {
					edges[a.def.Name] = append(edges[a.def.Name], st.Call.Name)
				}
				for _, inner := range stepBodies(steps[i]) {
					walk(inner)
				}
			}
		}
		walk(a.def.Steps)
	}
	state := make(map[string]int, len(edges))
	var visit func(name string) error
	visit = func(name string) error {
		switch state[name] {
		case 1:
			return fmt.Errorf("definition %q: call flow cycle", name)
		case 2:
			return nil
		}
		state[name] = 1
		for _, next := range edges[name] {
			if err := visit(next); err != nil {
				return err
			}
		}
		state[name] = 2
		return nil
	}
	for name := range edges {
		if err := visit(name); err != nil {
			return err
		}
	}
	return nil
}

// parseDefinitionSource resolves one source to a definition: a carried
// definition wins, otherwise the parser parses the source bytes. carried
// reports that the value came from the caller, so admission decodes an
// owned copy from the canonical encoding.
func parseDefinitionSource(i int, src DefinitionSource) (flowdef.Definition, bool, error) {
	hasDef := src.Def.Name != "" || src.Def.Version != "" || len(src.Def.Steps) > 0
	hasSrc := src.Parser != nil || len(src.Src) > 0
	switch {
	case hasDef && hasSrc:
		return flowdef.Definition{}, false, fmt.Errorf("definition %q: source carries both a parsed definition and parser source", src.Def.Name)
	case !hasDef && !hasSrc:
		return flowdef.Definition{}, false, fmt.Errorf("definition source %d: carries neither a parsed definition nor parser source", i)
	case !hasDef:
		if src.Parser == nil {
			return flowdef.Definition{}, false, fmt.Errorf("definition source %d: no parser", i)
		}
		parsed, err := src.Parser.Parse(src.Src)
		return parsed, false, err
	default:
		return src.Def, true, nil
	}
}

// definitionChecker carries the resolution sets one definition's steps
// resolve against during admission.
type definitionChecker struct {
	defs        map[string]struct{}
	tools       map[string]struct{}
	models      map[string]struct{}
	schemas     map[string]json.RawMessage
	hasExprLang bool
}

// body walks one body: call resolution, per-step schema resolution,
// adjacent schema compatibility and expression coverage, recursing into
// every nested body.
func (c definitionChecker) body(defName string, steps []flowdef.Step) error {
	var prevCall bool
	var prevOut []byte
	for i := range steps {
		st := steps[i]
		if !c.hasExprLang && stepExpr(st) != "" {
			return fmt.Errorf("definition %q: step %q: expression needs an expression language", defName, st.ID)
		}
		curCall := false
		var curOut []byte
		if st.Call != nil {
			if err := c.call(defName, st.ID, st.Call); err != nil {
				return err
			}
			inDoc, err := c.schemaDoc(defName, st.ID, "in", st.Call.In)
			if err != nil {
				return err
			}
			outDoc, err := c.schemaDoc(defName, st.ID, "out", st.Call.Out)
			if err != nil {
				return err
			}
			curCall, curOut = true, outDoc
			if prevCall && prevOut != nil && inDoc != nil && !bytes.Equal(prevOut, inDoc) {
				return fmt.Errorf("definition %q: step %q out does not match step %q in", defName, steps[i-1].ID, st.ID)
			}
		}
		prevCall, prevOut = curCall, curOut
		for _, inner := range stepBodies(st) {
			if err := c.body(defName, inner); err != nil {
				return err
			}
		}
	}
	return nil
}

// call resolves one call step against the set its kind names.
func (c definitionChecker) call(defName, stepID string, call *flowdef.CallStep) error {
	var pool map[string]struct{}
	switch call.Kind {
	case flowdef.CallFlow:
		pool = c.defs
	case flowdef.CallTool:
		pool = c.tools
	case flowdef.CallModel:
		pool = c.models
	}
	if _, ok := pool[call.Name]; !ok {
		return fmt.Errorf("definition %q: step %q: call %q %q is not registered", defName, stepID, call.Kind, call.Name)
	}
	return nil
}

// schemaDoc resolves one schema to its canonical form and whether it is
// constrained. A named schema resolves through the registry; an inline
// doc is already valid JSON, validated by flowdef.Validate. Decoding and
// re-encoding sorts object keys, so canonically equal docs compare equal.
func (c definitionChecker) schemaDoc(defName, stepID, field string, sc flowdef.Schema) ([]byte, error) {
	var doc []byte
	switch {
	case sc.Name != "":
		raw, ok := c.schemas[sc.Name]
		if !ok {
			return nil, fmt.Errorf("definition %q: step %q: schema %q is not registered", defName, stepID, sc.Name)
		}
		doc = raw
	case len(sc.Doc) > 0:
		doc = sc.Doc
	default:
		return nil, nil
	}
	var v any
	if err := json.Unmarshal(doc, &v); err != nil {
		return nil, fmt.Errorf("definition %q: step %q: call %s doc: %w", defName, stepID, field, err)
	}
	canonical, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("definition %q: step %q: call %s doc: %w", defName, stepID, field, err)
	}
	return canonical, nil
}

// stepExpr returns the first expression the step carries, if any.
func stepExpr(s flowdef.Step) string {
	switch {
	case s.Input != "":
		return s.Input
	case s.Output != "":
		return s.Output
	case s.Switch != nil && s.Switch.Expr != "":
		return s.Switch.Expr
	case s.Set != nil && s.Set.Expr != "":
		return s.Set.Expr
	}
	return ""
}

// stepBodies returns the nested bodies one step recurses into.
func stepBodies(s flowdef.Step) [][]flowdef.Step {
	var bodies [][]flowdef.Step
	if len(s.Do) > 0 {
		bodies = append(bodies, s.Do)
	}
	if s.For != nil {
		bodies = append(bodies, s.For.Body)
	}
	if s.Fork != nil {
		bodies = append(bodies, s.Fork.Body)
	}
	if s.Switch != nil {
		for _, c := range s.Switch.Cases {
			bodies = append(bodies, c.Body)
		}
	}
	if s.Try != nil {
		bodies = append(bodies, s.Try.Body, s.Try.Catch)
	}
	return bodies
}
