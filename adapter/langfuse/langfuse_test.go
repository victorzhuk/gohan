package langfuse

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/victorzhuk/gohan/core/types"
	"github.com/victorzhuk/gohan/std/telemetry"
)

// testOptions points the adapter at srv with fixed test credentials.
func testOptions(url string) []Option {
	return []Option{WithBaseURL(url), WithPublicKey("pk"), WithSecretKey("sk")}
}

// requireAuth asserts the Langfuse Basic credential on one request.
func requireAuth(t *testing.T, r *http.Request) {
	t.Helper()
	user, pass, ok := r.BasicAuth()
	if !ok || user != "pk" || pass != "sk" {
		t.Errorf("basic auth = %q/%q (%v), want pk/sk", user, pass, ok)
	}
}

func writeJSON(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "application/json")
	_, _ = io.WriteString(w, body)
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// failingServer answers every request with the given plain status.
func failingServer(t *testing.T, status int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requireAuth(t, r)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, "{}")
	}))
}

type capturedEvent struct {
	ID        string    `json:"id"`
	Timestamp time.Time `json:"timestamp"`
	Type      string    `json:"type"`
	Body      struct {
		ID        string         `json:"id"`
		TraceID   string         `json:"traceId"`
		SessionID string         `json:"sessionId"`
		Name      string         `json:"name"`
		Value     float64        `json:"value"`
		DataType  string         `json:"dataType"`
		Comment   string         `json:"comment"`
		Metadata  map[string]any `json:"metadata"`
	} `json:"body"`
}

type capturedBatch struct {
	Batch []capturedEvent `json:"batch"`
}

// ingestionEchoServer answers every ingestion POST with a 207 carrying
// one success per posted event id and hands each parsed batch to note.
func ingestionEchoServer(t *testing.T, note func(capturedBatch)) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requireAuth(t, r)
		if r.URL.Path != "/ingestion" {
			t.Errorf("unexpected ingestion path %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if got := r.Header.Get("Content-Type"); got != "application/json" {
			t.Errorf("content type = %q, want application/json", got)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read ingestion body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		var posted capturedBatch
		if err := json.Unmarshal(body, &posted); err != nil {
			t.Errorf("decode ingestion body: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		note(posted)
		var sb strings.Builder
		sb.WriteString(`{"successes":[`)
		for i, ev := range posted.Batch {
			if i > 0 {
				sb.WriteString(",")
			}
			fmt.Fprintf(&sb, `{"id":%q,"status":201}`, ev.ID)
		}
		sb.WriteString(`],"errors":[]}`)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusMultiStatus)
		_, _ = io.WriteString(w, sb.String())
	}))
}

// evalRecord builds one valid eval export record with the given results.
func evalRecord(id string, results ...types.EvalDimensionResult) types.ExportRecord {
	return types.ExportRecord{
		SchemaVersion: types.CurrentExportSchemaVersion,
		ID:            types.RecordID(id),
		Signal:        types.SignalEval,
		Eval: &types.EvalRecord{
			EvaluationID: "eval-" + id,
			RunID:        "run-" + id,
			SessionID:    "sess-1",
			Flow:         "chat",
			ReleaseID:    "rel-1",
			Variant:      "control",
			Results:      results,
			Sampling:     types.EvalSampling{Probability: 0.5, Reason: "policy", Policy: "default"},
			Evidence:     []types.EvidenceRef{{Kind: types.EvidenceRunOutput, Ref: "run-" + id}},
			StartedAt:    time.Unix(0, 0).UTC(),
			CompletedAt:  time.Unix(1, 0).UTC(),
		},
	}
}

func outcomeByID(outcomes []types.RecordOutcome) map[types.RecordID]types.RecordOutcome {
	m := make(map[types.RecordID]types.RecordOutcome, len(outcomes))
	for _, o := range outcomes {
		m[o.ID] = o
	}
	return m
}

func TestLangfuse(t *testing.T) {
	ctx := t.Context()

	t.Run("prompt mapping", func(t *testing.T) {
		var mu sync.Mutex
		queries := map[string]string{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requireAuth(t, r)
			mu.Lock()
			queries[r.URL.Path] = r.URL.RawQuery
			mu.Unlock()
			switch r.URL.Path {
			case "/v2/prompts/assist":
				writeJSON(w, `{"name":"assist","version":7,"type":"text","prompt":"hello","labels":["production"]}`)
			case "/v2/prompts/chatbot":
				writeJSON(w, `{"name":"chatbot","version":2,"type":"chat","prompt":[{"role":"system","content":"a"},{"role":"user","content":"b"}],"labels":["beta"]}`)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		src, err := NewPromptSource(testOptions(srv.URL)...)
		if err != nil {
			t.Fatalf("NewPromptSource: %v", err)
		}
		p, err := src.Prompt(ctx, "assist", "")
		if err != nil {
			t.Fatalf("Prompt assist: %v", err)
		}
		want := types.Prompt{Name: "assist", Label: "production", Version: "7", Text: "hello"}
		if p != want {
			t.Errorf("text prompt = %+v, want %+v", p, want)
		}
		mu.Lock()
		if got := queries["/v2/prompts/assist"]; got != "label=production" {
			t.Errorf("default label query = %q, want label=production", got)
		}
		mu.Unlock()

		c, err := src.Prompt(ctx, "chatbot", "beta")
		if err != nil {
			t.Fatalf("Prompt chatbot: %v", err)
		}
		wantChat := types.Prompt{Name: "chatbot", Label: "beta", Version: "2", Text: "system: a\nuser: b"}
		if c != wantChat {
			t.Errorf("chat prompt = %+v, want %+v", c, wantChat)
		}
		mu.Lock()
		if got := queries["/v2/prompts/chatbot"]; got != "label=beta" {
			t.Errorf("explicit label query = %q, want label=beta", got)
		}
		mu.Unlock()

		if _, err := src.Prompt(ctx, "missing", ""); !errors.Is(err, ErrNotFound) {
			t.Errorf("missing prompt err = %v, want ErrNotFound", err)
		}
	})

	t.Run("skills", func(t *testing.T) {
		var reqCount atomic.Int64
		var mu sync.Mutex
		contentFetches := map[string]bool{}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requireAuth(t, r)
			reqCount.Add(1)
			switch r.URL.Path {
			case "/skills":
				switch r.URL.Query().Get("page") {
				case "1":
					writeJSON(w, `{"data":[{"name":"alpha","description":"Alpha skill","tags":["t"],"latestVersion":3,"productionVersion":2}],"meta":{"page":1,"totalPages":2}}`)
				case "2":
					writeJSON(w, `{"data":[{"name":"beta","description":"Beta skill","latestVersion":7,"productionVersion":5}],"meta":{"page":2,"totalPages":2}}`)
				default:
					t.Errorf("unexpected skills page %q", r.URL.Query().Get("page"))
					http.NotFound(w, r)
				}
			case "/skills/alpha":
				if got := r.URL.RawQuery; got != "label=production" {
					t.Errorf("load skill query = %q, want label=production", got)
				}
				writeJSON(w, fmt.Sprintf(`{"name":"alpha","description":"Alpha skill","frontmatter":"---\nname: alpha\n---","version":2,"tags":["t"],"labels":["production"],"files":[{"path":"SKILL.md","sha256Hash":%q},{"path":"refs/guide.md","sha256Hash":%q}]}`, sha256Hex("# Alpha\nDo things."), sha256Hex("guide body")))
			case "/skills/beta":
				writeJSON(w, `{"name":"beta","description":"Beta skill","version":5,"labels":["production"],"files":[]}`)
			case "/skills/files/content":
				hash := r.URL.Query().Get("sha256Hashes")
				mu.Lock()
				contentFetches[hash] = true
				mu.Unlock()
				switch hash {
				case sha256Hex("# Alpha\nDo things."):
					writeJSON(w, fmt.Sprintf(`{"data":[{"sha256Hash":%q,"content":"# Alpha\nDo things."}]}`, hash))
				case sha256Hex("guide body"):
					writeJSON(w, fmt.Sprintf(`{"data":[{"sha256Hash":%q,"content":"guide body"}]}`, hash))
				default:
					t.Errorf("unexpected content hash %q", hash)
					http.NotFound(w, r)
				}
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		src, err := NewSkillSource(testOptions(srv.URL)...)
		if err != nil {
			t.Fatalf("NewSkillSource: %v", err)
		}

		metas, err := src.List(ctx)
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if len(metas) != 2 || metas[0].Name != "alpha" || metas[1].Name != "beta" {
			t.Fatalf("List metas = %+v, want alpha then beta", metas)
		}
		again, err := src.List(ctx)
		if err != nil {
			t.Fatalf("List again: %v", err)
		}
		for i, m := range metas {
			if m.Trust != types.Untrusted {
				t.Errorf("skill %s trust = %v, want Untrusted", m.Name, m.Trust)
			}
			if m.Description == "" {
				t.Errorf("skill %s description empty", m.Name)
			}
			if len(m.Hash) != 64 {
				t.Errorf("skill %s hash %q is not a sha256 hex", m.Name, m.Hash)
			}
			if m.Hash != again[i].Hash {
				t.Errorf("skill %s hash unstable: %q then %q", m.Name, m.Hash, again[i].Hash)
			}
		}
		if metas[0].Hash == metas[1].Hash {
			t.Errorf("distinct skills share one hash %q", metas[0].Hash)
		}
		alphaHash := metas[0].Hash

		skill, err := src.Load(ctx, "alpha")
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if skill.Body != "# Alpha\nDo things." {
			t.Errorf("Load body = %q", skill.Body)
		}
		if !reflect.DeepEqual(skill.Resources, []string{"refs/guide.md"}) {
			t.Errorf("Load resources = %v, want [refs/guide.md]", skill.Resources)
		}
		if skill.Trust != types.Untrusted {
			t.Errorf("loaded skill trust = %v, want Untrusted", skill.Trust)
		}
		if skill.Hash != alphaHash {
			t.Errorf("loaded skill hash = %q, want stable %q", skill.Hash, alphaHash)
		}
		mu.Lock()
		if !contentFetches[sha256Hex("# Alpha\nDo things.")] || contentFetches[sha256Hex("guide body")] {
			t.Errorf("content fetches after Load = %v, want only the SKILL.md body", contentFetches)
		}
		mu.Unlock()

		rc, err := src.Resource(ctx, "alpha", "refs/guide.md")
		if err != nil {
			t.Fatalf("Resource guide: %v", err)
		}
		body, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read resource: %v", err)
		}
		if string(body) != "guide body" {
			t.Errorf("resource body = %q, want guide body", body)
		}
		mu.Lock()
		if !contentFetches[sha256Hex("guide body")] {
			t.Errorf("content fetches after Resource = %v, want guide body fetched through /skills/files/content", contentFetches)
		}
		mu.Unlock()

		before := reqCount.Load()
		if _, err := src.Resource(ctx, "alpha", "../x"); err == nil {
			t.Errorf("relative escape accepted")
		}
		if _, err := src.Resource(ctx, "alpha", "/abs"); err == nil {
			t.Errorf("absolute path accepted")
		}
		if after := reqCount.Load(); after != before {
			t.Errorf("escape checks issued %d requests, want 0", after-before)
		}
		if _, err := src.Resource(ctx, "alpha", "nope.md"); !errors.Is(err, ErrNotFound) {
			t.Errorf("unknown resource err = %v, want ErrNotFound", err)
		}
	})

	t.Run("datasets", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requireAuth(t, r)
			if r.URL.Path != "/dataset-items" {
				t.Errorf("unexpected path %s", r.URL.Path)
				http.NotFound(w, r)
				return
			}
			q := r.URL.Query()
			if q.Get("datasetName") != "ds" || q.Get("limit") != "100" {
				t.Errorf("dataset query = %v", q)
			}
			switch q.Get("page") {
			case "1":
				writeJSON(w, `{"data":[{"id":"i1","status":"ACTIVE","input":"hello","expectedOutput":null},{"id":"i2","status":"ARCHIVED","input":"\"skip\"","expectedOutput":"\"nope\""}],"meta":{"page":1,"totalPages":2}}`)
			case "2":
				writeJSON(w, `{"data":[{"id":"i3","status":"ACTIVE","input":{"q":1},"expectedOutput":"42"}],"meta":{"page":2,"totalPages":2}}`)
			default:
				t.Errorf("unexpected dataset page %q", q.Get("page"))
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		cases, err := DatasetCases(ctx, testOptions(srv.URL), "ds")
		if err != nil {
			t.Fatalf("DatasetCases: %v", err)
		}
		if len(cases) != 2 {
			t.Fatalf("cases = %+v, want 2 active items", cases)
		}
		if cases[0].ID != "i1" || cases[0].Input != "hello" || cases[0].Expected != "" {
			t.Errorf("case 0 = id %q input %q expected %q, want i1 hello with empty expected", cases[0].ID, cases[0].Input, cases[0].Expected)
		}
		if cases[1].ID != "i3" || cases[1].Input != `{"q":1}` || cases[1].Expected != "42" {
			t.Errorf("case 1 = %+v, want i3 with marshalled input", cases[1])
		}
		for _, c := range cases {
			if !reflect.DeepEqual(c.Tags, []string{"langfuse:ds"}) {
				t.Errorf("case %s tags = %v, want [langfuse:ds]", c.ID, c.Tags)
			}
		}

		if _, err := DatasetCases(ctx, testOptions(srv.URL), ""); err == nil || !strings.Contains(err.Error(), "empty") {
			t.Errorf("empty dataset err = %v, want empty-name error", err)
		}
	})

	t.Run("export success", func(t *testing.T) {
		var mu sync.Mutex
		var posted capturedBatch
		srv := ingestionEchoServer(t, func(b capturedBatch) {
			mu.Lock()
			posted = b
			mu.Unlock()
		})
		defer srv.Close()

		dest, err := NewDestination(testOptions(srv.URL)...)
		if err != nil {
			t.Fatalf("NewDestination: %v", err)
		}
		rec := evalRecord("rec-1",
			types.EvalDimensionResult{Dimension: "accuracy", Status: types.EvalScored, Score: 0.9, Scale: types.ScaleUnit, Reason: "good"},
			types.EvalDimensionResult{Dimension: "latency", Status: types.EvalSkipped, ErrorCategory: types.EvalErrDisabled},
		)
		outcomes, err := dest.Export(ctx, []types.ExportRecord{rec})
		if err != nil {
			t.Fatalf("Export: %v", err)
		}
		if len(outcomes) != 1 || outcomes[0].ID != "rec-1" || outcomes[0].Status != types.OutcomeAccepted {
			t.Fatalf("outcomes = %+v, want rec-1 accepted", outcomes)
		}

		mu.Lock()
		defer mu.Unlock()
		if len(posted.Batch) != 1 {
			t.Fatalf("posted %d events, want 1", len(posted.Batch))
		}
		ev := posted.Batch[0]
		if ev.Type != "score-create" || ev.ID != "rec-1/accuracy" || ev.Body.ID != "rec-1/accuracy" {
			t.Errorf("event id/type = %s/%s body.id %s, want score-create rec-1/accuracy", ev.Type, ev.ID, ev.Body.ID)
		}
		if ev.Timestamp.IsZero() {
			t.Errorf("event timestamp zero")
		}
		if ev.Body.TraceID != "run-rec-1" || ev.Body.SessionID != "sess-1" || ev.Body.Name != "accuracy" {
			t.Errorf("event body identity = %+v", ev.Body)
		}
		if ev.Body.Value != 0.9 || ev.Body.DataType != "NUMERIC" || ev.Body.Comment != "good" {
			t.Errorf("event body score = %+v", ev.Body)
		}
		md := ev.Body.Metadata
		wantKeys := []string{"release_id", "variant", "flow", "evaluation_id", "sampling_probability", "evidence"}
		if len(md) != len(wantKeys) {
			t.Errorf("metadata keys = %v, want exactly %v", md, wantKeys)
		}
		for _, k := range wantKeys {
			if _, ok := md[k]; !ok {
				t.Errorf("metadata missing %s: %v", k, md)
			}
		}
		if md["release_id"] != "rel-1" || md["variant"] != "control" || md["flow"] != "chat" || md["evaluation_id"] != "eval-rec-1" {
			t.Errorf("metadata identity = %v", md)
		}
		if md["sampling_probability"] != 0.5 {
			t.Errorf("sampling_probability = %v, want 0.5", md["sampling_probability"])
		}
		wantEvidence := []any{map[string]any{"kind": "run_output", "ref": "run-rec-1"}}
		if !reflect.DeepEqual(md["evidence"], wantEvidence) {
			t.Errorf("evidence = %v, want %v (references only)", md["evidence"], wantEvidence)
		}
	})

	t.Run("export outcomes", func(t *testing.T) {
		errSpec := map[string][2]string{
			"rec-a/acc": {"500", "overloaded"},
			"rec-b/acc": {"400", "bad request"},
		}
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requireAuth(t, r)
			body, _ := io.ReadAll(r.Body)
			var posted capturedBatch
			if err := json.Unmarshal(body, &posted); err != nil {
				t.Errorf("decode ingestion body: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var sb strings.Builder
			sb.WriteString(`{"successes":[],"errors":[`)
			first := true
			for _, ev := range posted.Batch {
				spec, ok := errSpec[ev.ID]
				if !ok {
					continue
				}
				if !first {
					sb.WriteString(",")
				}
				first = false
				fmt.Fprintf(&sb, `{"id":%q,"status":%s,"message":%q}`, ev.ID, spec[0], spec[1])
			}
			sb.WriteString(`]}`)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, sb.String())
		}))
		defer srv.Close()

		dest, err := NewDestination(testOptions(srv.URL)...)
		if err != nil {
			t.Fatalf("NewDestination: %v", err)
		}
		recs := []types.ExportRecord{
			evalRecord("rec-a", types.EvalDimensionResult{Dimension: "acc", Status: types.EvalScored, Score: 0.7}),
			evalRecord("rec-b", types.EvalDimensionResult{Dimension: "acc", Status: types.EvalScored, Score: 0.6}),
			{SchemaVersion: types.CurrentExportSchemaVersion, ID: "rec-c", Signal: types.SignalSpan},
			{SchemaVersion: types.CurrentExportSchemaVersion, ID: "rec-d", Signal: types.SignalEval},
			evalRecord("rec-e", types.EvalDimensionResult{Dimension: "acc", Status: types.EvalSkipped, ErrorCategory: types.EvalErrDisabled}),
		}
		outcomes, err := dest.Export(ctx, recs)
		if err != nil {
			t.Fatalf("Export: %v", err)
		}
		got := outcomeByID(outcomes)
		if len(got) != len(recs) {
			t.Fatalf("got %d outcome rows, want %d", len(got), len(recs))
		}
		if o := got["rec-a"]; o.Status != types.OutcomeRetryable || o.Message != "ingestion rejected score event: status 500" {
			t.Errorf("rec-a = %+v, want retryable status 500", o)
		}
		if o := got["rec-b"]; o.Status != types.OutcomePermanent || o.Message != "ingestion rejected score event: status 400" {
			t.Errorf("rec-b = %+v, want permanent status 400", o)
		}
		for _, id := range []types.RecordID{"rec-c", "rec-d"} {
			if o := got[id]; o.Status != types.OutcomePermanent || o.Message != "unsupported signal" {
				t.Errorf("%s = %+v, want permanent unsupported signal", id, o)
			}
		}
		if o := got["rec-e"]; o.Status != types.OutcomeAccepted {
			t.Errorf("rec-e = %+v, want accepted without events", o)
		}
	})

	t.Run("export unauthorized", func(t *testing.T) {
		srv := failingServer(t, http.StatusUnauthorized)
		defer srv.Close()

		dest, err := NewDestination(testOptions(srv.URL)...)
		if err != nil {
			t.Fatalf("NewDestination: %v", err)
		}
		outcomes, err := dest.Export(ctx, []types.ExportRecord{
			evalRecord("rec-u", types.EvalDimensionResult{Dimension: "acc", Status: types.EvalScored, Score: 1}),
		})
		if err != nil {
			t.Fatalf("Export: %v", err)
		}
		if len(outcomes) != 1 || outcomes[0].Status != types.OutcomePermanent ||
			!strings.Contains(outcomes[0].Message, "unauthorized") {
			t.Errorf("outcomes = %+v err = %v, want permanent unauthorized", outcomes, err)
		}
	})

	t.Run("pipeline admission", func(t *testing.T) {
		dest, err := NewDestination(testOptions("http://127.0.0.1:1")...)
		if err != nil {
			t.Fatalf("NewDestination: %v", err)
		}
		pipe, err := telemetry.NewPipeline([]types.ExportDestination{dest}, telemetry.WithExportSignals(types.SignalEval))
		if err != nil {
			t.Fatalf("eval pipeline rejected: %v", err)
		}
		defer func() { _, _ = pipe.Shutdown(ctx) }()

		if _, err := telemetry.NewPipeline([]types.ExportDestination{dest}, telemetry.WithExportSignals(types.SignalSpan)); !errors.Is(err, types.ErrExportUnsupportedSignal) {
			t.Errorf("span-only pipeline err = %v, want ErrExportUnsupportedSignal", err)
		}
	})

	t.Run("sink lifecycle", func(t *testing.T) {
		failSrv := failingServer(t, http.StatusInternalServerError)
		defer failSrv.Close()

		dest, err := NewDestination(testOptions(failSrv.URL)...)
		if err != nil {
			t.Fatalf("NewDestination: %v", err)
		}
		pipe, err := telemetry.NewPipeline([]types.ExportDestination{dest}, telemetry.WithExportSignals(types.SignalEval))
		if err != nil {
			t.Fatalf("NewPipeline: %v", err)
		}
		rec := evalRecord("rec-pipe", types.EvalDimensionResult{Dimension: "acc", Status: types.EvalScored, Score: 0.5})
		if err := pipe.Ingest(ctx, "langfuse", []types.ExportRecord{rec}); err != nil {
			t.Fatalf("Ingest: %v", err)
		}
		work, _ := pipe.Flush(ctx)
		if work.Records < 1 || work.ByDestination["langfuse"] < 1 {
			t.Errorf("first flush unresolved = %+v, want retained records", work)
		}
		work, _ = pipe.Flush(ctx)
		if work.Records < 1 {
			t.Errorf("second flush unresolved = %+v, want records retained across flushes", work)
		}
		_, _ = pipe.Shutdown(ctx)

		dir := t.TempDir()
		spoolCfg := telemetry.SpoolConfig{
			ByteQuota:       1 << 20,
			SegmentBytes:    1 << 16,
			MaxPendingAge:   time.Minute,
			Retry:           telemetry.RetryPolicy{MaxAttempts: 3, Backoff: time.Millisecond, MaxBackoff: time.Second},
			Workers:         1,
			RequestDeadline: time.Second,
		}
		s1, err := telemetry.OpenSpool(dir, []types.ExportDestination{dest}, spoolCfg)
		if err != nil {
			t.Fatalf("OpenSpool: %v", err)
		}
		sink1 := telemetry.SpoolSink(s1)
		delivered := evalRecord("rec-9", types.EvalDimensionResult{Dimension: "accuracy", Status: types.EvalScored, Score: 0.8})
		if err := sink1.Ingest(ctx, "langfuse", []types.ExportRecord{delivered}); err != nil {
			t.Fatalf("spool ingest: %v", err)
		}
		f1, _ := sink1.Flush(ctx)
		if f1.Records < 1 {
			t.Errorf("spool flush = %+v, want undelivered record against failing server", f1)
		}
		if _, err := sink1.Shutdown(ctx); err != nil {
			t.Errorf("spool shutdown: %v", err)
		}

		var mu sync.Mutex
		replayed := map[string]bool{}
		healthy := ingestionEchoServer(t, func(b capturedBatch) {
			mu.Lock()
			for _, ev := range b.Batch {
				replayed[ev.ID] = true
			}
			mu.Unlock()
		})
		defer healthy.Close()

		destOK, err := NewDestination(testOptions(healthy.URL)...)
		if err != nil {
			t.Fatalf("NewDestination healthy: %v", err)
		}
		s2, err := telemetry.OpenSpool(dir, []types.ExportDestination{destOK}, spoolCfg)
		if err != nil {
			t.Fatalf("reopen spool: %v", err)
		}
		sink2 := telemetry.SpoolSink(s2)
		f2, _ := sink2.Flush(ctx)
		if f2.Records != 0 {
			t.Errorf("replay flush = %+v, want fully delivered", f2)
		}
		mu.Lock()
		if len(replayed) != 1 || !replayed["rec-9/accuracy"] {
			t.Errorf("replayed event ids = %v, want exactly rec-9/accuracy", replayed)
		}
		mu.Unlock()
		if _, err := sink2.Shutdown(ctx); err != nil {
			t.Errorf("replay shutdown: %v", err)
		}
	})

	t.Run("concurrency", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requireAuth(t, r)
			if r.URL.Path != "/v2/prompts/assist" {
				t.Errorf("unexpected path %s", r.URL.Path)
				http.NotFound(w, r)
				return
			}
			writeJSON(w, `{"name":"assist","version":7,"type":"text","prompt":"hello","labels":["production"]}`)
		}))
		defer srv.Close()

		var mu sync.Mutex
		replayed := map[string]bool{}
		echo := ingestionEchoServer(t, func(b capturedBatch) {
			mu.Lock()
			for _, ev := range b.Batch {
				replayed[ev.ID] = true
			}
			mu.Unlock()
		})
		defer echo.Close()

		src, err := NewPromptSource(testOptions(srv.URL)...)
		if err != nil {
			t.Fatalf("NewPromptSource: %v", err)
		}
		dest, err := NewDestination(testOptions(echo.URL)...)
		if err != nil {
			t.Fatalf("NewDestination: %v", err)
		}

		const n = 8
		var wg sync.WaitGroup
		prompts := make([]types.Prompt, n)
		perrs := make([]error, n)
		outs := make([][]types.RecordOutcome, n)
		xerrs := make([]error, n)
		for i := range n {
			wg.Add(2)
			go func(i int) {
				defer wg.Done()
				prompts[i], perrs[i] = src.Prompt(ctx, "assist", "production")
			}(i)
			go func(i int) {
				defer wg.Done()
				rec := evalRecord(fmt.Sprintf("rec-c%d", i),
					types.EvalDimensionResult{Dimension: fmt.Sprintf("acc-%d", i), Status: types.EvalScored, Score: float64(i) / n})
				outs[i], xerrs[i] = dest.Export(ctx, []types.ExportRecord{rec})
			}(i)
		}
		wg.Wait()

		want := types.Prompt{Name: "assist", Label: "production", Version: "7", Text: "hello"}
		for i := range n {
			if perrs[i] != nil {
				t.Errorf("prompt %d: %v", i, perrs[i])
				continue
			}
			if prompts[i] != want {
				t.Errorf("prompt %d = %+v, want %+v", i, prompts[i], want)
			}
			if xerrs[i] != nil {
				t.Errorf("export %d: %v", i, xerrs[i])
				continue
			}
			id := types.RecordID(fmt.Sprintf("rec-c%d", i))
			if len(outs[i]) != 1 || outs[i][0].ID != id || outs[i][0].Status != types.OutcomeAccepted {
				t.Errorf("export %d outcomes = %+v, want %s accepted", i, outs[i], id)
			}
		}
		mu.Lock()
		defer mu.Unlock()
		if len(replayed) != n {
			t.Errorf("replayed event ids = %v, want %d distinct", replayed, n)
		}
	})
}
