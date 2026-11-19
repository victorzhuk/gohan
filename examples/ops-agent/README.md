# ops-agent

An internal chat-ops bot on the governed conversation. The on-call engineer asks for a cluster read and a deployment restart: `flow.Route` dispatches the request over its intent, the read-only leg runs the fixture cluster read, the bounded read-only host command and the deferred untrusted runbook tool and closes with the pod state, the restart leg runs the same reads and then suspends until a second principal approves the resume, and every decision lands in the audit log. A live kill switch behind the flags control denies the restart and the next model call while raised, and a per-principal pending cap bounds how many approvals may be open at once. When the incident is over, `stores.Reconstruct` joins the audit log and the session log into the ordered decision trail with its owner. The imported MCP-shaped tool is declared `Untrusted` with its declared side effect capped to `ReadOnly` at import, and the taint window denies a call whose arguments quote untrusted session content when that call can exfiltrate, asks on any other side effect, and allows trusted read-only calls.

Everything runs in memory: no cluster, no daemon, no container runtime, no network, no API keys.

## Run it

From the repository root:

```sh
go -C examples run ./ops-agent
```

## Test it

```sh
go -C examples test -run '^TestOpsAgentOffline$' ./ops-agent/
```

Neither command reaches a network, a container runtime or an API key.

## Requirements → scenario ids

| Requirement | Scenario id | Owning subtest | Example reaches it |
|---|---|---|---|
| `tools` host runner safety (R14) | no id of its own | `TestOpsAgentOffline/exec-safety` | Unacknowledged construction reports `HostExecAcknowledged() == false`, acknowledged construction reports true, an unset effect raises a `ReadOnly` declaration to `SideEffect` while `WithEffect(ReadOnly)` keeps it, and an acknowledged bounded read-only argv command runs with its output captured. |
| `tools` pinned manifest (R5f) | no id of its own | `TestOpsAgentOffline/tool-policy-and-pinned-manifest` | `ManifestOf` pins the incident's four fixture specs, `CheckPinnedManifest` accepts the unchanged set and refuses a changed description with `ErrManifestDrift` naming the tool; the imported runbook registers `Untrusted`, `Deferred` and capped to `ReadOnly` by `ApplyToolPolicy`. |
| `identity` per-principal scopes (R8) | no id of its own | `TestOpsAgentOffline/scopes-and-identity` | The gate refuses a principal without the tool scope and names the missing scope; the same call with the scope passes; the audit record carries the subject. |
| `stores` audit reconstruction (R5m) | no id of its own | `TestOpsAgentOffline/audit-reconstruction` | The routed read and restart legs produce a reconstructed trail that carries the bounded exec read and the deferred effect-capped untrusted tool's allowed decisions, whose restart decisions read ask, approved, allowed in order, with the operator as session owner. |
| `flow` route dispatch | `flow.route-selects-subflow` | `TestOpsAgentOffline/audit-reconstruction` | `flow.Route` selects the leg from the decider's intent value: the restart request runs the approval-gated leg, the read request the read-only leg; both legs are real flows over one governed conversation and the subtest drives both. |
| `permission` pending cap (`MaxPendingApprovals`) | no id of its own | `TestOpsAgentOffline/pending-approval-cap` | `NewPendingLimiter(1)` admits one pending approval, refuses the second with `Limit: "pending_approvals"`, and admits again after `Release`. |
| `flags` live kill switch | no id of its own | `TestOpsAgentOffline/kill-switch` | A raised flag denies the restart through the live-control check and the deny lands in the audit; `ModelStep` refuses the model call without calling next; after the flag lowers, the same call asks and the step passes. |
| `taint` untrusted tools | no id of its own | `TestOpsAgentOffline/taint-untrusted-tools` | An `Untrusted` exfil-capable MCP-shaped tool whose arguments quote the taint window is refused by the taint hook with `TaintDenied`; the same arguments over a trusted read-only tool are allowed. |

## Public paths the example calls

- `github.com/victorzhuk/gohan/core`: `Build`, `NewNativeConversation`, `Conversation.Send`, `Conversation.Resume`, `Approve`, `ApplyToolPolicy`, `ToolPolicy`, `FlowFunc`
- `github.com/victorzhuk/gohan/core/permission`: `DecideCall`, `WithTaintHook`, `WithLiveControl`, `ToolInvocation`, `Decision`
- `github.com/victorzhuk/gohan/core/stores`: `MemorySessionLog`, `MemoryAuditLog`, `MemoryRuns`, `MemoryEventLog`, `MemoryCheckpoints`, `Reconstruct`, `AuditRecord`
- `github.com/victorzhuk/gohan/core/types`: `WithPrincipal`, `WithTaintWindow`, `ToolSpec`, `ApprovalFrom`
- `github.com/victorzhuk/gohan/std`: `Defaults`, `ExplainHandler`, `ManifestOf`, `CheckPinnedManifest`
- `github.com/victorzhuk/gohan/std/flags`: `Control`, `GateCheck`, `ModelStep`
- `github.com/victorzhuk/gohan/std/flow`: `Route`
- `github.com/victorzhuk/gohan/std/permission`: `NewPendingLimiter`
- `github.com/victorzhuk/gohan/std/taint`: `New`, `TaintPolicy`
- `github.com/victorzhuk/gohan/std/tool/exec`: `New`, `AllowHostExec`, `WithEffect`, `WithTimeout`
- `github.com/victorzhuk/gohan/testkit/gohantest`: `NewFakeTool`

## Fixtures

- `incidentScript` is the scripted model: it inspects the assembled history, runs the reads in order (the fixture cluster read, the host exec command, the deferred untrusted runbook), calls the restart when the request asks for one, and closes the turn once every call has a result. It is stateless, so one instance serves every send.
- `kubectlGet` is a `gohantest.NewFakeTool` read standing in for `kubectl get`; the cluster state is fixed text.
- `kubectlVersion` is the bounded read-only host command behind `std/tool/exec`: argv built per call, the process's own working directory, a two-second timeout, `AllowHostExec` acknowledged; the command is `/bin/echo` over fixed text.
- `restartCall` is the restart side effect; its counter tells an executed restart from a refused one.
- `runbookCall` is the imported MCP-shaped tool: declared `SideEffect` and `Untrusted`, registered `Deferred` with the declared effect capped to `ReadOnly` by `gohan.ApplyToolPolicy`, exactly the import path `adapter/mcp` applies.
- `incidentRoute` dispatches the incident through `flow.Route` over the operator's intent: the `read` leg closes after the reads, the `restart` leg suspends for the approval and hands back the resume token; both legs are `gohan.FlowFunc` flows over one conversation.
- `flipFlags` is the in-process flag store the kill switch reads; the demo raises and lowers the flag between calls.
- `auditDecider` is the flow's tool policy and audit scribe: read-only calls pass, side effects ask, and an approval on the resumed run is recorded with its approver before the call is allowed.
- `killSeam` routes the `flags.Control` check for the restart tool and records every deny in the audit.
- `opsPrincipal` and `approverPrincipal` are the two fixture humans; only the approver holds the approval scope.

## `explain`

```sh
go -C examples run ./ops-agent explain
```

Builds the same incident stack and serves it through `std.ExplainHandler` at `/explain?flow=ops_agent`: the resolved configuration of the `ops_agent` flow as JSON, indented when stdout is a terminal. No model call runs and no run budget is spent.

## Blocked legs

| Leg | Status | Unblock condition |
|---|---|---|
| Real MCP client leg (`interop`) | unproven; the untrusted MCP-shaped tool above is a fixture spec, no MCP client runs | an MCP server fixture reachable from the example, or `adapter/mcp` wired into the examples module |
