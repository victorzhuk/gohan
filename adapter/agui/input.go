package agui

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strconv"

	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

var errTrailingInput = fmt.Errorf("agui: trailing data after run input: %w", types.ErrInputInvalid)

// resumeDecision resolves the interrupt answer in an input. resolved
// delivers the payload; any other status rejects with "cancelled". An
// input without an interrupt id reports ok false. Unknown actions and
// malformed edit or delivery payloads are refused before resume.
func resumeDecision(in RunAgentInput) (types.ResumeToken, stores.ResumeInput, bool, error) {
	if in.Resume == nil || in.Resume.InterruptID == "" {
		return "", stores.ResumeInput{}, false, nil
	}
	token := types.ResumeToken(in.Resume.InterruptID)
	switch in.Resume.Action {
	case "approve":
		return token, gohan.Approve(), true, nil
	case "reject":
		return token, gohan.Reject("cancelled"), true, nil
	case "edit":
		if err := validateEditArgs(in.Resume.Payload); err != nil {
			return "", stores.ResumeInput{}, false, fmt.Errorf("agui: malformed edit arguments: %w", err)
		}
		return token, gohan.EditArgs(in.Resume.Payload), true, nil
	case "deliver":
		if err := validateDelivered(in.Resume.Payload); err != nil {
			return "", stores.ResumeInput{}, false, fmt.Errorf("agui: malformed delivery payload: %w", err)
		}
		return token, gohan.Deliver(in.Resume.Payload), true, nil
	default:
		return "", stores.ResumeInput{}, false, fmt.Errorf("agui: unknown resume action %q: %w", in.Resume.Action, types.ErrInputInvalid)
	}
}

// validateEditArgs accepts one edited-arguments JSON object.
func validateEditArgs(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || trimmed[0] != '{' || !json.Valid(trimmed) {
		return types.ErrInputInvalid
	}
	return nil
}

// validateDelivered accepts one non-empty JSON delivery value.
func validateDelivered(raw json.RawMessage) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || !json.Valid(trimmed) {
		return types.ErrInputInvalid
	}
	return nil
}

// operationKey names the idempotency key for one AG-UI run. The thread
// length prefixes its value so a delimiter inside either id cannot alias
// another pair.
func operationKey(in RunAgentInput) string {
	return "agui:" + strconv.Itoa(len(in.ThreadID)) + ":" + in.ThreadID + ":" + in.RunID
}
