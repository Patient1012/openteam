# OpenTeam Implementation Plan

This is the persistent source of truth for progress. Update it at the start and
end of every session. Do not mark a task complete until it is implemented and
verified by tests.

## Repository state atplanning time

- `/home/noah/Projects/openteam` was empty: no code, docs, module, or git repo.
- Local toolchain: Go 1.27.4, gcc, sqlite3 CLI, network access to
  `proxy.golang.org`.
- Related local project `../simple-persona-harness` is a Bubble Tea TUI with
  provider abstractions. It is **not** part of OpenTeam and is not a dependency;
  it only confirms the maintainer's Go style (small `internal/` packages and
  table-driven tests).
- No TUI, harness binary, or provider is available inside this repository yet.

## Package structure (proposed)

```text
cmd/
  openteam/                 thin CLI entry point with run and tui subcommands
  mockharness/              test harness executable speaking the line JSON protocol
internal/
  core/                     domain types: definitions, instances, tasks, sessions, IDs, states
  event/                    typed events and in-process event bus
  message/                  internal message format
  harness/                  universal harness interface, capabilities, registry
    mock/                   in-process mock harness for unit tests
    linejson/               JSON-lines harness adapter (protocol stays in the adapter)
    mockhost/               shared implementation behind cmd/mockharness and test helper
  process/                  local os/exec process runner (stdin/stdout/stderr, lifecycle)
  store/                    persistence interface + SQLite implementation and migrations
  config/                   Lua-only configuration and defaults
  lua/                      embedded Lua sandbox shared by config and extensions
  extension/                Lua extension loader, manager, and opent.* API
  harness/lua/              Go proxy implementing harness.Harness in Lua
  coordinator/              task assignment, state tracking, result recording, event forwarding
  app/                      composition root: wires config, extensions, registry, store, bus, coordinator
  tui/                      Bubble Tea client built only on public App APIs
```

Dependencies point inward: `cmd` → (`app`, `tui`) → (`config`, `coordinator`,
`harness`, `store`) → (`core`, `event`, `message`, `process`). The TUI is a leaf
client: no core package imports it, and it changes no harness or coordinator
behavior.

## Major interfaces and data structures

- `harness.Harness`: `Name`, `Capabilities`, `Start`, `Send`, `Stop`, `Events`,
  `Close`. `harness.SessionManager` is a separate optional interface for
  harnesses that support listing/resuming/deleting sessions.
- `harness.Capabilities`: explicit booleans for optional features (session
  operations, tools/interrupts, provider/model management); no hidden assumptions.
- `harness.Registry`: named `harness.Factory` implementations; unknown and
  duplicate names are errors. Go functions and Lua factories share it.
- `core.AgentDefinition`, `core.AgentInstance`, `core.Task`, `core.Session`,
  typed IDs and state enums. Definitions are reusable; instances are runs.
- `event.Event` with typed `event.Type` constants and a `Bus` supporting
  subscribe/publish/unsubscribe/close.
- `message.Message` with role, text, and timestamps.
- `store.Store`: CRUD for definitions, instances, tasks, and sessions behind an
  interface; SQLite is the first implementation.
- `coordinator.Coordinator`: synchronous `Execute` for the first vertical slice;
  asynchronous delegation is deliberately deferred.

## Phases

Status legend: `[ ]` not started, `[~]` in progress, `[x]` complete and verified.

### Phase 0 — Planning and documentation

- [x] Inspect repository, toolchain, and constraints.
- [x] Propose package structure and major interfaces above.
- [x] Create `PLAN.md`, `ARCHITECTURE.md`, `DECISIONS.md`.
- [x] Explain the first vertical slice and its test strategy (below).

### Phase 1 — Foundation and vertical slice (complete)

Goal: OpenTeam starts a harness process headlessly, sends a message, receives
events, records the result in SQLite, and shuts down cleanly. Uses a mock
harness process only.

- [x] 1.1 Bootstrap Go module (`github.com/Patient1012/openteam`), `.gitignore`,
  `README.md`, and git repository. **Deps:** Phase 0. **Accept:** `go build ./...`
  succeeds.
- [x] 1.2 Implement `internal/core` domain types and `internal/message`. **Deps:**
  1.1. **Accept:** unit tests cover state transitions/validation helpers.
- [x] 1.3 Implement `internal/event` typed events and bus. **Deps:** 1.2.
  **Accept:** tests for publish, multiple subscribers, unsubscribe, close,
  context cancellation.
- [x] 1.4 Implement `internal/harness` interface, capabilities, registry, errors.
  **Deps:** 1.2. **Accept:** registry tests for duplicate/unknown names and
  capability reporting.
- [x] 1.5 Implement in-process `harness/mock`. **Deps:** 1.3, 1.4. **Accept:**
  lifecycle test: start → send → events → stop → close.
- [x] 1.6 Implement `internal/process` local `os/exec` runner (context
  cancellation, stdout/stderr pipes, clean terminate). **Deps:** 1.1. **Accept:**
  tests with a helper process prove start, write/read, and termination.
- [x] 1.7 Implement `harness/linejson` adapter and `cmd/mockharness` mock host
  using newline-delimited JSON requests, responses, and events. **Deps:** 1.4,
  1.6. **Accept:** adapter test starts the mock host, exchanges messages,
  receives typed events, and stops cleanly.
- [x] 1.8 Implement `store.Store` interface and SQLite implementation with
  schema creation for definitions, instances, tasks, sessions. **Deps:** 1.2.
  **Accept:** CRUD tests against a temporary database; missing rows return a
  sentinel error.
- [x] 1.9 Implement `config` loader (JSON file + defaults). **Deps:** 1.1.
  **Accept:** tests for defaults, load, invalid input.
- [x] 1.10 Implement `coordinator.Coordinator.Execute` and `app.App` composition
  root. **Deps:** 1.3, 1.4, 1.8, 1.9. **Accept:** end-to-end vertical slice test
  asserts events, persisted task/result, and clean process shutdown.
- [x] 1.11 Implement minimal headless `cmd/openteam` CLI (`run` with config,
  agent, message). **Deps:** 1.10. **Accept:** manual run printed
  `task <id>: completed` and `echo: hello`.
- [x] 1.12 Run `go test ./...`, `go test -race ./...`, and `go vet ./...`;
  update docs and commit. **Deps:** all above. **Accept:** clean test/vet run,
  docs and PLAN current; commit `44514cd` created (plus a docs-only follow-up).

### Phase 2 — Async coordination and delegation (current)

Goal: clients can submit tasks without blocking, the coordinator executes them
with bounded concurrency, parent/child relationships are recorded for basic
delegation, cancellation is explicit, and shutdown is deterministic. No
autonomous agent planning is introduced.

- [x] 2.1 Extend domain/events/store for queued and delegated tasks: add
  `core.Task.ParentID`, `event.TaskQueued`/`TaskDelegated`, and
  `store.ListQueuedTasks` with a backwards-compatible SQLite migration.
  **Deps:** Phase 1. **Accept:** core, event, and store tests cover parent IDs,
  new event names, and queued-task listing on a Phase 1 database.
- [x] 2.2 Refactor the coordinator into shared `prepare` and `runTask` steps;
  keep `Execute` working unchanged and add `Submit`/`Delegate` that persist
  pending tasks before returning. **Deps:** 2.1. **Accept:** existing vertical
  slice test still passes; new tests assert pending persistence and queued/
  delegated events without waiting for execution.
- [x] 2.3 Add `Run` with a bounded worker pool and recovery of queued tasks on
  startup. **Deps:** 2.2. **Accept:** a gated test harness proves two tasks run
  concurrently up to the configured limit; a restart-style test requeues a
  persisted pending task; a harness failure marks the task failed and persists.
- [x] 2.4 Add `Shutdown` and cancellation semantics: stop accepting work,
  cancel in-flight tasks, persist failures, and wait for workers. **Deps:** 2.3.
  **Accept:** shutdown test asserts running tasks become `failed` with context
  cancellation, submissions after shutdown error, and workers exit.
- [x] 2.5 Wire async API and `max_concurrent` through `config` and `app`
  (`Submit`, `Delegate`, `Status`, `Serve`, `Shutdown`). **Deps:** 2.4.
  **Accept:** app-level integration test submits tasks, runs the worker pool,
  verifies results in SQLite and events on the bus, then shuts down.
- [x] 2.6 Update `ARCHITECTURE.md`, `DECISIONS.md`, `README.md`, and this plan;
  run `go test ./...`, `go test -race ./...`, `go vet ./...`, and commit.
  **Deps:** 2.1–2.5. **Accept:** clean checks and current docs; implementation
  commit `83bce2c` plus a docs-only follow-up.

### Phase 3 — Configuration and Lua layer (complete)

Goal: agent definitions and harness configuration can be written in Lua using a
small declarative DSL. The Lua environment is embedded, explicitly allow-listed,
and cannot reach OS, file, package, or debug facilities. JSON remains supported.
Workflows and extension plugins are **not** part of this phase.

- [x] 3.1 Add an embedded Lua runtime package (`internal/lua`) with a sandboxed
  state: only safe standard libraries, explicit denial stubs for `os`, `io`,
  `package`, `debug`, `require`, `loadfile`, `dofile`, `load`, and `print` made
  side-effect free; execution bounded by `context.Context`. **Deps:** Phase 2.
  **Accept:** tests load a safe script, deny each forbidden API with a clear
  error, and stop an infinite loop within a timeout.
- [x] 3.2 Implement the Lua config DSL in `internal/config`: `config`,
  `harness`, and `agent` Go callbacks with strict field-name/type validation,
  `LoadLua`, and shared normalization with JSON loading. **Deps:** 3.1.
  **Accept:** a Lua file produces the same normalized `Config` shape as JSON;
  unknown fields and wrong types fail with context-rich errors; existing JSON
  tests still pass.
- [x] 3.3 Dispatch `config.Load` by file extension (`.lua` → Lua, otherwise
  JSON) and wire the CLI/docs: update CLI help, add `config.example.lua`, and
  cover an end-to-end app run from a Lua config. **Deps:** 3.2. **Accept:**
  app integration test runs the mock harness from Lua config; CLI smoke test
  with a Lua config prints `echo: hello`.
- [x] 3.4 Update `ARCHITECTURE.md`, `DECISIONS.md`, `README.md`, and this plan;
  run `go test ./...`, `go test -race ./...`, `go vet ./...`, and commit.
  **Deps:** 3.1–3.3. **Accept:** clean checks and current docs; implementation
  commit `49e06d6` plus a docs-only follow-up.

### Phase 4 — Real harness adapters (OpenCode and Pi implemented)

Goal: real harnesses behind the universal interface, selected as plugin-like
units from Lua config, with honest capability reporting and deterministic
protocol tests. No provider credentials in CI.

- [x] 4.1 Implement `internal/harness/opencode`: ACP v1 JSON-RPC client over
  `opencode acp` stdio, version negotiation, `session/new`, `session/prompt`,
  `session/cancel`, optional `session/close`, typed event translation, and
  permission-request answers from config. **Deps:** Phase 3. **Accept:** adapter
  tests negotiate ACP, stream message/tool events, respect permission policy,
  fail on bad version/stop reason, and close cleanly.
- [x] 4.2 Register the `opencode` factory in `internal/app` and document the
  Lua-selected plugin entry point (`config.example.opencode.lua`). **Deps:**
  4.1. **Accept:** a Lua-style harness config runs the app end to end against a
  mock ACP host; invalid adapter options fail at construction.
- [x] 4.3 Add `internal/harness/acphost` and `cmd/mockacp` for protocol
  fixtures used by adapter and app tests. **Deps:** 4.1. **Accept:** tests
  assert session persistence, event translation, and no agent errors without
  network access or credentials.
- [ ] 4.4 Run one live OpenCode smoke test with signed-in provider credentials
  and confirm event/result/shutdown behavior. **Deps:** 4.3. **Accept:** CLI run
  from `config.example.opencode.lua` completes a real prompt; record any
  protocol differences.
- [x] 4.5 Update `ARCHITECTURE.md`, `DECISIONS.md`, `README.md`, and this plan;
  run `go test ./...`, `go test -race ./...`, `go vet ./...`, and commit.
  **Deps:** 4.1–4.3. **Accept:** clean checks and current docs.
- [x] 4.6 Implement `internal/harness/pi`: Pi RPC JSONL client over
  `pi --mode rpc`, `new_session`, optional `set_model`, `prompt`, `abort`,
  `agent_end`-based completion, streamed text/tool translation, and instruction
  prefixing (D027–D028). **Deps:** Phase 3. **Accept:** adapter tests verify
  model selection, bad stop reasons, event translation, and clean shutdown.
- [x] 4.7 Register the `pi` factory in `internal/app` and add
  `config.example.pi.lua`. **Deps:** 4.6. **Accept:** app-level Lua-style config
  completes a task against a mock Pi RPC host; invalid model options fail early.
- [x] 4.8 Add `internal/harness/pihost` and `cmd/mockpirpc` for deterministic
  Pi protocol fixtures shared by adapter, app, and CLI smoke tests.
  **Deps:** 4.6. **Accept:** tests assert session persistence and typed events
  without provider credentials.
- [ ] 4.9 Run live smoke tests for OpenCode and Pi with signed-in provider
  credentials; record any protocol differences. **Deps:** 4.4/4.8. **Accept:**
  real prompts complete through the CLI with both adapters.

### Phase 5 — Lua as the extension language (complete)

Goal: OpenTeam is a Go-powered, Lua-extensible orchestration platform. Lua is
the only config language and can implement harness behavior, tools, workflows,
and team definitions through a documented, capability-based Go API. The
universal Go harness interface remains unchanged; built-in Go harnesses and
Lua harnesses meet at one registry.

- [x] 5.1 Make Lua the only configuration language: `config.Load` rejects JSON;
  add `settings`, `extensions`, and `team(...)` to the Lua DSL; update CLI and
  config tests. **Deps:** Phase 4. **Accept:** Lua config tests cover structured
  settings, extension paths, teams, and rejection of JSON paths.
- [x] 5.2 Generalize `harness.Registry` from Go funcs to `harness.Factory`,
  keeping the existing `Register(name, func(...))` call sites working.
  **Deps:** 5.1. **Accept:** registry tests prove duplicate/unknown behavior and
  Go factories still create adapters.
- [x] 5.3 Add `internal/extension`: manifest parsing, permission validation,
  dependency ordering, one VM per extension, lifecycle, registration tables,
  and a single dispatcher goroutine per VM. **Deps:** 5.1. **Accept:** tests
  load modules, register harnesses/tools/workflows, reject undeclared APIs, and
  close cleanly.
- [x] 5.4 Implement the `opent.*` API: registration, controlled `require`,
  JSON, logging, time/uuid, confined `fs.read`, event publish/subscribe, and
  allow-listed `process.spawn`. **Deps:** 5.3. **Accept:** extension tests prove
  raw OS APIs stay denied and undeclared modules/commands/events/paths fail.
- [x] 5.5 Add `internal/harness/lua`: Lua factory proxy implementing
  `harness.Harness`, table conversions, capability validation, typed event
  forwarding, and lifecycle cleanup. **Deps:** 5.2, 5.3. **Accept:** an app
  integration test completes a task through a Lua-defined harness and persists
  its session/result.
- [x] 5.6 Wire extension loading into `app.New` before coordinator construction
  and close extension VMs on shutdown. **Deps:** 5.5. **Accept:** existing
  OpenCode/Pi/linejson tests still pass with no extensions configured.
- [x] 5.7 Add Lua examples and update `ARCHITECTURE.md`, `DECISIONS.md`
  (D029–D033 supersede D019/D020/D025), `README.md`, and this plan.
  **Deps:** 5.1–5.6. **Accept:** docs describe Go runtime + Lua extensions, not
  a config-only DSL; `go test ./...`, `go test -race ./...`, `go vet ./...`, and
  `git diff --check` pass.

- [x] 5.8 Port the OpenCode ACP client into the shipped `extensions/opencode`
  Lua extension, removing `internal/harness/opencode`. Keep the Go core as the
  universal interface, process boundary, and event bus; preserve adapter
  coverage through app-level tests (streaming events, permissions, bad version,
  bad stop reason, cancellation, and clean shutdown). **Deps:** 5.1–5.6, 4.8.
  **Accept:** the mock ACP host completes tasks through the Lua extension, all
  checks pass, and docs describe Lua-owned ACP framing.

Remote execution and out-of-process extension protocols remain future work;
this phase keeps extension code inside the app's sandboxed Lua runtime.

### Phase 6 — Interactive TUI (complete)

Goal: provide a full-window terminal client for the existing headless core with
live events, task history, and task submission, without changing harness or
coordinator behavior.

- [x] 6.1 Add `store.ListAllTasks` so read-only clients can load recent task
  history across agent instances without knowing instance IDs. **Deps:** Phase
  2. **Accept:** store test returns all tasks newest first.
- [x] 6.2 Add `internal/tui`: a Bubble Tea v2 model with agent/task panes, task
  detail, a bounded live event log, a single-line composer, keyboard help, and
  responsive layout. Core calls run as commands; bus events stream into Update.
  **Deps:** 6.1. **Accept:** unit tests cover rendering, submission, refresh,
  navigation, pasting, and Ctrl+C/`q` shutdown through a real App and mock
  harness.
- [x] 6.3 Add `openteam tui -config FILE.lua`, keeping `openteam run` unchanged.
  The TUI starts the async worker pool, shuts it down on quit, and leaves `App`
  ownership to the CLI. **Deps:** 6.2. **Accept:** CLI help shows both commands
  and a piped-input smoke run exits cleanly.
- [x] 6.4 Update README/ARCHITECTURE/DECISIONS and run the full checks. **Deps:**
  6.1–6.3. **Accept:** `go test ./...`, `go test -race ./...`, `go vet ./...`,
  and `git diff --check` pass.

## First vertical slice and how it is tested

The slice is deliberately narrow and entirely headless:

1. `app.App` loads a small Lua config pointing at a harness named `mock` whose
   command is the test mock host (or `cmd/mockharness` in manual runs).
2. The coordinator creates an `AgentDefinition`, an `AgentInstance`, and a
   `Task`, then calls `harness.Start` through the local process runner.
3. It sends a `message.Message` with text `"hello"` to the running harness.
4. The mock host emits `message.started` and `message.completed` (payload
   `"echo: hello"`) as newline-delimited JSON on stdout; the adapter converts
   them to typed `event.Event` values and forwards them to the event bus.
5. The coordinator marks the task complete, stores its result in SQLite, calls
   `harness.Stop`, and closes the runner.
6. An integration test in `internal/app` uses a temporary SQLite database and
   the test-binary helper-process pattern to assert: exactly one agent started
   event, message completion text, task state `completed`, persisted result,
   instance state `stopped`, and no surviving child process/handle.

This proves process management, harness abstraction, events, tasks, persistence,
and clean shutdown without depending on Pi, OpenCode, a provider, or a UI.

## Session log

- 2026-11-29: Created plan, architecture, and decisions documents. No core code
  written yet.
- 2026-11-29: Implemented Phase 1. `go test ./...`, `go test -race ./...`, and
  `go vet ./...` pass. CLI smoke test with the mock harness returned
  `echo: hello`. Commit `44514cd` contains the implementation; a docs-only
  follow-up commit marks 1.12 complete. No blockers. Next session: read the
  three docs, then start Phase 2.1 (async task pump and delegation).
- 2026-11-29: Implemented Phase 2 tasks 2.1–2.5: parent/child tasks, queued
  events, store migration and queue listing, shared prepare/runTask, Submit/
  Delegate, worker pool with recovery, Shutdown/cancellation, config and app
  wiring. Fixed a bus close/cancel panic and a cancellation persistence bug.
  `go test ./...`, `go test -race ./...`, and `go vet ./...` pass. Commit
  `83bce2c` contains the implementation; a docs-only follow-up marks 2.6
  complete. No blockers. Next session: read the three docs, then start Phase 3
  (Lua config and sandbox).
- 2026-11-29: Implemented Phase 3 tasks 3.1–3.3: sandboxed gopher-lua runtime,
  strict `config`/`harness`/`agent` DSL, extension-based loading, Lua example,
  and end-to-end app/CLI runs from Lua config. Fixed missing top-level Lua
  fields overwriting JSON-equivalent defaults. `go test ./...`,
  `go test -race ./...`, and `go vet ./...` pass. Commit `49e06d6` contains the
  implementation; a docs-only follow-up marks 3.4 complete. No blockers. Next
  session: read the three docs, then start Phase 4 (real harness adapter).
- 2026-11-29: Created the public GitHub remote
  `https://github.com/Patient1012/openteam` with `gh` and changed the Go module
  path from `github.com/noah/openteam` to `github.com/Patient1012/openteam`
  (D022). Verified with `go build ./...`, `go test ./...`, `go test -race ./...`,
  and `go vet ./...`; local `master` matches `origin/master` at `b460caf`, so
  all commits are pushed.
- 2026-11-29: Started Phase 4 with the OpenCode ACP adapter (D023–D026).
  Added `internal/harness/opencode`, `internal/harness/acphost`, `cmd/mockacp`,
  the `opencode` registry factory, and Lua example config. Adapter and app tests
  cover negotiation, streamed events, permission policy, persistence, bad ACP
  version, bad stop reason, and clean shutdown. `go test ./...`,
  `go test -race ./...`, and `go vet ./...` pass. A CLI smoke run from
  `config.example.opencode.lua` with `cmd/mockacp` printed
  `task ...: completed` and `echo: hello`. Next step: 4.4 live OpenCode smoke
  test with provider credentials. Committed as `fb2d94c` and pushed.
- 2026-11-29: Implemented Phase 4 Pi RPC adapter (D027–D028). Added
  `internal/harness/pi`, `internal/harness/pihost`, `cmd/mockpirpc`, the `pi`
  registry factory, and `config.example.pi.lua`. Adapter and app tests cover
  model selection, streamed text/tool events, instruction prefixing, bad stop
  reasons, session persistence, and clean shutdown. Docs and plan updated.
  `go test ./...`, `go test -race ./...`, and `go vet ./...` pass. A CLI smoke
  run from `config.example.pi.lua` with `cmd/mockpirpc` printed
  `task ...: completed` and `echo: hello`. Next step: 4.9 live smoke tests for
  OpenCode and Pi with provider credentials.
- 2026-11-29: Reworked Lua from a config DSL into the configuration and
  extension language (D029–D033, superseding D019/D020/D025). Lua is now the
  only config format; JSON loading and `config.example.json` were removed. Added
  extension manifests, permission-gated `opent.*` APIs, one dispatcher-owned VM
  per extension, a unified `harness.Factory` registry, and a Lua harness proxy
  that implements the unchanged `harness.Harness` interface. Tools, workflows,
  and teams are registered from Lua; `opent.process.spawn` supports controlled
  line-oriented subprocess protocols. `go test ./...`, `go test -race ./...`,
  `go vet ./...`, and `git diff --check` pass, including an end-to-end task run
  through a Lua-defined harness. Live provider smoke tests 4.4/4.9 remain
  pending because they need signed-in credentials.
- 2026-11-30: Ported the OpenCode ACP client from Go into the shipped
  `extensions/opencode` Lua extension (D034). The coordinator now avoids event
  feedback loops between extension publications and harness forwarding, and
  process handles expose non-blocking close/cancel to extensions. Restored
  app-level coverage for streamed events, all permission policies, invalid
  options, bad protocol version, bad stop reason, and cancellation against a
  slow mock ACP host. `go test ./...`, `go test -race ./...`, `go vet ./...`,
  and `git diff --check` pass. A CLI smoke run from a temporary Lua config with
  `cmd/mockacp` printed `task ...: completed` and `echo: hello`. Live provider
  smoke tests 4.4/4.9 remain blocked by missing provider credentials.
- 2026-11-30: Implemented Phase 6 interactive TUI (D035) with Bubble Tea v2.
  Added agent/task/event panes, task detail, async submission and refresh,
  keyboard navigation, deterministic shutdown, `openteam tui`, and read-only
  `store.ListAllTasks`. Fixed a submit-path race by loading the task copy from
  SQLite instead of reading a task the worker pool may already mutate.
  `go test ./...`, `go test -race ./...`, `go vet ./...`, and `git diff --check`
  pass. The run command and Lua smoke config still work; TUI smoke run with
  piped input exits cleanly.
- 2026-11-30: Ported the Pi RPC harness from Go into the shipped `extensions/pi`
  Lua extension, mirroring the OpenCode port (5.8). Removed `internal/harness/pi`
  and its app registration; `internal/harness/pihost/host.go` now owns its own
  wire types and the mock gains an `OPENTEAM_PI_SLOW` mode. Refactored
  `internal/app/app_test.go` to share a `luaIntegrationExtension` helper across
  the opencode and pi extensions and added `TestPiModelValidation`,
  `TestPiProtocolFailures`, and `TestPiCancellation`. Fixed the Lua stop-reason
  message to match the original Go adapter ("prompt stopped with ...") and the
  persisted session-ref assertion to accept the extension-returned placeholder,
  since the async `get_state` resolves after `start()` returns. `go test ./...`,
  `go test -race ./...`, `go vet ./...`, and `git diff --check` pass; a CLI
  smoke run from a temporary Lua config with `cmd/mockpirpc` printed
  `task ...: completed` and `echo: hello`. Live provider smoke tests 4.4/4.9
  remain blocked by missing provider credentials.
- 2026-11-30: Added Claude Code and OpenAI Codex CLI harness extensions
  (extensions/claude, extensions/codex). Both follow the existing Lua
  extension pattern: spawn the CLI via opent.process.spawn, read JSONL
  stdout, translate to typed core events. Claude Code uses
  `claude -p --output-format=stream-json --verbose`; Codex uses
  `codex exec --json`. Both detect authentication failures from CLI output
  and surface them as agent.error. Config options include model, permission
  mode/sandbox, working directory, and additional args. No credentials are
  stored in OpenTeam config; each CLI handles its own auth. Added
  config.example.claude.lua and config.example.codex.lua. Added mock CLI
  scripts (mock-claude.sh, mock-codex.sh) and 15 app-level tests covering
  extension loading, harness registration, success, streaming, auth errors,
  model/sandbox options, cancellation, multiple conversations, persistence,
  and error messages. `go test ./...`, `go test -race ./...`, `go vet ./...`,
  and `git diff --check` pass. Live provider smoke tests remain blocked by
  missing credentials.
- 2026-11-30: Completed application functionality pass. Added GitHub Actions
  CI workflow (.github/workflows/ci.yml) with build, vet, format check, diff
  check, unit tests, and race detection. Added a manually triggered live
  provider smoke test workflow. Implemented Pi harness SessionManager
  (list_sessions, resume_session, delete_session) with `sessions = true`
  capability, plus Coordinator.Registry() and WithRegistry() for test access.
  Added TUI submitting state with visual feedback in the status bar and input
  strip. Added extension system tests for concurrent operations, invalid
  manifests, and permission violations. All checks pass: go test ./...,
  go test -race ./..., go vet ./..., git diff --check.
