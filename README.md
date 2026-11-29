# OpenTeam (Go core)

OpenTeam is an open-source platform for orchestrating multiple independent AI
agents. This repository contains the **Go core only**: process management, a
universal harness interface, events, tasks, configuration, and persistence.
The TUI is a client of this core and is intentionally not part of it.

Status: **Phase 4 real adapters implemented**. The core starts a harness as a
headless subprocess, sends it a message, receives typed events, records the
task result in SQLite, and shuts the process down cleanly. Clients can submit
tasks asynchronously, run a bounded worker pool, delegate child tasks, recover
pending tasks after a restart, and shut down deterministically. Configuration
can be written in JSON or in a sandboxed Lua DSL, which selects a harness like
a plugin. Real OpenCode (ACP v1) and Pi (RPC JSONL) adapters are verified against
mock hosts; live provider smoke tests are still pending. No TUI or extension
system is included yet.

Repository: https://github.com/Patient1012/openteam

See [PLAN.md](PLAN.md), [ARCHITECTURE.md](ARCHITECTURE.md), and
[DECISIONS.md](DECISIONS.md) for the implementation plan, boundaries, and design
rationale.

## Layout

```text
cmd/openteam/              headless CLI client
cmd/mockharness/           mock linejson harness process for tests and demos
cmd/mockacp/               mock ACP agent process for tests and demos
cmd/mockpirpc/             mock Pi RPC agent process for tests and demos
internal/core/             agent definitions/instances, tasks, sessions, IDs
internal/message/          harness-neutral message format
internal/event/            typed events and in-process bus
internal/harness/          universal interface, capabilities, registry
internal/harness/mock/     in-process mock harness
internal/harness/linejson/ newline-delimited JSON protocol adapter
internal/harness/mockhost/ shared linejson mock process implementation
internal/harness/opencode/ OpenCode ACP v1 client adapter
internal/harness/acphost/  shared mock ACP agent implementation
internal/harness/pi/       Pi RPC JSONL client adapter
internal/harness/pihost/   shared mock Pi RPC agent implementation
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
registered adapter (`linejson`, `mock`, `opencode`, or `pi`). Capability hints can be supplied in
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

### OpenCode (ACP)

A harness type is selected like a plugin in Lua or JSON; no core code changes
are needed per harness. See [config.example.opencode.lua](config.example.opencode.lua)
for a complete OpenCode entry:

```lua
harness("opencode", {
    type = "opencode",
    command = "opencode",
    args = {"acp"},
    dir = "/absolute/path/to/workspace",
    options = {
        model = "anthropic/claude-sonnet-5-5",
        permission = "allow_once",
    },
})
```

The adapter runs `opencode acp`, negotiates ACP v1, creates a session in the
absolute `dir`, streams `session/update` notifications into typed core events,
and completes the task when `session/prompt` returns `stopReason: "end_turn"`.
OpenCode supplies its own model/provider credentials and project config; sign
in with `opencode auth login` before using a real provider. Agent instructions
are sent as assistant-audience prompt context because OpenCode does not
advertise the ACP `systemPrompt` capability.

Harness options:

| Option | Values | Meaning |
| --- | --- | --- |
| `model` | `provider/model` | Sent as the ACP `model` config option; omit to use OpenCode's default. |
| `permission` | `allow_once` (default), `allow_always`, `deny`, `cancelled` | Headless answer to OpenCode's tool permission requests. `allow_once` is the safe default for unattended runs. |
| `cwd` | absolute path | Alternative to `dir` for the ACP session directory. |
| `tools`, `interrupt`, `managed_models` | `true`/`false` | Capability hints. Session management is not available: `sessions` is always reported false because `harness.SessionManager` is not implemented over ACP yet. |

Tool calls become `tool.started`/`tool.completed`, streamed agent text becomes
`message.updated`, and the final aggregated text is the task result. Agent
requests the headless core cannot serve are answered with a JSON-RPC
method-not-found error instead of hanging.

### Pi (RPC)

Pi's `--mode rpc` is a different JSONL protocol: commands carry a `type` and an
optional `id`, responses carry `success`, and events stream independently. See
[config.example.pi.lua](config.example.pi.lua) for a complete Pi entry:

```lua
harness("pi", {
    type = "pi",
    command = "pi",
    args = {"--mode", "rpc"},
    dir = "/absolute/path/to/workspace",
    options = {model = "anthropic/claude-sonnet-4-20250514"},
})
```

`command` defaults to `pi` and `args` defaults to `{"--mode", "rpc"}`. The
adapter opens a fresh session with `new_session`, optionally applies `set_model`,
sends `prompt`, and completes the task when `agent_end` arrives — the prompt
response only means the prompt was accepted. `abort` cancels work on shutdown.

Pi options:

| Option | Values | Meaning |
| --- | --- | --- |
| `model` | `provider/modelId` | Sent to Pi's `set_model`; omit to use Pi's configured default. A bare model id is rejected. |
| `cwd` | absolute path | Alternative to `dir` for Pi's working directory and project config. |
| `tools`, `interrupt`, `managed_models` | `true`/`false` | Capability hints. `sessions` is always false until a Pi `SessionManager` exists. |

Pi has no system-prompt command, so agent instructions are prepended to the
prompt text, separated by a blank line. Streaming `text_delta` events become
`message.updated`; `tool_execution_start/end` become tool events; `agent_end`
messages supply the final result. Extension errors and failed auto-retries are
surfaced as `agent.error`.

## Testing

```sh
go test ./...
go test -race ./...
go vet ./...
```

The end-to-end tests use the test-binary helper-process pattern. `internal/app`
verifies the linejson mock, the OpenCode ACP adapter, and the Pi RPC adapter
through the full app: typed events, persisted `"echo: hello"` results, the
stopped instance, and clean shutdown. Protocol fixtures come from
`internal/harness/acphost` and `internal/harness/pihost`, shared with
`cmd/mockacp` and `cmd/mockpirpc`; no live provider credentials are needed for
tests.

## Roadmap

1. Phase 1 — foundation and vertical slice (complete).
2. Phase 2 — async task pump, delegation, cancellation (complete).
3. Phase 3 — Lua configuration and sandbox (complete).
4. Phase 4 — OpenCode ACP and Pi RPC adapters (implemented; live smoke tests pending).
5. Phase 5 — remote execution and out-of-process extensions.
