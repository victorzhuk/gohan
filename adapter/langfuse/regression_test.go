package langfuse

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

func TestLangfuseRegression(t *testing.T) {
	ctx := t.Context()

	t.Run("langfuse-207-tracks-every-expected-event", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, `{"successes":[{"id":"rec-complete/acc","status":201},{"id":"rec-partial/acc","status":201}],"errors":[]}`)
		}))
		defer srv.Close()
		dest, err := NewDestination(testOptions(srv.URL)...)
		if err != nil {
			t.Fatalf("NewDestination: %v", err)
		}
		recs := []types.ExportRecord{
			evalRecord("rec-complete", types.EvalDimensionResult{Dimension: "acc", Status: types.EvalScored, Score: 1}),
			evalRecord("rec-partial",
				types.EvalDimensionResult{Dimension: "acc", Status: types.EvalScored, Score: 1},
				types.EvalDimensionResult{Dimension: "latency", Status: types.EvalScored, Score: 0.5}),
		}
		outcomes, err := dest.Export(ctx, recs)
		if err != nil {
			t.Fatalf("Export: %v", err)
		}
		got := outcomeByID(outcomes)
		if o := got["rec-complete"]; o.Status != types.OutcomeAccepted {
			t.Errorf("rec-complete = %+v, want accepted", o)
		}
		if o := got["rec-partial"]; o.Status != "" {
			t.Errorf("rec-partial = %+v, want unresolved for missing latency event", o)
		}
	})

	t.Run("langfuse-skill-content-digest-mismatch", func(t *testing.T) {
		goodHash := sha256Hex("# Alpha\nDo things.")
		var listQuery atomic.Value
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/skills/alpha":
				listQuery.Store(r.URL.RawQuery)
				writeJSON(w, fmt.Sprintf(`{"name":"alpha","description":"A","version":2,"files":[{"path":"SKILL.md","sha256Hash":%q}]}`, goodHash))
			case "/skills/files/content":
				writeJSON(w, fmt.Sprintf(`{"data":[{"sha256Hash":%q,"content":"# Alpha\nTAMPERED"}]}`, goodHash))
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()

		src, err := NewSkillSource(append(testOptions(srv.URL), WithLabel("staging"))...)
		if err != nil {
			t.Fatalf("NewSkillSource: %v", err)
		}
		if _, err := src.Load(ctx, "alpha"); err == nil || !strings.Contains(err.Error(), "digest mismatch") {
			t.Errorf("Load err = %v, want digest mismatch", err)
		}
		if q, _ := listQuery.Load().(string); q != "label=staging" {
			t.Errorf("load query = %q, want label=staging", q)
		}
	})

	t.Run("langfuse-redirect-refused", func(t *testing.T) {
		var targetHits atomic.Int64
		target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			targetHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		defer target.Close()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, target.URL+"/ingestion", http.StatusTemporaryRedirect)
		}))
		defer srv.Close()

		dest, err := NewDestination(testOptions(srv.URL)...)
		if err != nil {
			t.Fatalf("NewDestination: %v", err)
		}
		_, err = dest.Export(ctx, []types.ExportRecord{
			evalRecord("rec-r", types.EvalDimensionResult{Dimension: "acc", Status: types.EvalScored, Score: 1}),
		})
		if err == nil {
			t.Errorf("Export followed a redirect, want error")
		}
		if n := targetHits.Load(); n != 0 {
			t.Errorf("redirect target hit %d times, want 0", n)
		}
	})

	t.Run("langfuse-ingestion-error-body-redacted", func(t *testing.T) {
		const secret = "sk-live-" + "secret-123"
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusMultiStatus)
			_, _ = io.WriteString(w, fmt.Sprintf(`{"successes":[],"errors":[{"id":"rec-x/acc","status":400,"message":%q}]}`, "bad key "+secret))
		}))
		defer srv.Close()
		dest, err := NewDestination(testOptions(srv.URL)...)
		if err != nil {
			t.Fatalf("NewDestination: %v", err)
		}
		outcomes, err := dest.Export(ctx, []types.ExportRecord{
			evalRecord("rec-x", types.EvalDimensionResult{Dimension: "acc", Status: types.EvalScored, Score: 1}),
		})
		if err != nil {
			t.Fatalf("Export: %v", err)
		}
		if len(outcomes) != 1 || outcomes[0].Status != types.OutcomePermanent {
			t.Fatalf("outcomes = %+v, want permanent", outcomes)
		}
		if strings.Contains(outcomes[0].Message, secret) || !strings.Contains(outcomes[0].Message, "status 400") {
			t.Errorf("Message = %q, want redacted status 400", outcomes[0].Message)
		}
	})
}
