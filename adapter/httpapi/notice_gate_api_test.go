package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/victorzhuk/gohan/core/types"
)

// The webhook override rides a background run, so the gate's refusal must
// surface as the input-invalid problem before any run starts.
func TestSendRunWebhookGate(t *testing.T) {
	model := &scriptedModel{
		profile: types.ModelProfile{Name: "native"},
		turns:   []modelTurn{textTurn(1)},
	}
	f := newFixture(t, model)

	body := sendBody("notify me")
	body["webhook"] = "http://169.254.169.254/latest/meta-data/"
	res := f.postRun(t, "s-webhook", "?mode=background", body, nil)
	assertProblem(t, res, http.StatusUnprocessableEntity, "gohan.input_invalid")

	body = sendBody("notify me")
	body["webhook"] = "http:///hook"
	res = f.postRun(t, "s-webhook", "?mode=background", body, nil)
	assertProblem(t, res, http.StatusUnprocessableEntity, "gohan.input_invalid")
}
