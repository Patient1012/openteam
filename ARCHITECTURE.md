# OpenTeam Architecture

Scope: the Go core only. The TUI is a client and is explicitly out of scope.
This document describes boundaries and current implementation intent; when code
diverges, update this file and record the reason in `DECISIONS.md`.

## Top-level shape

```text
              clients (TUI, CLI, future web/API)
                          │
                          ▼
                    app / public API
                          │
        ┌─────────────────┼──────────────────┐
        ▼                 ▼                  ▼
    coordinator        config             event bus
        │                 │                  ▲
   ┌────┴────┐            │                  │
   ▼         ▼            ▼                  │
 store    harness registry / adapters────────┘
   │              │
   ▼              ▼
 SQLite     process runner → local agent subprocesses
                         (future: remote runner)
```

Clients call the core through `app.App` (and later a stable API layer). They
subscribe to `event.Bus` for observations. No client package is imported by the
core.

## Component boundaries

### `internal/core`

Reusable domain vocabulary only: `AgentDefinition` describes an agent;
`AgentInstance` is one run of that definition; `Task` is a unit of work;
`Session` is a harness conversation reference. IDs and state enums are typed
strings so persisted values stay readable. No I/O, no goroutines.

### `internal/event`

Typed `Event` values (`Type`, timestamp, optional agent/session/task IDs, and a
payload) plus an in-process pub/sub `Bus`. Events are observations, not
commands: components do not make decisions by mutating events. The bus is the
core's only fan-out mechanism in Phase 1; a future API can forward the same
events to remote clients. `Subscription` exposes `C()` for events and `Done()`
for cancellation; cancelling removes the subscriber and closes `Done`, but does
not close `C()`, avoiding send-on-closed-channel races with publishers.

### `internal/message`

The neutral message format (`role`, `text`, timestamps). Harness adapters map
their native messages into this type; the core never passes a harness-specific
message structure around.

### `internal/harness`

The universal harness interface:

```go
type Harness interface {
    Name() string
    Capabilities() Capabilities
    Start(ctx context.Context, req StartRequest) (SessionRef, error)
    Send(ctx context.Context, session SessionRef, msg message.Message) error
    Stop(ctx context.Context, session SessionRef) error
    Events(ctx context.Context) (<-chan event.Event, error)
    Close() error
}
```

- `StartRequest` carries definition-level information (instructions, optional
  config) and never requires a terminal.
- `SessionRef` identifies a harness-side execution; the core stores its opaque
  value in `core.Session`.
- `Events` returns a channel owned by the adapter; it is closed when the
  harness is closed. Agents that emit no events are still valid.
- `Capabilities` reports optional features (session management, tool events,
  interrupts, harness-managed models). Missing capabilities are never faked.
- `SessionManager` is a separate optional interface; callers type-assert instead
  of depending on methods that may not exist.

`Registry` maps names to factories. A factory receives a harness spec (command,
args, env, options) and returns a `Harness`; protocol handling stays inside the
returned adapter. Harness management is separate from model-provider
management: a harness that owns its models simply reports that capability, and
provider configuration is not part of the harness interface in Phase 1.

### `internal/harness/mock`, `internal/harness/mockhost`, `cmd/mockharness`

An in-process mock for unit tests and a mock subprocess that speaks the
newline-delimited JSON protocol for process-level tests and manual runs. This is
test infrastructure, not a product harness.

### `internal/process`

Generic local subprocess lifecycle built on `os/exec`: start with environment
and working directory, expose stdin/stdout/stderr, stop gracefully then kill on
timeout, and tie the process to a context. It knows nothing about harness
protocols. A future remote runner must satisfy an equivalent lifecycle contract
so harness adapters are unaffected.

### `internal/harness/linejson`

First structured protocol adapter. Requests and responses are JSON objects, one
per line, over stdin/stdout; stderr is logged separately. Protocol framing,
timeouts, and native event translation live here and nowhere else. The mock
host uses the same wire format.

### `internal/harness/opencode`, `internal/harness/acphost`, `cmd/mockacp`

Phase 4 adds a real harness client for OpenCode. `opencode` speaks ACP v1 as
newline-delimited JSON-RPC over the stdin/stdout of `opencode acp`. It owns one
process and one ACP session, correlates requests by JSON-RPC ID, answers
agent-to-client permission requests with a headless policy, and translates ACP
`session/update` notifications into the existing typed events. It deliberately
does not advertise client filesystems, terminals, or elicitation because the
core has no UI for them.

`acphost` is a small mock ACP agent shared by adapter tests, app integration
tests, and `cmd/mockacp`. It produces protocol fixtures (streamed message
chunks, tool calls, permission requests, stop reasons) without a provider or
network access. It is test infrastructure, not a product harness.

### `internal/harness/pi`, `internal/harness/pihost`, `cmd/mockpirpc`

Phase 4 also adds a real client for Pi RPC mode. `pi` speaks Pi's JSONL command
protocol over the stdin/stdout of `pi --mode rpc`. It opens a fresh session,
optionally selects a model, sends prompts, waits for the asynchronous
`agent_end` event rather than treating the prompt response as completion, and
translates Pi's streaming/tool events into the same typed core events used by
every other adapter. `abort` provides interrupt-on-shutdown.

`pihost` is a small mock Pi RPC agent shared by adapter tests, app integration
tests, and `cmd/mockpirpc`. It emits text deltas, tool execution, and stop
reasons without a provider or network access. Pi has no system prompt command,
so `pi.Adapter` prepends agent instructions to each prompt; the mock strips that
prefix when echoing so tests can assert the user result.

### `internal/store`

`store.Store` is the persistence boundary. The SQLite implementation
(`modernc.org/sqlite`, pure Go) creates its schema on open, stores only what is
needed to resume/coordinate work (instances, tasks, sessions; the definition
table exists but config is the definition source in Phase 1), and avoids dumping
full transcripts into the database. The rest of the core imports the interface,
not `database/sql` or a driver.

### `internal/config`

File-based configuration with defaults. JSON is the Phase 1 format so the
vertical slice has no parser dependency; Lua is added as an additional source
in Phase 3 (see below). Config describes harness specs and agent definitions;
the definition map key is the agent name and default ID, and a missing harness
falls back to `default_harness`. JSON loading is unchanged.

#### Phase 3 Lua layer

To keep Lua out of the core runtime machinery, Phase 3 added two narrow pieces:

- `internal/lua` owns the embedded interpreter. It opens only safe standard
  libraries (`base`, `string`, `table`, `math`), replaces `print` with a no-op,
  and installs explicit denial stubs for `os`, `io`, `package`, `debug`,
  `require`, `module`, `load*`, `dofile`, `collectgarbage`, and `newproxy`. Each
  created state is bound to a `context.Context` so a script cannot run forever.
- `internal/config` owns the Lua DSL. Go callbacks named `config`, `harness`,
  and `agent` are the only way a script can describe configuration. They accept
  plain Lua tables, validate an allow-list of field names and types, and write
  into a Go `Config` builder. Scripts never receive Go values, file handles, or
  a generic `eval` function. Missing top-level fields preserve JSON-equivalent
  defaults.
- `config.Load` dispatches on file extension: `.lua` uses the DSL loader; every
  other path remains JSON. Both paths share one normalization step so agent
  names, IDs, and default harnesses behave identically.

Workflows, extension plugins, and agent-authored Lua are explicitly out of
scope; only trusted configuration files are executed, inside the sandbox.

### `internal/coordinator` and `internal/app`

Phase 1 `Coordinator.Execute` is intentionally synchronous: create task and
instance, start harness, send message, consume events until the task resolves,
persist the result, stop the harness. This gives one reliable vertical slice.
Its event pump forwards adapter events to the bus, reports the first completion
or error, and is drained before cancellation so stop events are not lost.
`app.resolver` creates a fresh harness per task because the Phase 1 adapter owns
one process/session. Phase 2 adds the event-driven task pump and delegation; the
interface will grow rather than be replaced.

`app.App` is the composition root: it builds the bus, registry, store, and
coordinator from config. `cmd/openteam` is a thin client that calls `App` and
prints plain text. There is no TUI package in the core.

#### Phase 2 async additions

To support delegation without inventing autonomous planning, Phase 2 grew the
coordinator rather than replacing it:

- `Submit` prepares and persists an instance, session, and pending task, then
  enqueues it; it returns before any harness runs. `Execute` uses the same
  `prepare`/`runTask` helpers but runs inline, preserving Phase 1 semantics.
- `Delegate` is `Submit` with a parent task ID. Parent/child relationships are
  recorded in SQLite and announced as `task.delegated`; the coordinator does not
  decide what to delegate.
- `Coordinator.Run` is a blocking worker loop with a configurable concurrency
  limit (`config.max_concurrent`, default 1). It requeues persisted pending and
  assigned tasks on startup via an optional `DefinitionResolver`. Workers publish
  the same typed events as the synchronous path.
- `Shutdown` stops acceptance, cancels in-flight tasks, persists their failed
  state with a fresh context (so cancellation cannot suppress persistence), and
  waits for workers. Cancellation is propagated to harnesses so child processes
  are stopped.

Additive changes: `Task.ParentID`, `task.queued`/`task.delegated`, and
`store.ListQueuedTasks`. The SQLite schema is migrated in place so Phase 1
databases continue to open. `App.Run` remains the synchronous single-task API;
`App.Serve` starts the async worker loop.

#### Phase 4 real adapters

The app registry gains an `opencode` factory; a Lua `harness("name", {type =
"opencode", ...})` block selects it as a plugin-like unit with no core code
changes. `opencode.New` validates the command, absolute working directory,
model option, and headless permission policy before a process starts.
Capabilities are reported conservatively: tools, interrupts, and managed models
are on by default, while `Sessions` stays false until `harness.SessionManager`
is implemented over ACP list/load/delete methods.

The adapter completes a task only on the `session/prompt` response, using
`stopReason` to decide success. Streamed `agent_message_chunk` text is
aggregated into the task result; tool updates are forwarded as observations.
Permission requests are answered from config (`allow_once` by default) so an
unattended run cannot hang. Session `close` is called when OpenCode advertises
it, then the process is stopped and the event channel closed. When an agent
does not advertise ACP `systemPrompt` support (as OpenCode currently does not),
its instructions are sent as assistant-audience context blocks with each prompt
instead of being silently dropped. No remote runner or out-of-process extension
is involved.

The `pi` factory follows the same plugin-style selection path with `type =
"pi"`. `pi.New` defaults the command to `pi` and args to `--mode rpc`, requires a
`provider/id` model option when one is supplied, and reports the same
conservative capabilities. The adapter completes a task on `agent_end`, using
the assistant message stop reason to reject `error`/`aborted` turns and the
aggregated text deltas (or the `agent_end` messages) as the task result. Because
Pi RPC commands address one implicit session, the harness `SessionRef` carries
the `sessionId` from `get_state`; `Sessions` remains false because there is no
`SessionManager`. Shutdown sends `abort` before stopping the process.

## Concurrency and lifecycle

- Each task (sync or async) owns one harness session, one event pump, and one
  prepared instance/session/task set; the harness adapter owns the child
  process. The worker pool limits how many tasks run at once.
- Event delivery uses bounded channels with context cancellation; subscribers
  that cannot keep up must not deadlock the core. A `Subscription.Cancel` after
  `Bus.Close` is a no-op.
- All long-running operations accept `context.Context`; failure/cancellation
  persistence uses a short background context so the original cancellation
  cannot discard the failure record. Shutdown stops acceptance, cancels work,
  drains workers, then the app closes the bus and store.
- Errors are returned with `errors.Is`-compatible sentinel values where callers
  need to branch (not found, already registered, unsupported capability).

## Data flow for the first slice

1. config → registry factory → linejson adapter → process runner → mock host.
2. coordinator → `Start`, `Send` → mock host → adapter events → bus → coordinator.
3. coordinator → store (instance/task/session updates) → SQLite.
4. clients receive the same events from the bus; the CLI prints task state and
   result as text (Phase 1 does not print the full event stream).

Process-level tests use the Go test-binary helper-process pattern: the test
binary re-executes itself with an environment flag and runs the same mock host
implementation as `cmd/mockharness`. No build step is needed during tests.

## Explicit non-goals for Phase 1

- No TUI, web server, RPC API, or plugin system.
- No Pi/OpenCode adapter, model provider integration, or tool registry.
- No autonomous planning, agent-to-agent delegation, or parallel scheduling.
- No Lua runtime, remote execution, or cross-machine persistence.
