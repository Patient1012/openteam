# OpenTeam (Go core)

OpenTeam is an open-source platform for orchestrating multiple independent AI
agents. This repository contains the **Go core only**: process management, a
universal harness interface, events, tasks, configuration, and persistence.
The TUI is a client of this core and is intentionally not part of it.

Status: **Phase 3 Lua configuration layer complete**. The core starts a mock
harness as a headless subprocess, sends it a message, receives typed events,
records the task result in SQLite, and shuts the process down cleanly. Clients
can submit tasks asynchronously, run a bounded worker pool, delegate child
tasks, recover pending tasks after a restart, and shut down deterministically.
Configuration can be written in JSON or in a sandboxed Lua DSL. No Pi,
OpenCode, provider, TUI, or extension system is included yet.

Repository: https://github.com/Patient1012/openteam

See [PLAN.md](PLAN.md), [ARCHITECTURE.md](ARCHITECTURE.md), and
[DECISIONS.md](DECISIONS.md) for the implementation plan, boundaries, and design
rationale.

## Layout

```text
cmd/openteam/              headless CLI client
cmd/mockharness/           mock harness process for tests and demos
internal/core/             agent definitions/instances, tasks, sessions, IDs
internal/message/          harness-neutral message format
internal/event/            typed events and in-process bus
internal/harness/          universal interface, capabilities, registry
internal/harness/mock/     in-process mock harness
internal/harness/linejson/ newline-delimited JSON protocol adapter
internal/harness/mockhost/ shared mock process protocol implementation
internal/process/          local os/exec subprocess lifecycle
internal/store/            persistence interface + SQLite implementation
internal/config/           declarative JSON configuration and Lua DSL
internal/lua/              embedded Lua runtime with an allow-listed sandbox
internal/coordinator/      task execution and result recording
internal/app/              composition root used by clients
```

## Requirements

- Go 1.27 or newer
- No CGO requirement (SQLite driver is pure Go)

## Quick start

```sh
go build -o bin/mockharness ./cmd/mockharness
go build -o bin/openteam ./cmd/openteam
cp config.example.json openteam.json
./bin/openteam run -config openteam.json -agent assistant -message hello
```

Expected output:

```text
task <id>: completed
echo: hello
```

Agent definitions come from JSON or Lua config; instances, sessions, tasks
(including parent/child links), and results are persisted in SQLite.

### Async API (Go clients)

`App.Run` still executes one task inline for the CLI. For async work:

```go
task, _ := coreAPI.Submit(ctx, "assistant", "inspect this")
child, _ := coreAPI.Delegate(ctx, task.ID, "assistant", "check details")
go func() { _ = coreAPI.Serve(ctx) }() // blocking worker pool
state, _ := coreAPI.Status(ctx, task.ID)
_ = coreAPI.Shutdown(ctx)             // cancels in-flight work and waits
```

`max_concurrent` in config controls the worker pool size (default 1).

## Configuration

JSON is selected for every path except `.lua` files:

```json
{
  "database_path": ".openteam/openteam.db",
  "default_harness": "mock",
  "max_concurrent": 2,
  "harnesses": {
    "mock": {
      "type": "linejson",
      "command": "./bin/mockharness"
    }
  },
  "agents": {
    "assistant": {
      "harness": "mock",
      "instructions": "You are a helpful assistant."
    }
  }
}
```

`harnesses` entries are named configurations used by agents. `type` selects a
registered adapter (`linejson` or `mock`). Capability hints can be supplied in
`options`, for example `"sessions": "false"`. `max_concurrent` is the async
worker limit.

### Lua configuration

A `.lua` file uses the same fields through three Go callbacks. See
[config.example.lua](config.example.lua) for a complete file:

```lua
config {data_dir = ".openteam", default_harness = "mock", max_concurrent = 2}

harness("mock", {
    type = "linejson",
    command = "./bin/mockharness",
    options = {sessions = "false"},
})

agent("assistant", {
    harness = "mock",
    instructions = "You are a helpful assistant.",
})
```

The Lua state opens only safe `base`, `string`, `table`, and `math` libraries.
`os`, `io`, `package`, `debug`, `require`, `load*`, and `dofile` raise explicit
sandbox errors, `print` is a no-op, and each load is bounded by a two-second
context. Unknown fields or wrong types fail at load time rather than being
silently ignored. Lua here is for trusted configuration data only; agent-authored
scripts, workflows, and extensions are future phases.

## Testing

```sh
go test ./...
go test -race ./...
go vet ./...
```

The end-to-end test in `internal/app` uses the test-binary helper-process
pattern to start the mock host, then verifies emitted events, the persisted
`"echo: hello"` result, the stopped instance, and clean shutdown.

## Roadmap

1. Phase 1 — foundation and vertical slice (complete).
2. Phase 2 — async task pump, delegation, cancellation (complete).
3. Phase 3 — Lua configuration and sandbox (complete).
4. Phase 4 — one real harness adapter (Pi or OpenCode).
5. Phase 5 — remote execution and out-of-process extensions.
