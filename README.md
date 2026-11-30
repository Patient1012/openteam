# OpenTeam

OpenTeam is an open-source platform for orchestrating multiple independent AI
agents. This repository contains the **Go core only**: process management, a
universal harness interface, events, tasks, configuration, and persistence.
The TUI is a client of this core and is intentionally not part of it.

Status: **Phase 5 Lua extensions implemented**. Go is the runtime; Lua is the
configuration and extension language. The core starts a harness as a headless
subprocess, sends it a message, receives typed events, records the task result
in SQLite, and shuts the process down cleanly. Clients can submit tasks
asynchronously, run a bounded worker pool, delegate child tasks, recover
pending tasks after a restart, and shut down deterministically. Lua scripts
define global config, harnesses, agents, teams, extensions, tools, and
workflows. Built-in Go harnesses and Lua-defined harnesses use the same
universal interface. Real OpenCode (ACP v1) and Pi (RPC JSONL) adapters are
verified against mock hosts; live provider smoke tests are still pending. No
TUI is included.

See [PLAN.md](PLAN.md), [ARCHITECTURE.md](ARCHITECTURE.md), and
[DECISIONS.md](DECISIONS.md) for the implementation plan, boundaries, and design
rationale.

## Layout

```text
cmd/openteam/              CLI client with run and tui subcommands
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
extensions/opencode/       Lua extension implementing the OpenCode ACP v1 client
internal/harness/acphost/  shared mock ACP agent implementation
internal/harness/pi/       Pi RPC JSONL client adapter
internal/harness/pihost/   shared mock Pi RPC agent implementation
internal/process/          local os/exec subprocess lifecycle
internal/store/            persistence interface + SQLite implementation
internal/harness/lua/      Go proxy for Lua-defined harness adapters
internal/config/           Lua-only configuration loader
internal/lua/              embedded Lua sandbox shared by config and extensions
internal/extension/        extension loader, manager, and opent.* API
internal/coordinator/      task execution and result recording
internal/app/              composition root used by clients
internal/tui/              Bubble Tea full-window client
```

## Requirements

- Go 1.27 or newer
- No CGO requirement (SQLite driver is pure Go)

## Quick start

```sh
go build -o bin/mockharness ./cmd/mockharness
go build -o bin/openteam ./cmd/openteam
cp config.example.lua openteam.lua
./bin/openteam run -config openteam.lua -agent assistant -message hello
```

Expected output:

```text
task <id>: completed
echo: hello
```

Agent definitions come from Lua config; instances, sessions, tasks (including
parent/child links), and results are persisted in SQLite.

### Interactive TUI

```sh
./bin/openteam tui -config openteam.lua
```

The TUI uses the same config and database as `run`. It opens a full-window
layout with agents, task history, task detail, and a live event log. Type a
message and press `enter` to queue it for the selected agent; press `tab` to
switch agents, `↑`/`↓` to inspect tasks, `ctrl+r` to reload history, `ctrl+u`
to clear the composer, and `q` or `ctrl+c` to shut down deterministically.
Recent tasks are loaded from SQLite at startup, so interrupted work is visible.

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

Lua is the only configuration language. `config.Load` rejects other file
extensions; the CLI defaults to `openteam.lua`. See
[config.example.lua](config.example.lua) for a complete file:

```lua
config {
    data_dir = ".openteam",
    default_harness = "mock",
    max_concurrent = 2,
    settings = {retries = 3},
}

harness("mock", {
    type = "linejson",
    command = "./bin/mockharness",
    options = {sessions = "false"},
    settings = {timeout_ms = 5000},
})

agent("assistant", {
    harness = "mock",
    instructions = "You are a helpful assistant.",
})
```

`harnesses` entries are named configurations used by agents. `type` selects a
registered Go factory (`linejson`, `mock`, `pi`) or a harness registered by a
Lua extension (`opencode` ships in `extensions/opencode`). `options` is the
string map passed to adapters; `settings` carries structured values to Lua
harnesses.
`max_concurrent` is the async worker limit.

Config scripts run in a short-lived sandbox: only `base`, `string`, `table`,
and `math` are opened; `os`, `io`, `package`, `debug`, `require`, `load*`, and
`dofile` raise explicit errors; `print` is a no-op; and evaluation is bounded by
a two-second context. Unknown fields and wrong types fail at load time.

Lua can also define teams and declare extensions:

```lua
agent("reviewer", {instructions = "Review the work."})
team("pair", {members = {"assistant", "reviewer"}})
extension("echo", {path = "extensions/echo", options = {verbose = true}})
```

Extension paths may be absolute or relative to the config file.

## Lua extensions

An extension is a directory with `manifest.lua` and `init.lua`. The manifest is
Lua data; the entry script uses the documented, versioned `opent.*` API to
register harnesses, tools, and workflows. See
[extension.example.lua](extension.example.lua) and
[extensions/example](extensions/example) for a complete example.

```lua
-- manifest.lua
extension {
    name = "example",
    version = "1.0.0",
    permissions = {
        modules = {"helper"},
        events = {"message.*"},
        commands = {"echo-helper"},
    },
}
```

```lua
-- init.lua
local helper = opent.require("helper")
opent.register.harness("example", function(spec)
    local state
    return {
        name = function() return "example" end,
        capabilities = function() return {tools = true} end,
        start = function(req) state = req; return {id = "example-session"} end,
        send = function(ref, msg)
            opent.event.publish({
                type = "message.completed",
                task_id = state.task_id,
                agent_id = state.agent_id,
                session_id = state.session_id,
                payload = {message_id = msg.id, text = helper.prefix() .. msg.text},
            })
        end,
        stop = function(ref) end,
        close = function() end,
    }
end)
```

The harness table implements the same lifecycle contract as a Go adapter:
`name`, `capabilities`, `start`, `send`, `stop`, and `close`. Completion and
other observations are published as typed events through
`opent.event.publish`. Go validates those events and stamps task identity; a
Lua harness cannot forge events for another task.

Extensions are deny-by-default. Raw `os`, `io`, `package`, `debug`, `require`,
and dynamic loading remain forbidden. The allowed API includes:

| API | Purpose |
| --- | --- |
| `opent.register.harness/tool/workflow` | Register extension behavior with the Go core. |
| `opent.require(name)` | Load a declared Lua module from the extension directory. |
| `opent.event.publish(table)` / `subscribe(pattern, fn)` | Produce and observe typed events. |
| `opent.process.spawn(opts)` | Spawn an allow-listed command with line-oriented stdout callbacks. |
| `opent.fs.read(path)` | Read a declared file; symlinks and escaping paths are rejected. |
| `opent.json`, `opent.log`, `opent.time`, `opent.uuid` | Encoding, logging, and small utilities. |

Each extension owns one long-lived VM with a single dispatcher goroutine.
`App.Close` stops harnesses first, then closes extension VMs, the bus, and the
database. Hot reload and network access are not implemented.

### OpenCode (ACP)

The ACP client is implemented by the shipped Lua extension in
`extensions/opencode`; no per-agent core code changes are needed. Load it before
selecting the harness and grant the ACP workspace in its manifest:

```lua
extension("opencode", {path = "extensions/opencode"})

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

See [config.example.opencode.lua](config.example.opencode.lua) for a complete
entry. The extension runs `opencode acp`, negotiates ACP v1, creates a session
in the absolute `dir`, streams `session/update` notifications into typed core
events, and completes the task when `session/prompt` returns
`stopReason: "end_turn"`. OpenCode supplies its own model/provider credentials
and project config; sign in with `opencode auth login` before using a real
provider. Agent instructions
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

### Claude Code

Claude Code is shipped as the Lua extension in `extensions/claude`. It runs
the `claude` CLI with `-p --output-format=stream-json --verbose` to obtain
machine-readable JSONL output. Load it before selecting the harness:

```lua
extension("claude", {path = "extensions/claude"})

harness("claude", {
    type = "claude",
    command = "claude",
    dir = "/absolute/path/to/workspace",
    options = {
        model = "claude-sonnet-4-20250514",
        permission_mode = "default",
    },
})
```

See [config.example.claude.lua](config.example.claude.lua) for a complete
entry. The extension spawns `claude -p` with the agent instructions and user
message as the prompt, streams assistant text via `message.updated`, and
completes the task when the `result` event arrives. Claude Code supplies its
own authentication — sign in with `claude auth login` before using a real
provider. No credentials are stored in OpenTeam configuration.

Claude Code options:

| Option | Values | Meaning |
| --- | --- | --- |
| `model` | model name | Sent as `--model` to Claude Code; omit to use its default. |
| `permission_mode` | `default`, `acceptEdits`, `auto`, `bypassPermissions`, `manual`, `dontAsk`, `plan` | Permission mode for the session. |
| `max_budget_usd` | dollar amount | Maximum budget for the session (`--max-budget-usd`). |
| `cwd` | absolute path | Alternative to `dir` for the working directory. |
| `tools`, `interrupt`, `managed_models` | `true`/`false` | Capability hints. |

Authentication failures (missing API key, expired credentials) are detected
from the CLI's init message and surfaced as `agent.error`.

### OpenAI Codex

Codex is shipped as the Lua extension in `extensions/codex`. It runs
`codex exec --json <prompt>` to obtain machine-readable JSONL output. Load it
before selecting the harness:

```lua
extension("codex", {path = "extensions/codex"})

harness("codex", {
    type = "codex",
    command = "codex",
    dir = "/absolute/path/to/workspace",
    options = {
        model = "o3",
        sandbox = "workspace-write",
    },
})
```

See [config.example.codex.lua](config.example.codex.lua) for a complete
entry. The extension spawns `codex exec --json` with the agent instructions
and user message as the prompt, streams assistant text via `message.updated`,
and completes the task when the turn completes. Codex supplies its own
authentication — sign in with `codex login` before using a real provider. No
credentials are stored in OpenTeam configuration.

Codex options:

| Option | Values | Meaning |
| --- | --- | --- |
| `model` | model name | Sent as `-m` to Codex; omit to use its default. |
| `sandbox` | `read-only`, `workspace-write`, `danger-full-access` | Sandbox policy for model-generated commands. |
| `cwd` | absolute path | Alternative to `dir` for the working directory (`-C`). |
| `tools`, `interrupt`, `managed_models` | `true`/`false` | Capability hints. |

Authentication failures (401 Unauthorized, missing bearer token) are detected
from the CLI's output and surfaced as `agent.error`.

## Testing

```sh
go test ./...
go test -race ./...
go vet ./...
```

The end-to-end tests use the test-binary helper-process pattern. `internal/app`
verifies the linejson mock, the OpenCode ACP adapter, the Pi RPC adapter, and a
Lua-defined harness through the full app: typed events, persisted results, the
stopped instance, and clean shutdown. Protocol fixtures come from
`internal/harness/acphost` and `internal/harness/pihost`, shared with
`cmd/mockacp` and `cmd/mockpirpc`; no live provider credentials are needed for
tests.

## Roadmap

1. Phase 1 — foundation and vertical slice (complete).
2. Phase 2 — async task pump, delegation, cancellation (complete).
3. Phase 3 — Lua configuration and sandbox (complete; superseded by Phase 5's extension model).
4. Phase 4 — OpenCode ACP and Pi RPC adapters (implemented; live smoke tests pending).
5. Phase 5 — Lua as the configuration and extension language (complete).
6. Claude Code and Codex CLI harness extensions (complete).
7. Future — remote execution and out-of-process extension protocols.
