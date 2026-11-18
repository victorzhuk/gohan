package agui

import (
	gohan "github.com/victorzhuk/gohan/core"
	"github.com/victorzhuk/gohan/core/stores"
	"github.com/victorzhuk/gohan/core/types"
)

// resumeDecision resolves the interrupt answer in an input. resolved
// delivers the payload; any other status rejects with "cancelled". An
// input without an interrupt id reports false.
func resumeDecision(in RunAgentInput) (types.ResumeToken, stores.ResumeInput, bool) {
	if in.Resume == nil || in.Resume.InterruptID == "" {
		return "", stores.ResumeInput{}, false
	}
	token := types.ResumeToken(in.Resume.InterruptID)
	if in.Resume.Status == "resolved" {
		return token, gohan.Deliver(in.Resume.Payload), true
	}
	return token, gohan.Reject("cancelled"), true
}

// operationKey names the idempotency key for one AG-UI run.
func operationKey(in RunAgentInput) string {
	return "agui:" + in.ThreadID + ":" + in.RunID
}
