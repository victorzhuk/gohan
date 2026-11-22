package chains

import (
	"encoding/json"
	"reflect"

	"github.com/victorzhuk/gohan/core/types"
)

// PromptSet collects every string gohan itself can place in a model
// request. Core declares no default; a service picks one and Build records
// its hash and Version.
type PromptSet struct {
	FenceOpen, FenceClose string
	DataNotInstructions   string
	OutcomeUnknown        string
	ReadBackHint          string
	OutputRefHint         string
	RepairInstruction     string
	TitleInstruction      string
	NotesPreamble         string
	OperatorTurn          string
	Compaction            string
	Version               string
}

// PromptFields maps every PromptSet field name to its value. Release
// hashing and Explain derive their accounting from this one enumeration,
// so a new field is covered without a hand-maintained list.
func PromptFields(set PromptSet) map[string]string {
	v := reflect.ValueOf(set)
	t := v.Type()
	out := make(map[string]string, t.NumField())
	for i := range t.NumField() {
		out[t.Field(i).Name] = v.Field(i).String()
	}
	return out
}

// ToolInfo is one registered tool as Explain reports it.
type ToolInfo struct {
	Name     string
	Executor types.Executor
	// Egress renders the tool's declared network policy: nil is
	// undeclared, non-nil zero is deny-all.
	Egress *types.EgressPolicy
}

// Explanation describes a resolved flow: its chains step by step, every
// prompt string in place, and the release it was built from.
type Explanation struct {
	Flow        string
	Profile     string
	Steps       []StepInfo
	ToolSteps   []StepInfo
	Tools       []ToolInfo
	Strategies  StrategyInfo
	Fallback    string
	Limits      types.RunLimits
	Granularity string
	Sample      types.ModelRequest
	Prompts     map[string]string
	Skills      map[string]string
	Release     string
	// Definition carries the canonical form of the flow's definition's
	// current version, and DefinitionVersion names that version; both
	// stay nil and empty for a flow without an admitted definition.
	Definition        json.RawMessage
	DefinitionVersion string
	// Warnings carries the build-time waivers Explain reports, such as a
	// flow whose AllowCache opts out of the cache refusals.
	Warnings []string
	// Persistence reports the native driver's expected SessionLog.Append
	// count per turn shape; zero for a foreign flow, whose runtime owns
	// persistence.
	Persistence PersistenceInfo
	// SampleUnavailable states why Explain could not render a sample; it is
	// empty when Sample is meaningful.
	SampleUnavailable string
}

// PersistenceInfo is the native driver's expected SessionLog.Append count
// per turn shape. A foreign flow reports the zero value: its runtime owns
// persistence.
type PersistenceInfo struct {
	// TurnEnd is the single append carrying the assistant message and its
	// results for a turn with no non-read-only calls.
	TurnEnd int
	// BeforeBatch is the two appends of a turn with Idempotent or
	// SideEffect calls: the assistant message with pending calls before
	// they execute, the results after.
	BeforeBatch int
	// RetryTurn is the append of a truncation retry or structured-output
	// repair turn, written before the next model call.
	RetryTurn int
}

// StrategyInfo is the resolved strategy plan as Explain reports it.
// Structured carries the strategy name the resolver picked.
type StrategyInfo struct {
	Structured       string
	ParallelTools    bool
	MaxParallelTools int
}

// StepInfo is one resolved step as Explain reports it. Applies names the
// registered tools the step's Applies predicate admits; a nil predicate
// applies to every registered tool.
type StepInfo struct {
	Name    string
	Kind    StepKind
	Applies []string
}
