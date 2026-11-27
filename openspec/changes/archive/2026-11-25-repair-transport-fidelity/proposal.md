# Proposal

## Why

OpenAI silently skips image, audio and file blocks with neither provider ID nor data. Anthropic does the same for image and file. Anthropic already refuses unsupported audio with `ClassPermanent`.

OpenAI writes `Priority` inside `extra_body` in the raw request. The repository does not establish that any target gateway consumes that field. A configurable top-level field must not overwrite a governed field or a caller's `Extra` value.

Cache-drop reporting differs: OpenAI logs a dropped count, while Anthropic records `gohan.cache.breakpoints_dropped` through its telemetry seam. Both already calculate drops.

`httpapi` maps every authenticator error to 401. The host supplies the authenticator. An operational failure therefore looks like a credential rejection. Session ID entropy failure already fails closed in `InvokeFlow`; `synthKey` also propagates entropy errors.

## What Changes

- Refuse unresolved supported blob blocks before transport with `ClassPermanent`. Preserve Anthropic's existing unsupported-audio error.
- Make OpenAI priority encoding explicit and opt-in for a documented top-level gateway field. Reject missing or colliding configurations and `Extra` collisions before transport with `ClassPermanent`. Preserve all other governed fields.
- Report exact cache-break drop counts in both adapters using their existing telemetry mechanisms. Six breaks with cap four produce two drops.
- Distinguish an explicitly classified authenticator infrastructure failure from rejection. Preserve 401 for existing unclassified errors and invalid principals. Return a non-sensitive 503 for classified infrastructure failures, without invoking the stack.
- Preserve and test existing fail-closed entropy behavior. Do not claim a new failure mode or invent shipped authenticators.

## Capabilities

### New Capabilities

None.

### Modified Capabilities

- `model`: unresolved attachments, priority encoding and cache-drop reporting.
- `identity`: classified HTTP authenticator infrastructure failures.

## Impact

Provider request assembly, model profile configuration, HTTP authentication mapping, scenario bindings, ADR and changelog change. Unresolvable attachments and unconfigured priority calls fail instead of silently losing information. Existing unclassified authenticator errors retain their 401 mapping.
