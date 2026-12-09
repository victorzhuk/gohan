package gohan

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/victorzhuk/gohan/core/chains"
	"github.com/victorzhuk/gohan/core/flowdef"
	"github.com/victorzhuk/gohan/core/guards"
	"github.com/victorzhuk/gohan/core/permission"
	"github.com/victorzhuk/gohan/core/runtime"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// Option adjusts Build. Every option takes a floor type or interface: the
// driver never imports std, so the caller passes the std policy value.
type Option func(*config) error

// DefaultSunsetNoticeWindow is the compatibility mirror of the std policy
// value std.SunsetNoticeWindow: Build applies it when no
// WithSunsetNoticeWindow option is given, so an un-optioned caller keeps
// the packaged notice window. It must not be changed independently of
// std.SunsetNoticeWindow.
const DefaultSunsetNoticeWindow = 30 * 24 * time.Hour

// WithSunsetNoticeWindow sets how long before ModelProfile.Sunset a
// pinned profile must still be at Build. A profile inside the window
// fails the build unless WithSunsetWarnOnly is set. Without this option
// Build seeds DefaultSunsetNoticeWindow, the mirror of the std policy
// value std.SunsetNoticeWindow.
func WithSunsetNoticeWindow(d time.Duration) Option {
	return func(c *config) error {
		if d <= 0 {
			return fmt.Errorf("gohan: sunset notice window must be positive, got %s", d)
		}
		c.sunsetWindow = d
		return nil
	}
}

// WithSunsetWarnOnly downgrades the sunset notice-window failure to a
// warning: the build proceeds and emits gohan.model.sunset_warning.
func WithSunsetWarnOnly() Option {
	return func(c *config) error {
		c.sunsetWarnOnly = true
		return nil
	}
}

// WithControlWait sets how long the permission gate holds an
// AwaitingControl suspension before the pending call is denied and the run
// continues. Without this option Build seeds permission.DefaultControlWait,
// the mirror of the std policy value std.ControlWait.
func WithControlWait(d time.Duration) Option {
	return func(c *config) error {
		c.controlWait = d
		return nil
	}
}

// WithStreamBuffer sets the per-call chunk capacity and the conversation
// hand-off depth. Without this option Build seeds DefaultStreamBuffer, the
// mirror of the std policy value std.StreamBuffer. A negative value refuses
// the build; zero keeps the fallback a consumer-side default covers.
func WithStreamBuffer(capacity int) Option {
	return func(c *config) error {
		if capacity < 0 {
			return fmt.Errorf("gohan: stream buffer capacity must not be negative, got %d", capacity)
		}
		c.streamBuffer = capacity
		return nil
	}
}

// WithLatencyTimeouts sets the per-class connect / first-chunk / idle table
// a profile's zero ModelTimeout falls back to. Without this option Build
// seeds defaultTimeouts, the mirror of the std policy value
// std.LatencyTimeouts.
func WithLatencyTimeouts(t map[types.LatencyClass][3]time.Duration) Option {
	return func(c *config) error {
		c.latencyTimeouts = t
		return nil
	}
}

// SandboxRegistration carries the constructed sandbox coordinator and the
// policy it was built for into Build. The instance is shared by the tool
// set and the lifecycle hooks, so both callers hold one coordinator.
type SandboxRegistration struct {
	Handles types.SandboxHandles
	Policy  types.SandboxPolicy
}

// WithSandboxRegistration registers the sandbox coordinator on the build. A
// PerSession policy with no registration, or with a registration whose
// session log lacks the workspace metadata surface, fails Build.
func WithSandboxRegistration(reg SandboxRegistration) Option {
	return func(c *config) error {
		c.sandboxReg = reg
		return nil
	}
}

// WithReleaseIdentity pins the release identity every run of this
// conversation carries. variantFlag, when non-empty, names a frozen flag
// whose snapshot value overrides variant at run start.
func WithReleaseIdentity(releaseID, variant, variantFlag string) Option {
	return func(c *config) error {
		c.releaseID = releaseID
		c.variant = variant
		c.variantFlag = variantFlag
		return nil
	}
}

// WithShadowMode makes every run of this conversation a shadow run:
// appends go to a shadow session, side effects replay or are suppressed,
// suspensions finish terminally. The guarantee applies to native
// conversations; foreign runtimes are not enforced.
func WithShadowMode() Option {
	return func(c *config) error {
		c.shadow = true
		return nil
	}
}

type config struct {
	flags              types.Flags
	frozen             map[string]any
	releaseID          string
	variant            string
	variantFlag        string
	shadow             bool
	controlWait        time.Duration
	streamBuffer       int
	latencyTimeouts    map[types.LatencyClass][3]time.Duration
	foreign            []ForeignSpec
	models             []types.Model
	middleware         []types.ModelMiddleware
	attemptAdmission   AttemptAdmission
	estimator          types.TokenEstimator
	contextGuard       guards.Guard
	compactionFallback stores.CompactionFallback
	keys               types.ProviderKeySource
	credentials        types.CredentialSource
	secrets            types.SecretResolver
	notifier           types.Notifier
	approvalPolicy     permission.ApprovalPolicySource
	approvalGrants     permission.GrantStore
	verifier           types.Verifier
	egressClient       func(p types.EgressPolicy) *http.Client
	logger             *slog.Logger
	telemetry          types.Telemetry
	promptSource       types.PromptSource
	pinned             *types.PinnedManifest
	prompts            chains.PromptSet
	skillSet           SkillSet
	sequentialTools    bool
	allowAnonymous     bool
	allowCache         bool
	maxParallelTools   int
	limits             map[string]types.RunLimits
	baseline           types.RunLimits
	hasBaseline        bool
	tokenBoundary      bool
	recovery           map[string]runtime.Runtime
	stores             stores.Stores
	redactor           types.Redactor
	redactionPolicy    types.RedactionPolicy
	tenant             types.Tenant
	retention          stores.RetentionPolicy
	retentionSource    stores.RetentionSource
	retentionNow       func() time.Time
	retentionTenants   func(context.Context) ([]string, error)
	backendMaintain    func(context.Context) error
	native             []NativeSpec
	consolidator       func(ConsolidationWiring) MemoryConsolidator
	evaluator          RunEvaluator
	sunsetWindow       time.Duration
	sunsetWarnOnly     bool
	titleProfile       string
	titleHook          TitleHook
	sandboxReg         SandboxRegistration
	definitions        []DefinitionSource
	definitionCompiler DefinitionCompiler
	scriptLang         flowdef.Lang
	exprLang           flowdef.ExprLang
	exprEnv            flowdef.ExprEnv
	exprBudget         flowdef.ExprBudget
	schemas            map[string]json.RawMessage
}

// WithTenant binds the build to a tenant identity. A tenant with a
// Residency makes Build fail closed against stores and model profiles in
// other regions.
func WithTenant(t types.Tenant) Option {
	return func(c *config) error {
		c.tenant = t
		return nil
	}
}

// WithStores binds the store ports Recover runs against. A zero field
// means the operation that needs it is refused.
func WithStores(s stores.Stores) Option {
	return func(c *config) error {
		c.stores = s
		return nil
	}
}

// WithRetention sets the stack's default retention policy. A policy whose
// Audit tier is shorter than its Conversation tier fails the build.
func WithRetention(p stores.RetentionPolicy) Option {
	return func(c *config) error {
		if err := p.Validate(); err != nil {
			return err
		}
		c.retention = p
		return nil
	}
}

// WithRetentionSource overrides the retention policy per tenant at sweep
// time. A tenant the source does not answer keeps the stack policy.
func WithRetentionSource(src stores.RetentionSource) Option {
	return func(c *config) error {
		c.retentionSource = src
		return nil
	}
}

// WithRetentionClock sets the clock the sweep and eviction judge age with.
// Without it Build seeds time.Now.
func WithRetentionClock(now func() time.Time) Option {
	return func(c *config) error {
		c.retentionNow = now
		return nil
	}
}

// WithRetentionTenants lists the tenants one Maintain pass sweeps. Without
// it Maintain sweeps the stack tenant from WithTenant and fails without
// either.
func WithRetentionTenants(tenants func(context.Context) ([]string, error)) Option {
	return func(c *config) error {
		c.retentionTenants = tenants
		return nil
	}
}

// WithBackendMaintain registers the backend maintenance Maintain runs after
// the tier sweep: the PostgreSQL adapter's partition upkeep reaps what no
// tenant policy or hold protects.
func WithBackendMaintain(fn func(context.Context) error) Option {
	return func(c *config) error {
		c.backendMaintain = fn
		return nil
	}
}

// WithNotifier binds the sink std/notify delivers run notices to. The host
// runs the dispatcher; a Detached flow without one only ever reports
// through Attach, and the conversation logs a warning for it.
func WithNotifier(n types.Notifier) Option {
	return func(c *config) error {
		c.notifier = n
		return nil
	}
}

// WithRecoveryRuntime registers the backend runtime Recover re-drives a
// flow's runs with. Recovery picks the backend in order: an explicit
// registration first, then the native runtime derived from a resolved
// native definition. A foreign or unknown flow without an explicit
// registration cannot be re-run headlessly; its stale runs finish as
// Failed with Uncertain.
func WithRecoveryRuntime(flow string, rt runtime.Runtime) Option {
	return func(c *config) error {
		if c.recovery == nil {
			c.recovery = make(map[string]runtime.Runtime)
		}
		c.recovery[flow] = rt
		return nil
	}
}

// WithPrompts sets the PromptSet whose strings the manifest hashes; core
// declares no default, so an absent set hashes as the empty set.
func WithPrompts(p chains.PromptSet) Option {
	return func(c *config) error {
		c.prompts = p
		return nil
	}
}

// WithModels registers the provider models the stack routes over.
func WithModels(models ...types.Model) Option {
	return func(c *config) error {
		c.models = append(c.models, models...)
		return nil
	}
}

// WithProviderKeys sets the credential source for platform-key profiles.
func WithProviderKeys(src types.ProviderKeySource) Option {
	return func(c *config) error {
		c.keys = src
		return nil
	}
}

// WithCredentialSource sets the source that re-issues the originator's
// credential when a suspended run resumes, before any tool executes
// (identity.credentials-on-resume). NewConversation picks it up from the
// stack unless a conversation option overrides it.
func WithCredentialSource(src types.CredentialSource) Option {
	return func(c *config) error {
		c.credentials = src
		return nil
	}
}

// WithSecretResolver sets the source named SecretRef values resolve from
// at workspace Open, for the run originator principal. A build without one
// injects nothing; a secret-named call fails as an ordinary tool error.
func WithSecretResolver(src types.SecretResolver) Option {
	return func(c *config) error {
		c.secrets = src
		return nil
	}
}

// WithApprovalPolicySource sets the source Conversation approval decisions
// resolve their policy from. The caller passes the floor interface value;
// std supplies the default implementation.
func WithApprovalPolicySource(src permission.ApprovalPolicySource) Option {
	return func(c *config) error {
		c.approvalPolicy = src
		return nil
	}
}

// ApprovalGrants binds the store session grants from ApproveScope are
// written to and read from. The caller passes the floor interface value;
// std supplies the in-memory implementation. A build without one refuses
// a scoped approval rather than granting without a stored grant.
func ApprovalGrants(store permission.GrantStore) Option {
	return func(c *config) error {
		c.approvalGrants = store
		return nil
	}
}

// WithEgressClient sets the HTTP client factory for tool egress policies.
func WithEgressClient(fn func(p types.EgressPolicy) *http.Client) Option {
	return func(c *config) error {
		c.egressClient = fn
		return nil
	}
}

// WithModelMiddleware wraps every model invocation. The first middleware is
// the outermost.
func WithModelMiddleware(mw ...types.ModelMiddleware) Option {
	return func(c *config) error {
		c.middleware = append(c.middleware, mw...)
		return nil
	}
}

// AttemptAdmission wraps one provider attempt: the selected profile, the
// provider credential identity the attempt uses (empty when the adapter
// declares none) and the provider's own stream.
type AttemptAdmission func(profile types.ModelProfile, credentialID string, next types.ModelFunc) types.ModelFunc

// WithAttemptAdmission installs admission over every provider attempt the
// stack constructs: each resolved flow's primary endpoint and its declared
// successor, and each recipe call's primary and successor.
func WithAttemptAdmission(a AttemptAdmission) Option {
	return func(c *config) error {
		c.attemptAdmission = a
		return nil
	}
}

// WithEstimator sets the token estimator the context budget consults.
func WithEstimator(est types.TokenEstimator) Option {
	return func(c *config) error {
		c.estimator = est
		return nil
	}
}

// WithCompactionFallback sets the projection Build applies when a guard
// rejects a composed compaction summary. A flow whose policy carries a
// compactor requires a fallback that validates against the flow's profile.
func WithCompactionFallback(p stores.CompactionFallback) Option {
	return func(c *config) error {
		c.compactionFallback = p
		return nil
	}
}

// WithCompactionGuard sets the context guard the compaction stage consults
// at types.StageContext before a composed summary is persisted. A flow
// whose policy carries a compactor requires a configured guard at Build.
func WithCompactionGuard(g guards.Guard) Option {
	return func(c *config) error {
		c.contextGuard = g
		return nil
	}
}

// WithContextPolicy binds the context policy every registered native flow
// resolves with. A zero policy keeps a flow on the plain assembly path:
// no projection stage runs and no compactor is consulted.
func WithContextPolicy(p stores.ContextPolicy) Option {
	return func(c *config) error {
		for i := range c.native {
			c.native[i].ContextPolicy = p
		}
		return nil
	}
}

// WithLogger sets the structured logger for build-time records.
func WithLogger(l *slog.Logger) Option {
	return func(c *config) error {
		if l == nil {
			return errors.New("gohan: nil logger")
		}
		c.logger = l
		return nil
	}
}

// WithTelemetry sets the port the stack emits spans and metrics through.
// The implementation lives outside core; a stack built without one emits
// nothing.
func WithTelemetry(t types.Telemetry) Option {
	return func(c *config) error {
		c.telemetry = t
		return nil
	}
}

// WithPromptSource binds the source a flow's PromptRef resolves through at
// run start. Without it a registered PromptRef fails Build.
func WithPromptSource(src types.PromptSource) Option {
	return func(c *config) error {
		if src == nil {
			return errors.New("gohan: nil prompt source")
		}
		c.promptSource = src
		return nil
	}
}

// WithSkillSet registers the skills catalog Build validates required
// tools against and hashes into the release manifest. Without it no
// skill check runs.
func WithSkillSet(s SkillSet) Option {
	return func(c *config) error {
		c.skillSet = s
		return nil
	}
}

// WithPinnedManifest pins the reviewed hashes of the registered tool set;
// drift against the current specs fails the build.
func WithPinnedManifest(m types.PinnedManifest) Option {
	return func(c *config) error {
		c.pinned = &m
		return nil
	}
}

// SequentialTools disables parallel tool execution for the stack.
func SequentialTools() Option {
	return func(c *config) error {
		c.sequentialTools = true
		return nil
	}
}

// WithTokenBoundary installs or drops the automatic token boundary checks
// a sub-flow call boundary performs against the tree token total. It is
// on unless a preset opts out; a caller who re-composes limit middleware
// keeps its enforcement either way.
func WithTokenBoundary(enabled bool) Option {
	return func(c *config) error {
		c.tokenBoundary = enabled
		return nil
	}
}

// AllowAnonymous permits principal-less invocation of unowned function
// flows. It invents no tenant, grants no access to a session that already
// has an owner, and bypasses no store authorization.
func AllowAnonymous() Option {
	return func(c *config) error {
		c.allowAnonymous = true
		return nil
	}
}

// AllowCache opts a flow's CacheStep out of the conversation and
// read-only refusals. The opt-out is never silent: Explain prints it as a
// warning on every flow that carries a cache step.
func AllowCache() Option {
	return func(c *config) error {
		c.allowCache = true
		return nil
	}
}

// MaxParallelTools bounds concurrent read-only tool calls. The value is
// carried by the option itself; the run-limits defaults do not supply it.
func MaxParallelTools(n int) Option {
	return func(c *config) error {
		if n < 1 {
			return fmt.Errorf("max parallel tools %d: %w", n, ErrNotPositive)
		}
		c.maxParallelTools = n
		return nil
	}
}

// WithTitleProfile names the profile the title recipe runs on. The value is
// handed to the installed TitleHook as its requested choice, so an explicit
// name wins there even when the profile set does not know it. Without a
// hook no title child run starts; the option then only names the profile a
// definition without an explicit one resolves to.
func WithTitleProfile(profile string) Option {
	return func(c *config) error {
		c.titleProfile = profile
		return nil
	}
}

// WithTitleHook installs the hook that resolves the title profile and binds
// the title generator at Build. Core owns the child run around the call:
// the gating, dedupe, run id and lease, session link, cost tag, history
// load, UpdateSession and finish state. The hook owns the profile choice
// and the model-facing request. Without it, no title child run starts.
func WithTitleHook(h TitleHook) Option {
	return func(c *config) error {
		c.titleHook = h
		return nil
	}
}
