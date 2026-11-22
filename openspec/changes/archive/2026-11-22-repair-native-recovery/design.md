# Design

## Decisions

1. **One backend decision per run.** Select an explicit `WithRecoveryRuntime` entry first. Otherwise select the native runtime for a resolved native definition. Foreign and unknown flows without a registered backend retain the existing abandonment behavior. Apply this order in stale, consumed, and preempted paths. `driveRecovered` currently replaces the selected runtime for resolved native and foreign definitions. Correct that path as well as checkpoint decoding so an explicit override actually drives the run. Retain the configured agent, limits, principal, journal and lifecycle.

2. **Live and recovered decisions have one contract.** A consumed checkpoint with `Child` routes its recorded decision to the child, not `applyResume` on the parent. Follow the live path for child re-suspension, errors, settlement, history reload, authorization and approval lineage. A non-chained edit changes only the active request and preserves the queue tail, approval generation and invalidation rules. Do not assume that changing `st.Pending` alone updates the native batch continuation.

3. **Recovery remains idempotent.** Token-fenced acquisition and recorded consumption remain authoritative. A repeated sweep or crash between child completion and parent settlement must not repeat a child effect or append a duplicate result. Use durable state and existing journal and version semantics. Fail closed when durable state cannot establish the outcome. Do not consume an obsolete token or automatically approve a human decision.

4. **Isolate failures without hiding cancellation.** Collect per-run errors in preempted, stale and consumed passes. Continue independent candidates and required later discovery and cleanup when the context remains usable. Join per-run, discovery and cleanup errors without losing their causes. Stop new work when the context is canceled and return its cause with errors already collected. Preserve the existing order of passes and roots before children.

5. **Classify acquisition refusals by actual store contracts.** Expected competing lease and token-fence refusals remain benign. Distinguish `ErrRunActive`, `ErrRunNotActive`, and `ErrTokenMismatch` where each operation defines them. Do not classify arbitrary store failures as races. Count and report non-race reclaim and resume-lease failures once per failed operation. Keep the recorded consumption available for a later sweep.

6. **Cancel the located run.** The local `find` result synthesizes a run without `Mode`. A conversation's shadow flag identifies its own local shadow run, but the cross-instance lookup can return a stored run. Preserve correct behavior for both paths. Signal the selected run after authorization. Do not wait on the primary session lease for a shadow run. Keep the normal lease wait for a primary run.

7. **Document the decision.** Add an ADR using an available identifier. Record the override order and consumed-decision parity. Update architecture text without claiming a nonexistent opt-out from derived native recovery.

## Verification

- Exercise stale, consumed and preempted recovery with a resolved native definition and valid run limits. Assert an explicit runtime override is used for decoding and execution. Cover foreign and unregistered flows.
- Compare live and recovered delivery, approval, rejection and edit behavior. Cover child re-suspension, queue tails and history reload. Inject crashes around child completion and parent settlement. Repeat recovery and assert effects and results are not duplicated.
- Inject independent failures in each pass, discovery and cleanup. Check joined causes, later candidates, expected contention, cancellation and subsequent recovery.
- Test local and cross-instance cancellation of shadow and primary runs with authorization and lease-holder witnesses.
- Preserve every existing recovery scenario and run the required closure gates in tasks.
