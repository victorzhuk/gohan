package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"time"

	"github.com/go-faster/jx"
	"github.com/victorzhuk/gohan/adapter/httpapi/gen"
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

func decodeMessage(m gen.Message) (gohan.Message, error) {
	blocks, err := decodeBlocks(m.Blocks)
	if err != nil {
		return gohan.Message{}, err
	}
	return gohan.Message{Role: types.RoleUser, Blocks: blocks}, nil
}

func decodeBlocks(in []gen.Block) ([]types.Block, error) {
	out := make([]types.Block, 0, len(in))
	for _, b := range in {
		tb, ok := b.GetTextBlock()
		if !ok {
			return nil, types.ErrInputInvalid
		}
		out = append(out, types.Text{Text: tb.Text})
	}
	return out, nil
}

func sessionMetaToGen(m stores.SessionMeta) gen.SessionMeta {
	out := gen.SessionMeta{
		ID:           m.ID,
		Title:        m.Title,
		TitleLocked:  m.TitleLocked,
		Archived:     m.Archived,
		Pinned:       m.Pinned,
		Flow:         m.Flow,
		Hold:         m.Hold,
		Messages:     m.Messages,
		CreatedAt:    m.CreatedAt,
		LastActivity: m.LastActivity,
	}
	switch m.Kind {
	case stores.SessionFork:
		out.Kind = gen.SessionMetaKindFork
	case stores.SessionChild:
		out.Kind = gen.SessionMetaKindChild
	case stores.SessionShadow:
		out.Kind = gen.SessionMetaKindShadow
	default:
		out.Kind = gen.SessionMetaKindPrimary
	}
	switch m.Control {
	case stores.ControlHandoffRequested:
		out.Control = gen.SessionMetaControlHandoffRequested
	case stores.ControlHuman:
		out.Control = gen.SessionMetaControlHuman
	default:
		out.Control = gen.SessionMetaControlAgent
	}
	if m.ForkedFrom != nil {
		out.ForkedFrom.SetTo(gen.SessionMetaForkedFrom{SessionID: m.ForkedFrom.SessionID, UpTo: m.ForkedFrom.UpTo})
	} else {
		out.ForkedFrom.SetToNull()
	}
	return out
}

func runViewToGen(v gohan.RunView) gen.RunView {
	out := gen.RunView{
		RunID:       v.RunID,
		SessionID:   v.SessionID,
		Flow:        v.Flow,
		Mode:        int(v.Mode),
		OperationID: v.OperationID,
		Seq:         v.Seq,
		StartedAt:   v.StartedAt,
		Heartbeat:   v.Heartbeat,
	}
	switch v.State {
	case stores.Suspended:
		out.State = gen.RunViewStateSuspended
	case stores.Resuming:
		out.State = gen.RunViewStateResuming
	case stores.Finished:
		out.State = gen.RunViewStateFinished
	case stores.Failed:
		out.State = gen.RunViewStateFailed
	default:
		out.State = gen.RunViewStateRunning
	}
	if v.Input != nil {
		out.Input.SetTo(resumeInputToGen(*v.Input))
	} else {
		out.Input.SetToNull()
	}
	return out
}

// rawJSON carries b verbatim; a required raw field with no bytes omits the
// property on the wire, so absence encodes as JSON null.
func rawJSON(b []byte) jx.Raw {
	if len(b) == 0 {
		return jx.Raw("null")
	}
	return jx.Raw(b)
}

func resumeInputToGen(in stores.ResumeInput) gen.ResumeInput {
	out := gen.ResumeInput{
		Reason:          in.Reason,
		ScopeTTLSeconds: int(in.ScopeTTL / time.Second),
	}
	switch in.Verdict {
	case stores.VerdictReject:
		out.Verdict = gen.ResumeInputVerdictReject
	case stores.VerdictEdit:
		out.Verdict = gen.ResumeInputVerdictEdit
	default:
		out.Verdict = gen.ResumeInputVerdictApprove
	}
	out.Args = rawJSON(in.Args)
	out.Data = rawJSON(in.Data)
	return out
}

type runRef struct {
	runID     string
	sessionID string
	flow      string
}

type eventFrame struct {
	Type      string    `json:"type"`
	Seq       int64     `json:"seq"`
	RunID     string    `json:"run_id"`
	SessionID string    `json:"session_id"`
	Flow      string    `json:"flow"`
	Time      time.Time `json:"time"`
	Payload   any       `json:"payload"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	buf, err := json.Marshal(v)
	if err != nil {
		writeProblem(w, types.ProblemOf(err))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(buf)
}

func writeFrame(w http.ResponseWriter, meta types.EventMeta, payload types.Event) error {
	name := reflect.TypeOf(payload).Name()
	data, err := json.Marshal(eventFrame{
		Type:      name,
		Seq:       meta.Seq,
		RunID:     meta.RunID,
		SessionID: meta.SessionID,
		Flow:      meta.Flow,
		Time:      meta.Time,
		Payload:   payload,
	})
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: %s\nid: %d\ndata: %s\n\n", name, meta.Seq, data)
	return err
}
