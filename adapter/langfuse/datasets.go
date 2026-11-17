package langfuse

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"

	"github.com/victorzhuk/gohan/std/evals"
)

type datasetItem struct {
	ID             string          `json:"id"`
	Status         string          `json:"status"`
	Input          json.RawMessage `json:"input"`
	ExpectedOutput json.RawMessage `json:"expectedOutput"`
	Metadata       json.RawMessage `json:"metadata,omitempty"`
}

type datasetItemsResponse struct {
	Data []datasetItem `json:"data"`
	Meta pageMeta      `json:"meta"`
}

// DatasetCases returns the active items of one Langfuse dataset as
// evals cases, page by page.
func DatasetCases(ctx context.Context, opts []Option, dataset string) ([]evals.Case, error) {
	if dataset == "" {
		return nil, fmt.Errorf("gohan/langfuse: dataset name is empty")
	}
	cfg, err := newConfig(opts...)
	if err != nil {
		return nil, err
	}
	c := newClient(cfg)
	var cases []evals.Case
	for page := 1; ; page++ {
		q := url.Values{}
		q.Set("datasetName", dataset)
		q.Set("page", strconv.Itoa(page))
		q.Set("limit", "100")
		var res datasetItemsResponse
		if err := c.get(ctx, "dataset items", "/dataset-items?"+q.Encode(), &res); err != nil {
			return nil, err
		}
		for _, item := range res.Data {
			if item.Status != "ACTIVE" {
				continue
			}
			cases = append(cases, evals.Case{
				ID:       item.ID,
				Input:    renderJSON(item.Input),
				Expected: renderJSON(item.ExpectedOutput),
				Tags:     []string{"langfuse:" + dataset},
			})
		}
		if page >= res.Meta.TotalPages {
			break
		}
	}
	return cases, nil
}

// renderJSON passes JSON strings through unchanged and keeps every
// other JSON value in its marshalled form; nil expected output stays
// empty.
func renderJSON(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return string(raw)
	}
	return string(b)
}
