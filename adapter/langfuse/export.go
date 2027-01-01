package langfuse

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/victorzhuk/gohan/core/types"
)

// Destination is the Langfuse evaluation-export destination. It admits
// types.SignalEval only and translates ExportRecord.Eval to
// score-create ingestion events.
type Destination struct {
	client *client
}

// NewDestination returns the Langfuse evaluation-export destination.
func NewDestination(opts ...Option) (*Destination, error) {
	cfg, err := newConfig(opts...)
	if err != nil {
		return nil, err
	}
	return &Destination{client: newClient(cfg)}, nil
}

// Name returns the destination name pipelines register it under.
func (d *Destination) Name() string { return "langfuse" }

// Capabilities declares eval-only admission with ID deduplication and
// delta temporality.
func (d *Destination) Capabilities() types.DestinationCapabilities {
	return types.DestinationCapabilities{
		Signals:     []types.ExportSignalKind{types.SignalEval},
		Replay:      types.ReplayDedupByID,
		Temporality: types.TemporalityDelta,
	}
}

type ingestionRequest struct {
	Batch []scoreEvent `json:"batch"`
}

type ingestionResult struct {
	ID      string `json:"id"`
	Status  int    `json:"status"`
	Message string `json:"message,omitempty"`
}

type ingestionResponse struct {
	Successes []ingestionResult `json:"successes"`
	Errors    []ingestionResult `json:"errors"`
}

type scoreEvent struct {
	ID        string    `json:"id"`
	Timestamp time.Time `json:"timestamp"`
	Type      string    `json:"type"`
	Body      scoreBody `json:"body"`
}

type scoreBody struct {
	ID        string         `json:"id,omitempty"`
	TraceID   string         `json:"traceId"`
	SessionID string         `json:"sessionId,omitempty"`
	Name      string         `json:"name"`
	Value     float64        `json:"value"`
	DataType  string         `json:"dataType"`
	Comment   string         `json:"comment,omitempty"`
	Metadata  map[string]any `json:"metadata,omitempty"`
}

// Export delivers one ingestion batch per call. Records without every
// expected event acknowledged stay unresolved and are retried with their
// ID unchanged.
func (d *Destination) Export(ctx context.Context, recs []types.ExportRecord) ([]types.RecordOutcome, error) {
	events := make([]scoreEvent, 0, len(recs))
	outcomes := make([]types.RecordOutcome, len(recs))
	eventRecords := make(map[string]int, len(recs))
	expected := make([]map[string]struct{}, len(recs))
	var withEvents []int
	now := time.Now().UTC()
	for i := range recs {
		rec := &recs[i]
		if rec.Signal != types.SignalEval || rec.Eval == nil {
			outcomes[i] = types.RecordOutcome{ID: rec.ID, Status: types.OutcomePermanent, Message: "unsupported signal"}
			continue
		}
		eval := rec.Eval
		scored := false
		for _, result := range eval.Results {
			if result.Status != types.EvalScored {
				continue
			}
			id := string(rec.ID) + "/" + result.Dimension
			events = append(events, scoreEvent{
				ID:        id,
				Timestamp: now,
				Type:      "score-create",
				Body: scoreBody{
					ID:        id,
					TraceID:   eval.RunID,
					SessionID: eval.SessionID,
					Name:      result.Dimension,
					Value:     result.Score,
					DataType:  "NUMERIC",
					Comment:   result.Reason,
					Metadata: map[string]any{
						"release_id":           eval.ReleaseID,
						"variant":              eval.Variant,
						"flow":                 eval.Flow,
						"evaluation_id":        eval.EvaluationID,
						"sampling_probability": eval.Sampling.Probability,
						"evidence":             eval.Evidence,
					},
				},
			})
			eventRecords[id] = i
			if expected[i] == nil {
				expected[i] = make(map[string]struct{})
			}
			expected[i][id] = struct{}{}
			scored = true
		}
		if !scored {
			outcomes[i] = types.RecordOutcome{ID: rec.ID, Status: types.OutcomeAccepted}
			continue
		}
		withEvents = append(withEvents, i)
	}
	if len(events) == 0 {
		return outcomes, nil
	}
	status, body, err := d.client.call(ctx, "export", http.MethodPost, "/ingestion", ingestionRequest{Batch: events})
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return outcomes, fmt.Errorf("gohan/langfuse: export: %w", ctxErr)
		}
		if errors.Is(err, ErrUnauthorized) {
			for _, i := range withEvents {
				outcomes[i] = types.RecordOutcome{ID: recs[i].ID, Status: types.OutcomePermanent, Message: err.Error()}
			}
			return outcomes, nil
		}
		return outcomes, err
	}
	if status != http.StatusMultiStatus {
		for _, i := range withEvents {
			outcomes[i] = types.RecordOutcome{ID: recs[i].ID, Status: types.OutcomeAccepted}
		}
		return outcomes, nil
	}
	var res ingestionResponse
	if err := json.Unmarshal(body, &res); err != nil {
		return outcomes, fmt.Errorf("gohan/langfuse: export: decode 207 response: %w", err)
	}
	succeeded := make(map[string]bool, len(res.Successes))
	for _, s := range res.Successes {
		if _, ok := eventRecords[s.ID]; ok {
			succeeded[s.ID] = true
		}
	}
	for _, e := range res.Errors {
		i, ok := eventRecords[e.ID]
		if !ok {
			continue
		}
		status := types.OutcomePermanent
		if e.Status == http.StatusTooManyRequests || e.Status >= 500 {
			status = types.OutcomeRetryable
		}
		if outcomes[i].Status == types.OutcomeRetryable && status == types.OutcomePermanent {
			continue
		}
		outcomes[i] = types.RecordOutcome{ID: recs[i].ID, Status: status, Message: ingestionFailure(e.Status)}
	}
	for _, i := range withEvents {
		if outcomes[i].Status != "" {
			continue
		}
		complete := true
		for id := range expected[i] {
			if !succeeded[id] {
				complete = false
				break
			}
		}
		if complete {
			outcomes[i] = types.RecordOutcome{ID: recs[i].ID, Status: types.OutcomeAccepted}
			continue
		}
		outcomes[i] = types.RecordOutcome{ID: recs[i].ID}
	}
	return outcomes, nil
}

// ingestionFailure replaces the server-controlled error body with a fixed
// reason and the numeric status, so credentials or eval content echoed by
// the server never reach delivery diagnostics.
func ingestionFailure(status int) string {
	return fmt.Sprintf("ingestion rejected score event: status %d", status)
}
