package flow

import (
	"encoding/json"

	"github.com/victorzhuk/gohan/core/types"
)

// inputBlocks renders a flow input into request blocks: a string stays one
// text block, block slices pass through, anything else marshals to one JSON
// text block.
func inputBlocks[In any](in In) ([]types.Block, error) {
	switch v := any(in).(type) {
	case string:
		return []types.Block{types.Text{Text: v}}, nil
	case []types.Block:
		return v, nil
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	return []types.Block{types.Text{Text: string(raw)}}, nil
}
