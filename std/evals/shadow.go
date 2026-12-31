package evals

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"time"
	"uuid"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// Case is one recorded or scripted input a shadow run replays: the
// dataset shape the release spec pins (Input, optional Expected, Tags).
// Structured datasets carry the same fields as raw JSON in InputRaw and
// ExpectedRaw; a non-empty raw field wins over the string field.
// Case is not comparable, keyed literals only.
type Case struct {
	ID       string   `json:"id,omitempty"` // optional; sha256(Input)[:16] hex when empty
	Input    string   `json:"input"`
	Expected string   `json:"expected,omitempty"` // optional; scripted suites set it, cassettes rarely do
	Tags     []string `json:"tags,omitempty"`     // optional

	InputRaw    json.RawMessage // structured input; wins over Input when non-empty
	ExpectedRaw json.RawMessage // structured expected; wins over Expected when non-empty
	Meta        map[string]any  // dataset metadata the runner never reads
}

// UnmarshalJSON decodes one record by the dataset field rule: a JSON
// string or null for input or expected lands in the string field, any
// other JSON value lands in the raw field compacted and validated, an
// omitted key leaves both fields zero.
func (c *Case) UnmarshalJSON(data []byte) error {
	var wire struct {
		ID       json.RawMessage `json:"id"`
		Input    json.RawMessage `json:"input"`
		Expected json.RawMessage `json:"expected"`
		Tags     []string        `json:"tags"`
		Meta     map[string]any  `json:"meta"`
	}
	if err := json.Unmarshal(data, &wire); err != nil {
		return err
	}
	decoded := Case{Tags: wire.Tags, Meta: wire.Meta}
	if wire.ID != nil {
		if err := json.Unmarshal(wire.ID, &decoded.ID); err != nil {
			return fmt.Errorf("decode id: %w", err)
		}
	}
	if err := decodeTextField(wire.Input, &decoded.Input, &decoded.InputRaw); err != nil {
		return fmt.Errorf("decode input: %w", err)
	}
	if err := decodeTextField(wire.Expected, &decoded.Expected, &decoded.ExpectedRaw); err != nil {
		return fmt.Errorf("decode expected: %w", err)
	}
	*c = decoded
	return nil
}

// MarshalJSON emits the canonical dataset shape the hash pins — id,
// input, expected, tags — with a raw field re-emitted under its original
// key and Meta excluded.
func (c Case) MarshalJSON() ([]byte, error) {
	input, err := c.inputJSON()
	if err != nil {
		return nil, err
	}
	buf := bytes.NewBuffer(make([]byte, 0, len(input)+32))
	buf.WriteString(`{`)
	if c.ID != "" {
		id, err := json.Marshal(c.ID)
		if err != nil {
			return nil, err
		}
		buf.WriteString(`"id":`)
		buf.Write(id)
		buf.WriteString(`,"input":`)
	} else {
		buf.WriteString(`"input":`)
	}
	buf.Write(input)
	expected, hasExpected, err := c.expectedJSON()
	if err != nil {
		return nil, err
	}
	if hasExpected {
		buf.WriteString(`,"expected":`)
		buf.Write(expected)
	}
	if len(c.Tags) > 0 {
		tags, err := json.Marshal(c.Tags)
		if err != nil {
			return nil, err
		}
		buf.WriteString(`,"tags":`)
		buf.Write(tags)
	}
	buf.WriteString(`}`)
	return buf.Bytes(), nil
}

// decodeTextField applies the dataset field rule to one record key: a
// JSON string or null fills dst, any other value fills rawDst compacted
// and validated, an absent key leaves both zero.
func decodeTextField(data json.RawMessage, dst *string, rawDst *json.RawMessage) error {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if trimmed[0] == '"' {
		return json.Unmarshal(trimmed, dst)
	}
	var buf bytes.Buffer
	if err := json.Compact(&buf, trimmed); err != nil {
		return err
	}
	*rawDst = buf.Bytes()
	return nil
}

// inputJSON encodes the effective input as JSON: the compacted raw
// field when set, else the string field.
func (c Case) inputJSON() ([]byte, error) {
	if len(c.InputRaw) > 0 {
		var buf bytes.Buffer
		if err := json.Compact(&buf, c.InputRaw); err != nil {
			return nil, fmt.Errorf("input: %w", err)
		}
		return buf.Bytes(), nil
	}
	return json.Marshal(c.Input)
}

// expectedJSON encodes the effective expected as JSON and reports
// whether the canonical record carries the key at all.
func (c Case) expectedJSON() ([]byte, bool, error) {
	if len(c.ExpectedRaw) > 0 {
		var buf bytes.Buffer
		if err := json.Compact(&buf, c.ExpectedRaw); err != nil {
			return nil, false, fmt.Errorf("expected: %w", err)
		}
		return buf.Bytes(), true, nil
	}
	if c.Expected == "" {
		return nil, false, nil
	}
	data, err := json.Marshal(c.Expected)
	if err != nil {
		return nil, false, err
	}
	return data, true, nil
}

// Input provenance a report records.
const (
	SourceCassette = "cassette"
	SourceScripted = "scripted"
)

// LoadCases reads a cassette of recorded inputs: a JSON array of Case
// records. A missing or malformed file is an error, never an empty run.
func LoadCases(path string) ([]Case, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("gohan/evals: read cassette %s: %w", path, err)
	}
	var cases []Case
	if err := json.Unmarshal(data, &cases); err != nil {
		return nil, fmt.Errorf("gohan/evals: parse cassette %s: %w", path, err)
	}
	return cases, nil
}

// LoadCasesJSONL reads a cassette exported one Case per line: one JSON
// record per non-empty physical line, streamed one line at a time with
// no line-length cap. A missing file is an error; the first line that
// fails to decode fails the load with CaseLineError. A file without
// case lines yields zero cases, which Shadow refuses.
func LoadCasesJSONL(path string) ([]Case, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("gohan/evals: read cassette %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	var cases []Case
	r := bufio.NewReader(f)
	line := 0
	for {
		data, rerr := r.ReadBytes('\n')
		if len(data) > 0 {
			line++
			if record := bytes.TrimSpace(data); len(record) > 0 {
				var c Case
				if derr := json.Unmarshal(record, &c); derr != nil {
					return nil, &CaseLineError{Path: path, Line: line, Err: derr}
				}
				cases = append(cases, c)
			}
		}
		if rerr != nil {
			if errors.Is(rerr, io.EOF) {
				break
			}
			return nil, fmt.Errorf("gohan/evals: read cassette %s: %w", path, rerr)
		}
	}
	return cases, nil
}

// CaseLineError names the JSONL line that failed to decode into a Case:
// Line is the 1-based physical line, blank lines counted.
type CaseLineError struct {
	Path string
	Line int
	Err  error
}

func (e *CaseLineError) Error() string {
	return fmt.Sprintf("gohan/evals: parse %s line %d: %v", e.Path, e.Line, e.Err)
}

func (e *CaseLineError) Unwrap() error { return e.Err }

// ShadowFlow is the runnable seam Shadow drives: one input in, one
// observed outcome out. The orchestrator owns the context, so a flow
// never decides its own run identity or mode.
type ShadowFlow func(ctx context.Context, input string) (ShadowOutcome, error)

// ShadowCaseFlow is the typed seam a structured case drives: the decoded
// case in, one observed outcome out. The orchestrator owns the context,
// so a flow never decides its own run identity or mode.
type ShadowCaseFlow func(ctx context.Context, c Case) (ShadowOutcome, error)

// ShadowOutcome is what one flow reports for one input. Cost is the
// run's own accounting (types.Done.Cost for a conversation); History
// carries the run's messages so the scorer and the tool-sequence diff
// read the same evidence. Latency is not self-reported: the orchestrator
// measures it around the call.
type ShadowOutcome struct {
	Output  string
	History stores.History
	Cost    float64
}

// Side names one release under comparison: the flow to drive plus the
// release identity every row attributes its results to. Side is not
// comparable, keyed literals only.
type Side struct {
	Flow      ShadowFlow
	CaseFlow  ShadowCaseFlow // optional; structured cases drive it
	ReleaseID string
	Variant   string // optional; empty variant is recorded as empty
}

// CallerTransport is the serving seam a shadow run must never carry. The
// interface exists so the refusal is typed, not so anything serves: no
// shadow orchestration path ever calls Serve.
type CallerTransport interface {
	Serve(ctx context.Context) error
}

var (
	// ErrCallerServing refuses a caller transport before any run starts
	// (release spec: shadow orchestration serves no caller).
	ErrCallerServing = errors.New("gohan/evals: shadow orchestration serves no caller")
	// ErrShadowConfig rejects an unusable shadow configuration.
	ErrShadowConfig = errors.New("gohan/evals: shadow configuration invalid")
	// ErrDatasetPinned rejects a run whose dataset hash differs from the
	// recorded pin; the suite fails before any case runs.
	ErrDatasetPinned = errors.New("gohan/evals: dataset hash does not match the recorded pin")
)

// Row is one input's pairwise comparison: per-side cost and latency, the
// tool-sequence diff, and the score delta — never an aggregate alone.
type Row struct {
	CaseID string `json:"case_id"`
	Input  string `json:"input"`

	ChampionReleaseID   string `json:"champion_release_id"`
	ChallengerReleaseID string `json:"challenger_release_id"`
	ChampionVariant     string `json:"champion_variant,omitempty"`
	ChallengerVariant   string `json:"challenger_variant,omitempty"`

	ScoreStatus types.EvalStatus `json:"score_status"`           // scored or unscored, never skipped
	ScoreDelta  float64          `json:"score_delta"`            // challenger − champion; 0 when unscored
	ScoreReason string           `json:"score_reason,omitempty"` // why unscored

	// ToolSequenceDiff is the ordered diff of tool names: "-name" for
	// champion-only calls, "+name" for challenger-only calls.
	ToolSequenceDiff []string `json:"tool_sequence_diff"`

	ChampionCost      float64       `json:"champion_cost"`
	ChallengerCost    float64       `json:"challenger_cost"`
	ChampionLatency   time.Duration `json:"champion_latency_ns"` // measured by the orchestrator
	ChallengerLatency time.Duration `json:"challenger_latency_ns"`

	Err error `json:"-"` // set when a side's run failed; the row stays, unscored
}

// Report is the pairwise shadow result: one Row per input plus the
// release identity both sides ran under. Identity is deterministic over
// canonical JSON, so re-emitting the same report preserves it.
type Report struct {
	Source              string   `json:"source"` // SourceCassette or SourceScripted
	ChampionReleaseID   string   `json:"champion_release_id"`
	ChallengerReleaseID string   `json:"challenger_release_id"`
	ChampionVariant     string   `json:"champion_variant,omitempty"`
	ChallengerVariant   string   `json:"challenger_variant,omitempty"`
	DatasetHash         string   `json:"dataset_hash"` // sha256 over canonical JSON of Inputs
	JudgeFingerprints   []string `json:"judge_fingerprints,omitempty"`
	Rows                []Row    `json:"rows"`
}

// Identity returns the report's deterministic identity: SHA-256 over
// the canonical JSON of the report. The release decision references a
// report through this value only.
func (r Report) Identity() string {
	data, err := json.Marshal(r)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// ShadowRun is one shadow comparison: champion and challenger sides,
// the inputs to replay, and the optional scorer that turns outputs into
// a score delta.
type ShadowRun struct {
	Champion        Side
	Challenger      Side
	Inputs          []Case
	Source          string          // SourceCassette or SourceScripted; defaults to SourceScripted
	Scorer          Evaluator       // optional; nil leaves every row unscored with a reason
	DatasetHash     string          // optional; when set, a mismatch with the inputs' hash refuses the run before any case runs
	CallerTransport CallerTransport // must stay nil; a non-nil value refuses the whole run
	Logger          *slog.Logger    // optional; defaults to slog.New(slog.DiscardHandler)
}

// Shadow runs champion and challenger over every input (release spec:
// evals.Shadow(champion, challenger Flow, inputs)). The champion runs
// under types.Primary; the challenger runs under types.Shadow with its
// own ReleaseID and Variant. Every input yields one pairwise row; a
// failed side keeps its row unscored with the error. A structured case
// drives CaseFlow on a side, a text case drives Flow. A non-nil
// CallerTransport fails with ErrCallerServing before any run starts. A
// cancelled or expired context stops the run and returns the context
// error.
func Shadow(ctx context.Context, run ShadowRun) (Report, error) {
	logger := run.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}
	if err := ctx.Err(); err != nil {
		return Report{}, err
	}
	if run.CallerTransport != nil {
		return Report{}, fmt.Errorf("%w: candidate transport %T", ErrCallerServing, run.CallerTransport)
	}
	if len(run.Inputs) == 0 {
		return Report{}, fmt.Errorf("gohan/evals: no inputs to replay: %w", ErrShadowConfig)
	}
	if run.Champion.ReleaseID == "" {
		return Report{}, fmt.Errorf("gohan/evals: champion release id missing: %w", ErrShadowConfig)
	}
	if run.Challenger.ReleaseID == "" {
		return Report{}, fmt.Errorf("gohan/evals: challenger release id missing: %w", ErrShadowConfig)
	}
	if err := validateSeams(run.Champion, run.Challenger, run.Inputs); err != nil {
		return Report{}, err
	}

	source := run.Source
	if source == "" {
		source = SourceScripted
	}
	ids := make([]string, len(run.Inputs))
	inputs := make([]string, len(run.Inputs))
	canonical := make([][]byte, len(run.Inputs))
	for i, c := range run.Inputs {
		inputJSON, err := c.inputJSON()
		if err != nil {
			return Report{}, fmt.Errorf("gohan/evals: hash case %s: %w", caseLabel(i, c), err)
		}
		ids[i] = c.ID
		if ids[i] == "" {
			fallback := []byte(c.Input)
			if len(c.InputRaw) > 0 {
				fallback = inputJSON
			}
			sum := sha256.Sum256(fallback)
			ids[i] = hex.EncodeToString(sum[:])[:16]
		}
		if len(c.InputRaw) > 0 {
			inputs[i] = string(inputJSON)
		} else {
			inputs[i] = c.Input
		}
		data, err := c.MarshalJSON()
		if err != nil {
			return Report{}, fmt.Errorf("gohan/evals: hash case %s: %w", caseLabel(i, c), err)
		}
		canonical[i] = data
	}
	encoded := make([]byte, 0, 2)
	encoded = append(encoded, '[')
	for i, data := range canonical {
		if i > 0 {
			encoded = append(encoded, ',')
		}
		encoded = append(encoded, data...)
	}
	encoded = append(encoded, ']')
	datasetHash := sha256.Sum256(encoded)
	if run.DatasetHash != "" {
		got := hex.EncodeToString(datasetHash[:])
		if got != run.DatasetHash {
			return Report{}, fmt.Errorf("%w: dataset hashes to %s, recorded %s", ErrDatasetPinned, got, run.DatasetHash)
		}
	}

	report := Report{
		Source:              source,
		ChampionReleaseID:   run.Champion.ReleaseID,
		ChallengerReleaseID: run.Challenger.ReleaseID,
		ChampionVariant:     run.Champion.Variant,
		ChallengerVariant:   run.Challenger.Variant,
		DatasetHash:         hex.EncodeToString(datasetHash[:]),
		Rows:                make([]Row, 0, len(run.Inputs)),
	}
	if run.Scorer != nil {
		report.JudgeFingerprints = []string{
			Judge{Dimension: run.Scorer.Dimension(), Version: run.Scorer.Version()}.Fingerprint(),
		}
	}

	for i, c := range run.Inputs {
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		champOutcome, champInfo, champErr := runSide(ctx, logger, types.Primary, run.Champion, ids[i], c)
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		challOutcome, challInfo, challErr := runSide(ctx, logger, types.Shadow, run.Challenger, ids[i], c)
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}

		row := Row{
			CaseID:              ids[i],
			Input:               inputs[i],
			ChampionReleaseID:   run.Champion.ReleaseID,
			ChallengerReleaseID: run.Challenger.ReleaseID,
			ChampionVariant:     run.Champion.Variant,
			ChallengerVariant:   run.Challenger.Variant,
			ToolSequenceDiff:    diffToolSeq(toolSequence(champOutcome.History), toolSequence(challOutcome.History)),
			ChampionCost:        champOutcome.Cost,
			ChallengerCost:      challOutcome.Cost,
			ChampionLatency:     champInfo.latency,
			ChallengerLatency:   challInfo.latency,
		}
		if champErr != nil {
			row.Err = fmt.Errorf("champion run failed: %w", champErr)
		}
		if challErr != nil {
			row.Err = errors.Join(row.Err, fmt.Errorf("challenger run failed: %w", challErr))
		}
		var scoreErr error
		row.ScoreStatus, row.ScoreDelta, row.ScoreReason, scoreErr = scorePair(ctx, run.Scorer,
			sideEvidence(champInfo.info, champOutcome, champErr),
			sideEvidence(challInfo.info, challOutcome, challErr),
			champErr, challErr)
		if scoreErr != nil {
			return Report{}, scoreErr
		}
		if err := ctx.Err(); err != nil {
			return Report{}, err
		}
		report.Rows = append(report.Rows, row)
	}
	return report, nil
}

type sideResult struct {
	info    types.RunInfo
	latency time.Duration
}

// sideEvidence builds one side's evidence. An error-free side reports
// completion so evaluators can treat it as functionally successful.
func sideEvidence(info types.RunInfo, outcome ShadowOutcome, err error) Evidence {
	ev := Evidence{Info: info, History: outcome.History}
	if err == nil {
		ev.Done = types.Done{Reason: types.StopCompleted}
	}
	return ev
}

// runSide drives one side over one case with the side's run identity
// attached and the latency measured around the call. The case routes on
// its effective input alone: a structured case drives the side's
// CaseFlow, a text case drives Flow.
func runSide(ctx context.Context, logger *slog.Logger, mode types.RunMode, side Side, caseID string, c Case) (ShadowOutcome, sideResult, error) {
	info := types.RunInfo{
		Flow:      "evals.shadow",
		SessionID: "evals-shadow-" + caseID,
		RunID:     uuid.NewV7().String(),
		ReleaseID: side.ReleaseID,
		Variant:   side.Variant,
		Mode:      mode,
	}
	sctx := types.WithRunInfo(ctx, info)
	start := time.Now()
	var (
		outcome ShadowOutcome
		err     error
	)
	if len(c.InputRaw) > 0 {
		outcome, err = side.CaseFlow(sctx, c)
	} else {
		outcome, err = side.Flow(sctx, c.Input)
	}
	latency := time.Since(start)
	if err != nil {
		logger.Error("shadow side failed", slog.String("release", side.ReleaseID), slog.String("case", caseID), slog.String("err", err.Error()))
	} else {
		logger.Info("shadow side ran", slog.String("release", side.ReleaseID), slog.String("case", caseID))
	}
	return outcome, sideResult{info: info, latency: latency}, err
}

// scorePair settles one row's score from the two sides' evidence. Both
// evaluations must return EvalScored for a delta; anything else stays
// unscored with the reason.
func scorePair(ctx context.Context, scorer Evaluator, champ, chall Evidence, champErr, challErr error) (types.EvalStatus, float64, string, error) {
	if champErr != nil || challErr != nil {
		return types.EvalUnscored, 0, "side run failed", nil
	}
	if scorer == nil {
		return types.EvalUnscored, 0, "no scorer configured", nil
	}
	champRes := scorer.Evaluate(champ)
	if err := ctx.Err(); err != nil {
		return types.EvalUnscored, 0, "", err
	}
	challRes := scorer.Evaluate(chall)
	if champRes.Status != types.EvalScored {
		return types.EvalUnscored, 0, "champion unscored: " + champRes.Reason, nil
	}
	if challRes.Status != types.EvalScored {
		return types.EvalUnscored, 0, "challenger unscored: " + challRes.Reason, nil
	}
	return types.EvalScored, challRes.Score - champRes.Score, "", nil
}

// toolSequence collects ToolUse block names in message order.
func toolSequence(h stores.History) []string {
	var names []string
	for _, m := range h.Messages {
		for _, b := range m.Blocks {
			if tu, ok := b.(types.ToolUse); ok {
				names = append(names, tu.Name)
			}
		}
	}
	return names
}

// diffToolSeq emits the ordered LCS diff: "-name" champion-only,
// "+name" challenger-only. diffToolSeq([search book], [search refund])
// == ["-book", "+refund"].
func diffToolSeq(champion, challenger []string) []string {
	n, m := len(champion), len(challenger)
	lcs := make([][]int, n+1)
	for i := range lcs {
		lcs[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if champion[i] == challenger[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else if lcs[i+1][j] >= lcs[i][j+1] {
				lcs[i][j] = lcs[i+1][j]
			} else {
				lcs[i][j] = lcs[i][j+1]
			}
		}
	}
	var diff []string
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case champion[i] == challenger[j]:
			i++
			j++
		case lcs[i+1][j] >= lcs[i][j+1]:
			diff = append(diff, "-"+champion[i])
			i++
		default:
			diff = append(diff, "+"+challenger[j])
			j++
		}
	}
	for ; i < n; i++ {
		diff = append(diff, "-"+champion[i])
	}
	for ; j < m; j++ {
		diff = append(diff, "+"+challenger[j])
	}
	return diff
}

// validateSeams refuses a suite before any case runs when a side lacks
// the seam a case needs: a structured case drives CaseFlow, a text case
// drives Flow.
func validateSeams(champion, challenger Side, cases []Case) error {
	for i, c := range cases {
		label := caseLabel(i, c)
		if len(c.InputRaw) > 0 {
			if champion.CaseFlow == nil {
				return fmt.Errorf("gohan/evals: case %s needs champion CaseFlow: %w", label, ErrShadowConfig)
			}
			if challenger.CaseFlow == nil {
				return fmt.Errorf("gohan/evals: case %s needs challenger CaseFlow: %w", label, ErrShadowConfig)
			}
			continue
		}
		if champion.Flow == nil {
			return fmt.Errorf("gohan/evals: case %s needs champion Flow: %w", label, ErrShadowConfig)
		}
		if challenger.Flow == nil {
			return fmt.Errorf("gohan/evals: case %s needs challenger Flow: %w", label, ErrShadowConfig)
		}
	}
	return nil
}

// caseLabel names a case in pre-run refusals: its index, with its ID
// when set.
func caseLabel(i int, c Case) string {
	if c.ID == "" {
		return strconv.Itoa(i)
	}
	return strconv.Itoa(i) + " (" + c.ID + ")"
}
