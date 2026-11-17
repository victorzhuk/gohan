// Package openfeature implements the gohan flags port over the
// OpenFeature go-sdk. One client per domain answers the Bool, String and
// Int evaluations, and the adapter stamps each successful evaluation with
// its own observation instant: the SDK exposes no evaluation instant, so
// EvaluatedAt is the adapter's clock reading, never a provider-supplied
// time. A provider outage, an error reason or a missing evaluation falls
// back to the caller default with the zero stamp, so an SDK fallback can
// never look like a successful fresh evaluation and suspends live
// control instead of denying the run outright.
package openfeature
