## ADDED Requirements

### Requirement: Run finished carries the stop reason

AG-UI SHALL report the run's stop reason in `RUN_FINISHED.metadata.stop_reason`.

#### Scenario: Report a limit stop
ID: `agui.run-finished-carries-stop-reason`
- WHEN a run ends `Done{Reason: StopLimit}`
- THEN `RUN_FINISHED.metadata.stop_reason` equals `"limit"`
