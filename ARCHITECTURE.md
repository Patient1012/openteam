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

### `internal/store`

`store.Store` is the persistence boundary. The SQLite implementation
(`modernc.org/sqlite`, pure Go) creates its schema on open, stores only what is
needed to resume/coordinate work (instances, tasks, sessions; the definition
table exists but config is the definition source in Phase 1), and avoids dumping
full transcripts into the database. The rest of the core imports the interface,
not `database/sql` or a driver.

### `internal/config`

File-based configuration with defaults. JSON is the Phase 1 format so the
vertical slice has no parser dependency; Lua becomes an additional source in
Phase 3. Config describes harness specs and agent definitions; it does not
execute arbitrary code. The definition map key is the agent name and default
ID, and a missing harness falls back to `default_harness`.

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

## Concurrency and lifecycle

- Each `Coordinator.Execute` owns one harness session and one event subscription;
  the harness adapter owns the child process.
- Event delivery uses non-blocking/bounded channels with context cancellation;
  subscribers that cannot keep up must not deadlock the core.
- All long-running operations accept `context.Context`. Shutdown stops
  subscriptions first, then harnesses, then the store.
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
