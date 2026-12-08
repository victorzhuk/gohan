## MODIFIED Requirements

### Requirement: Retry-After parsing preserves fallback

Providers and the webhook sink SHALL accept positive delay seconds and future HTTP dates. Invalid values SHALL include expired dates, nonpositive seconds and duration overflow. OpenAI SHALL try its reset headers when `Retry-After` is absent or invalid. The webhook SHALL use its injected clock for dates.

A retry that honours a positive `Retry-After` MUST wait for the lesser of the provider delay and the policy's maximum backoff. It MUST NOT start another attempt if that wait reaches or exceeds the call deadline. The standard model chain honours positive provider delays and otherwise uses exponential backoff.

#### Scenario: Valid retry metadata produces a delay
ID: `model.retry-after-valid-delay`
- WHEN `Retry-After` is seven seconds or a future HTTP date
- THEN each consumer reports the corresponding positive delay
- WHEN the value is absent, malformed, expired, nonpositive or overflows a duration
- THEN it is invalid and OpenAI may use a valid reset header

#### Scenario: honoured retry-after is capped
ID: `model.retry-after-capped`
- **WHEN** a provider supplies a positive `Retry-After` above or below the retry policy's maximum backoff
- **THEN** the retry waits exactly the lesser of the provider delay and the policy maximum
- **WHEN** the capped delay reaches or exceeds the call's remaining deadline
- **THEN** no retry starts and the attempt fails over or returns instead of waiting zero
- **WHEN** the policy's maximum backoff is configured nonpositive
- **THEN** the cap resolves to the documented default maximum and the wait stays bounded
