# OpenTeam Architecture

Scope: the Go core plus its thin clients. The TUI is a leaf client with no
core imports. This document describes boundaries and current implementation
intent; when code diverges, update this file and record the reason in
`DECISIONS.md`.

## Top-level shape

```text
              clients (TUI, CLI, future web/API)
                          │
                          ▼
                    app / public API
                          │
      ┌───────────────────┼────────────────────┐
      ▼                   ▼                    ▼
  coordinator        Lua config VM        event bus
      │                   │                    ▲
 ┌────┴────┐              │                    │
 ▼         ▼              ▼                    │
store   harness registry  extension manager ───┘
 │         │                    │
 │         ▼                    ▼
 │   Go built-ins + Lua proxy  Lua extension VMs
 │         │                    │
 ▼         ▼                    ▼
SQLite  process runner ── local agent subprocesses
         (future: remote runner)
```

Go is the runtime; Lua is the configuration and extension language. Clients
call the core through `app.App` (and later a stable API layer) and subscribe to
`event.Bus` for observations. No client package is imported by the core.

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

`Registry` maps names to `harness.Factory` implementations. A factory receives
a harness spec (command, args, env, options, structured settings) and returns a
`Harness`; protocol handling stays inside the returned adapter. Go built-ins
and Lua extensions use the same factory interface. Harness management is
separate from model-provider management: a harness that owns its models simply
reports that capability, and provider configuration is not part of the harness
interface.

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

### `extensions/opencode`, `internal/harness/acphost`, `cmd/mockacp`

OpenCode speaks ACP v1 as newline-delimited JSON-RPC over the stdin/stdout of
`opencode acp`. The shipped Lua extension owns the full state machine: it
launches one process through `opent.process.spawn`, correlates requests by
JSON-RPC ID, negotiates protocol version 1, creates a session, answers
agent-to-client permission requests with a headless policy, translates
`session/update` notifications into typed events, and completes the task from
the `session/prompt` result. It deliberately does not advertise client
filesystems, terminals, or elicitation because the core has no UI for them.
Go supplies only the universal harness interface, process API, and event bus.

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

### `internal/config` and `internal/lua`

Lua is the only configuration language. `config.Load` requires a `.lua` path,
reads it in a short-lived sandbox, and builds `config.Config`. The script can
declare global settings, harness configs, agent definitions, teams, and the
extensions to load. Harness `options` remain a string map for built-in Go
adapters; `settings` carries structured Lua values for extension harnesses.
The definition map key is the agent name and default ID, and a missing harness
falls back to `default_harness`.

`internal/lua` owns the embedded interpreter baseline: only `base`, `string`,
`table`, and `math` are opened; `print` is a no-op; `os`, `io`, `package`,
`debug`, `require`, `module`, `load*`, and `dofile` are denied with explicit
errors. Config evaluation is bounded by a two-second context and writes through
validated Go callbacks (`config`, `harness`, `agent`, `extension`, `team`).
Unknown fields and wrong types fail at load time.

Extension VMs reuse that sandbox baseline but add the documented `opent.*`
API; they are long-lived and owned by `extension.Manager`, not by config
loading. See D029–D033 for the decisions that supersede the earlier config-only
model.

### `internal/extension`

An extension is a directory with `manifest.lua` and an entry script (default
`init.lua`). The manifest declares a name, version, dependencies, and explicit
permissions for modules, commands, paths, and event patterns. The loader:

1. evaluates `manifest.lua` with only the `extension{}` callback available;
2. validates permissions and sorts extensions by `requires` dependencies;
3. creates one long-lived sandboxed VM per extension;
4. executes the entry script so it can call `opent.register.*`;
5. exposes the resulting harness/tool/workflow registrations to the app.

Every extension VM has a single dispatcher goroutine. Go calls into Lua, module
loads, event handlers, and subprocess output callbacks are serialized through
that goroutine so `gopher-lua` state is never shared across threads.
`opent.require` loads only declared modules from confined extension paths;
`opent.fs.read` and `opent.process.spawn` obey the same manifest permissions.
No arbitrary shell, network, raw filesystem write, Go reflection, or dynamic
code loading is available.

### `internal/harness/lua`

`lua.Factory` adapts a Lua-registered factory to `harness.Factory`. The factory
calls the Lua function with a spec table and expects a harness table with
`name()`, `capabilities()`, `start(req)`, `send(ref, msg)`, `stop(ref)`, and
`close()`. Events flow in the other direction through `opent.event.publish`,
which Go validates and forwards as typed core events with task-scoped IDs.
`Capability` booleans are reported by Lua and validated in Go; unsupported
optional interfaces such as `SessionManager` are never faked.

### `internal/coordinator` and `internal/app`

Phase 1 `Coordinator.Execute` is intentionally synchronous: create task and
instance, start harness, send message, consume events until the task resolves,
persist the result, stop the harness. This gives one reliable vertical slice.
Its event pump forwards adapter events to the bus, reports the first completion
or error, and is drained before cancellation so stop events are not lost.
`app.resolver` creates a fresh harness per task because the Phase 1 adapter owns
one process/session. Phase 2 adds the event-driven task pump and delegation; the
interface will grow rather than be replaced.

`app.App` is the composition root: it builds the bus, registry, store,
extension manager, and coordinator from the Lua config. Built-in Go factories
are registered first; extensions are loaded next; their Lua harness factories
are registered into the same registry before the coordinator is built. `Close`
stops coordination, then extension VMs, then the bus and store. `cmd/openteam`
is a thin client with `run` for plain-text use and `tui` for interactive use.

### `internal/tui`

Phase 6 adds a Bubble Tea v2 full-window client built only on `App` APIs. The
model owns no harness and no coordinator logic: `Submit`, `ListAllTasks`,
`GetTask`, and `Shutdown` run as asynchronous commands, while bus events stream
into `Update` one at a time. This keeps the terminal responsive and preserves
the single-threaded state model Bubble Tea requires. The TUI starts `App.Serve`
when it opens and shuts the worker pool down on `q` or `ctrl+c`; the CLI retains
ownership of `App.Close`. Recent tasks are loaded from SQLite so a restarted
client can see work from earlier sessions.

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

Phase 4 originally registered an `opencode` Go factory; the plugin-style Lua
`harness("name", {type = "opencode", ...})` block still selects the harness with
no per-agent core code changes. Its Lua factory now validates the headless
permission policy while the config loader validates the command and absolute
working directory before a process starts. Capabilities are reported
conservatively: tools, interrupts, and managed models are on by default, while
`Sessions` stays false until `harness.SessionManager` is implemented over ACP
list/load/delete methods.

The Lua harness completes a task only on the `session/prompt` response, using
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

#### Phase 5 Lua extensions

Phase 5 changes the role of Lua from config DSL to extension language. Go keeps
the harness interface, coordinator, event bus, and process boundary; Lua owns
global config, harness config, agent/team definitions, extension registration,
adapter behavior, tools, and workflows. Built-in Go harnesses (`linejson`,
`mock`, `pi`) remain native implementations and are registered in the same
registry as Lua harness factories; the OpenCode ACP client is now a shipped Lua
extension rather than a Go adapter. A Lua harness is not a wrapper
around a subprocess output parser: it receives the same spec, start request,
messages, and session references as a Go adapter and publishes the same typed
events.

The `opent.*` API is versioned and capability-based. Extension code can report
capabilities, publish/subscribe to events, register tools/workflows, read
declared files, load declared modules, and spawn allow-listed commands with
line-oriented callbacks. It cannot reach the host unrestricted.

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
  drains workers, closes harnesses and extension VMs, then closes the bus and
  store.
- Each extension VM is owned by one dispatcher goroutine. Lua callbacks must
  return promptly; blocking work belongs in `opent.process`, whose stdout is
  delivered back through the same dispatcher.
- Errors are returned with `errors.Is`-compatible sentinel values where callers
  need to branch (not found, already registered, unsupported capability).

## Data flow for the first slice

1. Lua config → registry factory → linejson adapter → process runner → mock host.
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
