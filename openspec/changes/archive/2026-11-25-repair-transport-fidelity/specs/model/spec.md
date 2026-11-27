## ADDED Requirements

### Requirement: Supported attachment reference is resolvable

OpenAI SHALL refuse image, audio and file blocks without a provider ID or data. Anthropic SHALL refuse image and file blocks without a provider ID or data. Each refusal SHALL return `*ModelError` with `ClassPermanent` before sending a request. Anthropic's unsupported audio refusal SHALL retain `ClassPermanent`.

#### Scenario: OpenAI refuses an unresolved attachment
ID: `model.openai-unresolved-blob-refused`
- WHEN an OpenAI request contains an image, audio or file block without a provider ID or data
- THEN assembly returns `ClassPermanent` and sends no request

#### Scenario: Anthropic refuses an unresolved attachment
ID: `model.anthropic-unresolved-blob-refused`
- WHEN an Anthropic request contains an image or file block without a provider ID or data
- THEN assembly returns `ClassPermanent` and sends no request

### Requirement: OpenAI priority wire field

OpenAI SHALL encode nonzero `Options.Priority` only in an explicitly configured top-level field. It SHALL reject an absent field, an adapter-owned field collision or an `Extra` collision with `ClassPermanent` before transport. It SHALL preserve the values of all adapter-owned fields.

#### Scenario: Priority uses its configured field
ID: `model.openai-priority-encoded`
- WHEN a request sets priority and the profile configures a noncolliding top-level field
- THEN the request body contains priority in that field and preserves the other fields

#### Scenario: Priority has no configured field
ID: `model.openai-priority-field-missing`
- WHEN a request sets priority and the profile configures no priority field
- THEN assembly returns `ClassPermanent` and sends no request

#### Scenario: Priority field collides
ID: `model.openai-priority-field-collision`
- WHEN a configured priority field names an adapter-owned field or an `Extra` key
- THEN assembly returns `ClassPermanent` and sends no request

### Requirement: Provider cache drop counts

OpenAI and Anthropic SHALL report the number of dropped `CacheBreak` blocks through `gohan.cache.breakpoints_dropped`. Each adapter SHALL preserve the ordered markers allowed by the configured explicit-cache cap.

#### Scenario: OpenAI counts excess cache breaks
ID: `model.openai-cache-break-drop-counted`
- WHEN an OpenAI request has six cache breaks and an explicit-cache cap of four
- THEN four markers are sent and the reported drop count is two

#### Scenario: Anthropic counts excess cache breaks
ID: `model.anthropic-cache-break-drop-counted`
- WHEN an Anthropic request has six cache breaks and an explicit-cache cap of four
- THEN four markers are sent and the reported drop count is two
