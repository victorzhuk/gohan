// Package admission carries the admission-refusal sentinel and classifier
// shared by the retry and route middleware.
package admission

import (
	"errors"

	"github.com/victorzhuk/gohan/core/types"
)

// ErrAdmissionDenied reports an attempt an endpoint refused before its
// provider was entered: the half-open probe was held or a limiter denied
// admission. Such a refusal is no endpoint failure and, before the first
// chunk, moves the call to the next candidate.
var ErrAdmissionDenied = errors.New("admission denied")

// inFlightLimit is the limit name the local bulkhead denies admission with
// (std/limit's max_in_flight slot denial). A limit error of any other name
// is a genuine provider outcome, not a refusal of this attempt.
const inFlightLimit = "max_in_flight"

// IsRefusal reports whether err is an admission refusal: the breaker's
// half-open slot or the local bulkhead's maximum in-flight denied the
// attempt before the provider was entered.
func IsRefusal(err error) bool {
	if errors.Is(err, ErrAdmissionDenied) {
		return true
	}
	e, ok := errors.AsType[*types.LimitExceededError](err)
	return ok && e.Limit == inFlightLimit
}
