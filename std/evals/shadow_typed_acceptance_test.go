package evals

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// shadowCaseFlowDouble records the decoded cases and RunInfo each call
// observed.
type shadowCaseFlowDouble struct {
	mu    sync.Mutex
	cases []Case
	infos []types.RunInfo
}

func (d *shadowCaseFlowDouble) caseFlow(ctx context.Context, c Case) (ShadowOutcome, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if info, ok := types.RunInfoFrom(ctx); ok {
		d.infos = append(d.infos, info)
	}
	d.cases = append(d.cases, c)
	msg := types.Message{ID: "case-flow-1", Role: types.RoleAssistant}
	msg.Blocks = append(msg.Blocks, types.ToolUse{Name: "book"})
	return ShadowOutcome{
		Output:  "case flow output",
		History: stores.History{Messages: []types.Message{msg}},
		Cost:    0.01,
	}, nil
}

func (d *shadowCaseFlowDouble) calls() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.cases)
}

func (d *shadowCaseFlowDouble) seen() []Case {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]Case(nil), d.cases...)
}

func (d *shadowCaseFlowDouble) observedInfos() []types.RunInfo {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]types.RunInfo(nil), d.infos...)
}

// shadowSpyFlow records the string inputs a text flow observed and
// delegates to a shadowFlowDouble.
type shadowSpyFlow struct {
	double *shadowFlowDouble
	mu     sync.Mutex
	inputs []string
}

func (s *shadowSpyFlow) flow(ctx context.Context, input string) (ShadowOutcome, error) {
	s.mu.Lock()
	s.inputs = append(s.inputs, input)
	s.mu.Unlock()
	return s.double.flow(ctx, input)
}

func (s *shadowSpyFlow) calls() int { return s.double.calls() }

func (s *shadowSpyFlow) seen() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.inputs...)
}

// shadowTypedRun wires both seams on both sides: text cases drive the
// spy flows, structured cases drive the case-flow doubles.
func shadowTypedRun(champ, chall *shadowSpyFlow, champCases, challCases *shadowCaseFlowDouble) ShadowRun {
	return ShadowRun{
		Champion:   Side{Flow: champ.flow, CaseFlow: champCases.caseFlow, ReleaseID: "rel-champ", Variant: "v1"},
		Challenger: Side{Flow: chall.flow, CaseFlow: challCases.caseFlow, ReleaseID: "rel-chall", Variant: "v2"},
	}
}

// typedDoubles builds a full typed run plus its doubles, so a subtest
// can assert which seam each case drove.
func typedDoubles() (ShadowRun, *shadowSpyFlow, *shadowSpyFlow, *shadowCaseFlowDouble, *shadowCaseFlowDouble) {
	champ, chall := &shadowSpyFlow{double: &shadowFlowDouble{name: "champion"}}, &shadowSpyFlow{double: &shadowFlowDouble{name: "challenger"}}
	champCases, challCases := &shadowCaseFlowDouble{}, &shadowCaseFlowDouble{}
	return shadowTypedRun(champ, chall, champCases, challCases), champ, chall, champCases, challCases
}

// writeCassette drops fixture bytes in a fresh temp dir and returns the
// path.
func writeCassette(t *testing.T, name, data string) string {
	t.Helper()
	path := t.TempDir() + "/" + name
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// breaksPin runs a mutated dataset against a recorded pin and asserts
// the refusal landed before any side executed.
func breaksPin(t *testing.T, inputs []Case, pin, label string) {
	t.Helper()
	run, champ, chall, champCases, challCases := typedDoubles()
	run.Inputs = inputs
	run.DatasetHash = pin
	if _, err := Shadow(context.Background(), run); !errors.Is(err, ErrDatasetPinned) {
		t.Fatalf("changed %s: err = %v, want ErrDatasetPinned", label, err)
	}
	if champ.calls() != 0 || chall.calls() != 0 || champCases.calls() != 0 || challCases.calls() != 0 {
		t.Errorf("changed %s ran a side before the pin check", label)
	}
}

// legacyCase mirrors the pre-structured Case shape so a pin can be
// computed independently of the new marshaler.
type legacyCase struct {
	ID       string   `json:"id,omitempty"`
	Input    string   `json:"input"`
	Expected string   `json:"expected,omitempty"`
	Tags     []string `json:"tags,omitempty"`
}

func TestReleaseTypedCases(t *testing.T) {
	t.Run("release.case-structured-fields", func(t *testing.T) {
		records := []string{
			`{"id":"obj-in","input":{"intent":"book","city":"LIS"},"expected":{"status":"booked"},"meta":{"source":"prod"}}`,
			`{"id":"num-in","input":42,"expected":"text-expected"}`,
			`{"id":"arr-in","input":["a","b"]}`,
			`{"id":"empty-str","input":"","expected":""}`,
			`{"id":"nulls","input":null,"expected":null}`,
			`{"id":"omitted","expected":"only-expected"}`,
			`{"id":"str-in-obj-exp","input":"book a flight","expected":{"status":"booked"}}`,
		}
		arrayPath := writeCassette(t, "cases.json", "["+strings.Join(records, ",")+"]")
		jsonlPath := writeCassette(t, "cases.jsonl", strings.Join(records, "\n")+"\n")
		fromArray, err := LoadCases(arrayPath)
		if err != nil {
			t.Fatalf("LoadCases: %v", err)
		}
		fromJSONL, err := LoadCasesJSONL(jsonlPath)
		if err != nil {
			t.Fatalf("LoadCasesJSONL: %v", err)
		}
		if len(fromArray) != len(records) {
			t.Fatalf("cases = %d, want %d", len(fromArray), len(records))
		}
		if !reflect.DeepEqual(fromArray, fromJSONL) {
			t.Fatalf("loaders disagree:\narray: %+v\njsonl: %+v", fromArray, fromJSONL)
		}

		obj := fromArray[0]
		if obj.Input != "" || string(obj.InputRaw) != `{"intent":"book","city":"LIS"}` {
			t.Errorf("object input = %q / %s, want string empty and raw kept", obj.Input, obj.InputRaw)
		}
		if string(obj.ExpectedRaw) != `{"status":"booked"}` {
			t.Errorf("object expected raw = %s, want the object kept", obj.ExpectedRaw)
		}
		if !reflect.DeepEqual(obj.Meta, map[string]any{"source": "prod"}) {
			t.Errorf("meta = %v, want {source: prod}", obj.Meta)
		}
		num := fromArray[1]
		if string(num.InputRaw) != "42" || num.Expected != "text-expected" || num.ExpectedRaw != nil {
			t.Errorf("number case = %q / %s / %q, want raw input and string expected", num.Input, num.InputRaw, num.Expected)
		}
		if got := fromArray[2]; string(got.InputRaw) != `["a","b"]` {
			t.Errorf("array case input raw = %s, want the array kept", got.InputRaw)
		}
		if got := fromArray[3]; got.Input != "" || got.InputRaw != nil || got.Expected != "" || got.ExpectedRaw != nil {
			t.Errorf("empty-string case = %+v, want both forms empty", got)
		}
		if got := fromArray[4]; got.Input != "" || got.InputRaw != nil || got.Expected != "" || got.ExpectedRaw != nil {
			t.Errorf("null case = %+v, want strings empty and raw fields unset", got)
		}
		if got := fromArray[5]; got.Input != "" || got.InputRaw != nil || got.Expected != "only-expected" {
			t.Errorf("omitted case = %+v, want input fields zero and expected kept", got)
		}
		strIn := fromArray[6]
		if strIn.Input != "book a flight" || strIn.InputRaw != nil || strIn.ExpectedRaw == nil {
			t.Errorf("string-input case = %q / %s, want string input kept beside structured expected", strIn.Input, strIn.ExpectedRaw)
		}
	})

	t.Run("release.cases-array-unbroken", func(t *testing.T) {
		legacy := []legacyCase{
			{ID: "case-a", Input: "book a flight to Lisbon", Expected: "booked", Tags: []string{"flights"}},
			{ID: "case-b", Input: "cancel my booking & refund"},
			{Input: "office hours", Tags: []string{}},
		}
		data, err := json.Marshal(legacy)
		if err != nil {
			t.Fatal(err)
		}
		loaded, err := LoadCases(writeCassette(t, "legacy.json", string(data)))
		if err != nil {
			t.Fatalf("LoadCases: %v", err)
		}
		for i := range legacy {
			c := loaded[i]
			if c.ID != legacy[i].ID || c.Input != legacy[i].Input || c.Expected != legacy[i].Expected || !slices.Equal(c.Tags, legacy[i].Tags) {
				t.Errorf("case %d decoded = %+v, want the string fields kept", i, c)
			}
			if len(c.InputRaw) != 0 || len(c.ExpectedRaw) != 0 || c.Meta != nil {
				t.Errorf("case %d grew structured fields: %+v", i, c)
			}
		}

		sum := sha256.Sum256(data)
		pin := hex.EncodeToString(sum[:])
		champ := &shadowFlowDouble{name: "champion", tools: []string{"search"}}
		chall := &shadowFlowDouble{name: "challenger", tools: []string{"search"}}
		run := shadowScriptedRun(champ, chall)
		run.Inputs = loaded
		run.DatasetHash = pin
		report, err := Shadow(context.Background(), run)
		if err != nil {
			t.Fatalf("Shadow with pre-structured pin: %v", err)
		}
		if report.DatasetHash != pin {
			t.Errorf("DatasetHash = %s, want the legacy pin %s", report.DatasetHash, pin)
		}
	})

	t.Run("release.cases-jsonl-lines", func(t *testing.T) {
		const (
			n            = 10_000
			structuredAt = 7
			bigAt        = 5_000
			bigSize      = 200 * 1024
		)
		cases := make([]Case, 0, n)
		lines := make([]string, 0, n+n/4)
		for i := range n {
			if i > 0 && i%4 == 0 {
				lines = append(lines, "")
			}
			var c Case
			switch i {
			case structuredAt:
				c = Case{ID: fmt.Sprintf("case-%05d", i), InputRaw: json.RawMessage(`{"intent":"book","n":7}`), ExpectedRaw: json.RawMessage(`{"ok":true}`)}
			case bigAt:
				c = Case{ID: "case-big", Input: strings.Repeat("p", bigSize)}
			default:
				c = Case{ID: fmt.Sprintf("case-%05d", i), Input: fmt.Sprintf("request %d", i)}
			}
			cases = append(cases, c)
			data, err := json.Marshal(c)
			if err != nil {
				t.Fatal(err)
			}
			lines = append(lines, string(data))
		}
		loaded, err := LoadCasesJSONL(writeCassette(t, "export.jsonl", strings.Join(lines, "\n")+"\n"))
		if err != nil {
			t.Fatalf("LoadCasesJSONL: %v", err)
		}
		if len(loaded) != n {
			t.Fatalf("cases = %d, want one per non-empty line (%d)", len(loaded), n)
		}
		if !reflect.DeepEqual(loaded[structuredAt], cases[structuredAt]) {
			t.Errorf("structured case decoded = %+v, want %+v", loaded[structuredAt], cases[structuredAt])
		}
		if len(loaded[bigAt].Input) != bigSize {
			t.Errorf("oversized line input length = %d, want %d", len(loaded[bigAt].Input), bigSize)
		}

		arrayData, err := json.Marshal(cases)
		if err != nil {
			t.Fatal(err)
		}
		fromArray, err := LoadCases(writeCassette(t, "export.json", string(arrayData)))
		if err != nil {
			t.Fatalf("LoadCases: %v", err)
		}
		if !reflect.DeepEqual(fromArray, loaded) {
			t.Fatal("array and JSONL loaders disagree over the same ordered cases")
		}

		run, champ, chall, champCases, challCases := typedDoubles()
		run.Inputs = fromArray
		run.Source = SourceCassette
		first, err := Shadow(context.Background(), run)
		if err != nil {
			t.Fatalf("Shadow(array): %v", err)
		}

		pinned, champ2, _, _, _ := typedDoubles()
		pinned.Inputs = loaded
		pinned.DatasetHash = first.DatasetHash
		second, err := Shadow(context.Background(), pinned)
		if err != nil {
			t.Fatalf("Shadow(jsonl) with the array pin: %v", err)
		}
		if second.DatasetHash != first.DatasetHash {
			t.Errorf("JSONL hash = %s, want %s", second.DatasetHash, first.DatasetHash)
		}
		if champ2.calls() != n-1 || champ.calls() != n-1 || chall.calls() != n-1 || champCases.calls() != 1 || challCases.calls() != 1 {
			t.Errorf("flow calls champ=%d/%d chall=%d caseflows=%d/%d, want %d each and 1 caseflow", champ.calls(), champ2.calls(), chall.calls(), champCases.calls(), challCases.calls(), n-1)
		}

		changedArr := slices.Clone(fromArray)
		changedArr[structuredAt].InputRaw = json.RawMessage(`{"intent":"book","n":8}`)
		breaksPin(t, changedArr, first.DatasetHash, "array structured input")
		changedJSONL := slices.Clone(loaded)
		changedJSONL[structuredAt].InputRaw = json.RawMessage(`{"intent":"book","n":8}`)
		breaksPin(t, changedJSONL, first.DatasetHash, "jsonl structured input")
	})

	t.Run("release.cases-jsonl-line-error", func(t *testing.T) {
		content := "\n" +
			`{"id":"case-1","input":"hello"}` + "\n" +
			`{"id":"case-2","input":{"a":}}` + "\n" +
			`{"id":"case-3","input":"after"}` + "\n"
		path := writeCassette(t, "broken.jsonl", content)
		cases, err := LoadCasesJSONL(path)
		if err == nil {
			t.Fatal("load succeeded, want CaseLineError")
		}
		var lineErr *CaseLineError
		if !errors.As(err, &lineErr) {
			t.Fatalf("err = %T (%v), want CaseLineError", err, err)
		}
		if lineErr.Path != path || lineErr.Line != 3 {
			t.Errorf("location = %s:%d, want %s:3", lineErr.Path, lineErr.Line, path)
		}
		if len(cases) != 0 {
			t.Errorf("cases = %d, want 0", len(cases))
		}
		if !strings.Contains(err.Error(), path) || !strings.Contains(err.Error(), "line 3") {
			t.Errorf("error text %q lacks the path and line", err)
		}
		var syntaxErr *json.SyntaxError
		if !errors.As(err, &syntaxErr) {
			t.Errorf("decode cause unreachable from %v", err)
		}
		if got := errors.Unwrap(lineErr); got != syntaxErr {
			t.Errorf("Unwrap = %v, want the decode cause %v", got, syntaxErr)
		}

		blankOnly, err := LoadCasesJSONL(writeCassette(t, "blank.jsonl", "\n\n  \n"))
		if err != nil {
			t.Fatalf("blank-only load: %v", err)
		}
		if len(blankOnly) != 0 {
			t.Fatalf("blank-only cases = %d, want 0", len(blankOnly))
		}
		champ, chall := &shadowFlowDouble{name: "champion"}, &shadowFlowDouble{name: "challenger"}
		run := shadowScriptedRun(champ, chall)
		run.Inputs = blankOnly
		report, err := Shadow(context.Background(), run)
		if !errors.Is(err, ErrShadowConfig) {
			t.Fatalf("Shadow(blank-only): err = %v, want ErrShadowConfig", err)
		}
		if champ.calls() != 0 || chall.calls() != 0 {
			t.Errorf("flows ran champion=%d challenger=%d, want 0/0", champ.calls(), chall.calls())
		}
		if report.Rows != nil || report.Source != "" || report.DatasetHash != "" {
			t.Errorf("report = %+v, want zero value", report)
		}
	})

	t.Run("release.case-text-flow", func(t *testing.T) {
		structured := Case{ID: "structured-1", InputRaw: json.RawMessage(`{"intent":"book"}`), ExpectedRaw: json.RawMessage(`{"ok":true}`)}
		text := Case{ID: "text-1", Input: "book a flight"}

		run, champ, chall, champCases, challCases := typedDoubles()
		run.Inputs = []Case{structured, text}
		report, err := Shadow(context.Background(), run)
		if err != nil {
			t.Fatalf("Shadow: %v", err)
		}
		if len(report.Rows) != 2 {
			t.Fatalf("rows = %d, want 2", len(report.Rows))
		}
		if got := champCases.seen(); len(got) != 1 || !reflect.DeepEqual(got[0], structured) {
			t.Errorf("CaseFlow saw %+v, want the decoded structured case", got)
		}
		if got := champ.seen(); !slices.Equal(got, []string{text.Input}) {
			t.Errorf("Flow saw %v, want [%q]", got, text.Input)
		}
		if champ.calls() != 1 || chall.calls() != 1 || champCases.calls() != 1 || challCases.calls() != 1 {
			t.Errorf("seam calls champ=%d/%d caseflow=%d/%d, want 1 each", champ.calls(), chall.calls(), champCases.calls(), challCases.calls())
		}
		infos := champCases.observedInfos()
		if len(infos) != 1 || infos[0].Mode != types.Primary || infos[0].ReleaseID != "rel-champ" {
			t.Errorf("CaseFlow RunInfo = %+v, want the champion primary identity", infos)
		}

		run2, champ2, _, champCases2, _ := typedDoubles()
		run2.Inputs = []Case{{ID: "mixed", Input: "text hello", ExpectedRaw: json.RawMessage(`{"ok":true}`)}}
		if _, err := Shadow(context.Background(), run2); err != nil {
			t.Fatalf("Shadow(mixed): %v", err)
		}
		if champCases2.calls() != 0 {
			t.Errorf("structured expected drove CaseFlow %d times, want 0", champCases2.calls())
		}
		if got := champ2.seen(); !slices.Equal(got, []string{"text hello"}) {
			t.Errorf("mixed case drove Flow with %v, want [text hello]", got)
		}

		noCaseFlow, champR, challR, champCasesR, challCasesR := typedDoubles()
		noCaseFlow.Champion = Side{Flow: champR.flow, ReleaseID: "rel-champ"}
		noCaseFlow.Challenger = Side{Flow: challR.flow, ReleaseID: "rel-chall"}
		noCaseFlow.Inputs = []Case{structured}
		if _, err := Shadow(context.Background(), noCaseFlow); !errors.Is(err, ErrShadowConfig) {
			t.Fatalf("structured vs Flow-only sides: err = %v, want ErrShadowConfig", err)
		}
		if champR.calls() != 0 || challR.calls() != 0 || champCasesR.calls() != 0 || challCasesR.calls() != 0 {
			t.Errorf("a side ran on a seam refusal: %d/%d/%d/%d", champR.calls(), challR.calls(), champCasesR.calls(), challCasesR.calls())
		}

		caseOnly, champO, challO, champCasesO, challCasesO := typedDoubles()
		caseOnly.Champion = Side{CaseFlow: champCasesO.caseFlow, ReleaseID: "rel-champ"}
		caseOnly.Challenger = Side{CaseFlow: challCasesO.caseFlow, ReleaseID: "rel-chall"}
		caseOnly.Inputs = []Case{text}
		if _, err := Shadow(context.Background(), caseOnly); !errors.Is(err, ErrShadowConfig) {
			t.Fatalf("text vs CaseFlow-only sides: err = %v, want ErrShadowConfig", err)
		}
		if champO.calls() != 0 || challO.calls() != 0 || champCasesO.calls() != 0 || challCasesO.calls() != 0 {
			t.Errorf("a side ran on a seam refusal: %d/%d/%d/%d", champO.calls(), challO.calls(), champCasesO.calls(), challCasesO.calls())
		}
	})

	t.Run("release.case-field-precedence", func(t *testing.T) {
		const (
			rawInput    = `{"intent":"book","city":"LIS"}`
			rawExpected = `{"status":"booked"}`
		)
		built := Case{
			Input:       "string input loses",
			InputRaw:    json.RawMessage(rawInput),
			Expected:    "string expected loses",
			ExpectedRaw: json.RawMessage(rawExpected),
		}
		canonical := `{"input":{"intent":"book","city":"LIS"},"expected":{"status":"booked"}}`
		sum := sha256.Sum256([]byte("[" + canonical + "]"))
		pin := hex.EncodeToString(sum[:])

		run, champ, _, champCases, _ := typedDoubles()
		run.Inputs = []Case{built}
		run.DatasetHash = pin
		report, err := Shadow(context.Background(), run)
		if err != nil {
			t.Fatalf("Shadow: %v", err)
		}
		if report.DatasetHash != pin {
			t.Errorf("DatasetHash = %s, want the raw-values pin %s", report.DatasetHash, pin)
		}
		if champ.calls() != 0 {
			t.Errorf("text flow ran %d times, want 0", champ.calls())
		}
		got := champCases.seen()
		if len(got) != 1 || string(got[0].InputRaw) != rawInput || string(got[0].ExpectedRaw) != rawExpected {
			t.Errorf("CaseFlow saw %+v, want the hand-built case", got)
		}
		idSum := sha256.Sum256([]byte(rawInput))
		wantID := hex.EncodeToString(idSum[:])[:16]
		row := report.Rows[0]
		if row.CaseID != wantID {
			t.Errorf("CaseID = %s, want sha256(compact raw input)[:16] = %s", row.CaseID, wantID)
		}
		if row.Input != rawInput {
			t.Errorf("Row.Input = %s, want the compacted raw input %s", row.Input, rawInput)
		}
	})

	t.Run("release.case-hash-stable", func(t *testing.T) {
		records := []string{
			`{"id":"mixed-1","input":{"intent":"book","city":"LIS"},"expected":{"status":"booked"},"tags":["flights"]}`,
			`{"id":"mixed-2","input":"office hours","tags":["general"]}`,
		}
		fromArray, err := LoadCases(writeCassette(t, "mixed.json", "["+strings.Join(records, ",")+"]"))
		if err != nil {
			t.Fatalf("LoadCases: %v", err)
		}
		fromJSONL, err := LoadCasesJSONL(writeCassette(t, "mixed.jsonl", strings.Join(records, "\n")+"\n"))
		if err != nil {
			t.Fatalf("LoadCasesJSONL: %v", err)
		}

		first, err := Shadow(context.Background(), func() ShadowRun {
			run, _, _, _, _ := typedDoubles()
			run.Inputs = fromArray
			return run
		}())
		if err != nil {
			t.Fatalf("Shadow(array): %v", err)
		}
		second, _, _, _, _ := typedDoubles()
		second.Inputs = fromJSONL
		second.DatasetHash = first.DatasetHash
		if _, err := Shadow(context.Background(), second); err != nil {
			t.Fatalf("Shadow(jsonl) with the array pin: %v", err)
		}

		roundTrip, err := fromJSONL[0].MarshalJSON()
		if err != nil {
			t.Fatalf("MarshalJSON: %v", err)
		}
		if string(roundTrip) != records[0] {
			t.Errorf("round trip = %s, want the record bytes %s", roundTrip, records[0])
		}

		pin := first.DatasetHash
		mutated := slices.Clone(fromJSONL)
		mutated[0].InputRaw = json.RawMessage(`{"intent":"book","city":"OPO"}`)
		breaksPin(t, mutated, pin, "effective input")
		mutated = slices.Clone(fromJSONL)
		mutated[0].ExpectedRaw = json.RawMessage(`{"status":"refused"}`)
		breaksPin(t, mutated, pin, "effective expected")
		mutated = slices.Clone(fromJSONL)
		mutated[1].Tags = []string{"general", "extra"}
		breaksPin(t, mutated, pin, "tags")

		kept, _, _, _, _ := typedDoubles()
		kept.Inputs = slices.Clone(fromJSONL)
		kept.Inputs[0].Meta = map[string]any{"source": "staging"}
		kept.DatasetHash = pin
		if _, err := Shadow(context.Background(), kept); err != nil {
			t.Errorf("Meta change rejected: %v", err)
		}
	})

	t.Run("release.case-unhashable-refused", func(t *testing.T) {
		path := writeCassette(t, "unhashable.jsonl", `{"id":"bad","input":{"a":}}`+"\n")
		cases, err := LoadCasesJSONL(path)
		if err == nil {
			t.Fatal("load succeeded, want CaseLineError")
		}
		var lineErr *CaseLineError
		if !errors.As(err, &lineErr) {
			t.Fatalf("err = %T (%v), want CaseLineError", err, err)
		}
		if lineErr.Path != path || lineErr.Line != 1 {
			t.Errorf("location = %s:%d, want %s:1", lineErr.Path, lineErr.Line, path)
		}
		if len(cases) != 0 {
			t.Errorf("cases = %d, want 0", len(cases))
		}

		goodData, err := json.Marshal([]Case{{ID: "good", Input: "book a flight"}})
		if err != nil {
			t.Fatal(err)
		}
		pinSum := sha256.Sum256(goodData)
		run, champ, chall, champCases, challCases := typedDoubles()
		run.Inputs = []Case{{ID: "built-bad", InputRaw: json.RawMessage(`{"a":`)}}
		run.DatasetHash = hex.EncodeToString(pinSum[:])
		report, err := Shadow(context.Background(), run)
		if err == nil {
			t.Fatal("Shadow succeeded on an unhashable case")
		}
		if errors.Is(err, ErrDatasetPinned) {
			t.Fatalf("err = %v, want a hash failure, not a pin mismatch over substituted bytes", err)
		}
		if !strings.Contains(err.Error(), "case 0 (built-bad)") {
			t.Errorf("err = %v, want the case named by index and id", err)
		}
		var syntaxErr *json.SyntaxError
		if !errors.As(err, &syntaxErr) {
			t.Errorf("cause unreachable from %v", err)
		}
		if champ.calls() != 0 || chall.calls() != 0 || champCases.calls() != 0 || challCases.calls() != 0 {
			t.Errorf("a side ran on an unhashable case: %d/%d/%d/%d", champ.calls(), chall.calls(), champCases.calls(), challCases.calls())
		}
		if report.Rows != nil || report.DatasetHash != "" {
			t.Errorf("report = %+v, want zero value", report)
		}
	})
}
