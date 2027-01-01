# quickstart

A governed native conversation over a scripted model and memory stores.
One turn streams `Hello, ` and `quickstart!`, persists the user message and
assistant reply in a memory session log, and returns the four events the
test checks: two `TextDelta`, one `AssistantMessage` and one `Done`.

## Run

```sh
go -C examples run ./quickstart
```

## Test

```sh
go -C examples test -short -timeout 2m ./quickstart/
```

No network, no API keys.
