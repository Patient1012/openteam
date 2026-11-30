# OpenTeam Technical Decisions

Decisions are recorded as small ADR-style entries. When a decision changes,
append a new entry with the date and link it to the superseded entry.

## 2026-11-29 — D001: Empty repository, build from scratch

- **Context:** `openteam/` had no files, module, or git history.
- **Decision:** Initialise a fresh Go module `github.com/noah/openteam` and a git
  repository in `openteam/`, matching the maintainer's existing local Go module
  naming convention (`github.com/noah/...`).
- **Alternatives:** Reuse `simple-persona-harness` code; place OpenTeam inside an
  existing project.
- **Reason:** OpenTeam is a separate product with different architecture; copying
  a TUI-first codebase would violate core/client separation.
- **Consequence:** No shared code with the TUI; the mock harness is written from
  scratch for protocol testing.

## 2026-11-29 — D002: Core starts with JSON config, Lua added later

- **Context:** Lua is a project goal, but the first vertical slice must not
  depend on a parser/runtime that is not yet vetted.
- **Decision:** `internal/config` reads JSON with the standard library in Phase 1.
  Lua becomes an additional configuration/definition source in Phase 3 behind
  explicit APIs.
- **Alternatives:** Make Lua the primary config format immediately; use YAML.
- **Reason:** Standard-library JSON removes a dependency and keeps the slice
  testable. Lua execution raises sandboxing questions that deserve their own
  phase and decisions.
- **Consequence:** Config is declarative in Phase 1; Lua-driven behaviour is not
  available until Phase 3.
- **Superseded by D029:** Lua is now the only configuration and extension
  language; JSON config loading was removed in Phase 5.

## 2026-11-29 — D003: Newline-delimited JSON as the first structured protocol

- **Context:** Harnesses such as OpenCode may offer JSON-RPC over stdio;
  the mock needs a simple, deterministic protocol for tests.
- **Decision:** Use one JSON object per line over stdin/stdout for request,
  response, and event frames inside `harness/linejson`. Framing lives in the
  adapter; stderr is treated as logs only.
- **Alternatives:** Raw text with sentinel markers; full JSON-RPC 2.0 including
  batching and notifications immediately; WebSockets.
- **Reason:** Line framing is easy to test and debug, and has the same lifecycle
  shape as JSON-RPC (id, method, params, result, error). Batching is not needed
  for the slice; it can be added inside the adapter later without affecting the
  core.
- **Consequence:** Adapters for real harnesses can replace framing while keeping
  `harness.Harness` unchanged.

## 2026-11-29 — D004: SQLite via a single store interface

- **Context:** Persistent state is required, but the core must not depend on
  database details.
- **Decision:** Define `store.Store` in the core-facing package; implement it once
  with `database/sql` and a Go SQLite driver. Driver choice is an implementation
  detail revisited when the dependency is added.
- **Alternatives:** Store JSON files; expose `database/sql` directly to the
  coordinator.
- **Reason:** Files cannot express task/index relationships reliably; exposing
  SQL would couple all callers to SQLite and make testing harder.
- **Consequence:** Tests can use a temporary database or a future fake store
  without changing coordinator code.

## 2026-11-29 — D005: Synchronous coordinator for the first slice

- **Context:** A full event-driven autonomous coordinator would require task
  queues, delegation, and cancellation semantics before anything runs.
- **Decision:** Phase 1 exposes `Coordinator.Execute(ctx, request)` which runs a
  single task to completion and stops the agent. Phase 2 adds asynchronous
  assignment and delegation.
- **Alternatives:** Build the full planner/queue first.
- **Reason:** The priority is a verified process → message → event → result →
  shutdown path. A synchronous API is easier to test and is a subset of the
  later async design.
- **Consequence:** Callers cannot run parallel tasks through the coordinator
  until Phase 2; this is documented rather than hidden.

## 2026-11-29 — D006: Capability flags instead of assumed features

- **Context:** Harnesses differ: some support sessions, tools, interrupts, or
  their own models; others do not.
- **Decision:** `harness.Capabilities` reports optional features, and optional
  method sets (e.g. `SessionManager`) are separate interfaces discovered by type
  assertion.
- **Alternatives:** One large interface where unsupported methods return errors.
- **Reason:** A large interface makes it impossible to tell whether a feature is
  genuinely absent or simply failing, and encourages adapters to fake support.
- **Consequence:** Callers must check capabilities before use; tests cover both
  capable and incapable harnesses.

## 2026-11-29 — D007: No terminal emulator in the core

- **Context:** Agents should be able to run headlessly with permitted tools.
- **Decision:** The process layer uses `os/exec` with piped stdio only. Pseudo-
  terminal allocation is not part of Phase 1.
- **Alternatives:** Always attach a PTY because some CLIs behave differently.
- **Reason:** A PTY is a presentation concern and breaks clean protocol framing;
  harnesses that need one can request it through their own adapter later.
- **Consequence:** Real harness adapters may need to add PTY support behind their
  own configuration, without changing the core.

## 2026-11-29 — D008: modernc.org/sqlite v1.60.0 as the first driver

- **Context:** `store.Store` needs a SQLite implementation that works on the
  maintainer's Linux machine and remains portable.
- **Decision:** Use `modernc.org/sqlite` (pure Go, no CGO) via `database/sql`.
- **Alternatives:** `mattn/go-sqlite3` (requires CGO/gcc); a bespoke file store.
- **Reason:** The driver downloaded cleanly from the Go proxy, needs no C
  toolchain at runtime, and keeps the core portable.
- **Consequence:** The dependency is confined to `internal/store/sqlite.go`;
  swapping drivers does not affect other packages.

## 2026-11-29 — D009: Subscriptions expose Done instead of closing their event channel

- **Context:** A publisher can race with a subscriber cancelling; closing the
  events channel from the bus risks send-on-closed-channel panics.
- **Decision:** `event.Subscription` exposes `C()` and `Done()`. Cancellation
  removes the subscriber and closes `Done`, but never closes `C()`. Harness
  adapters (single-publisher channels) do close their own event channels.
- **Alternatives:** Close `C()` under the bus mutex and synchronise all sends.
- **Reason:** Avoids a class of races without a global send lock, and gives
  consumers a clear cancellation signal.
- **Consequence:** Consumers must select on both `C()` and `Done()` when they
  need to notice cancellation; the coordinator does this via context.

## 2026-11-29 — D010: Config is the definition source in Phase 1

- **Context:** The SQLite schema includes `agent_definitions`, but the
  coordinator needs a definition before it can create an instance.
- **Decision:** In Phase 1, `app.App` loads definitions from JSON config and
  does not write them to SQLite. Instances, sessions, tasks, and results are
  persisted.
- **Alternatives:** Persist definitions on every app start.
- **Reason:** Config remains the editable source of truth until Lua definitions
  and a definition API exist; duplicating them would introduce sync problems.
- **Consequence:** The definition table is ready but unused in Phase 1; an
  integration test asserts no definition row is created.

## 2026-11-29 — D011: No harness instance caching in Phase 1

- **Context:** A coordinator could reuse harness instances across tasks.
- **Decision:** `app.resolver` creates a fresh harness instance per task.
- **Alternatives:** Cache one adapter per configured harness name.
- **Reason:** The linejson adapter owns one process/session in Phase 1; caching
  would make a second task fail or silently share state.
- **Consequence:** Each task has an isolated process and clean shutdown. Caching
  becomes useful only after adapters support multiple sessions (Phase 2+).

## 2026-11-29 — D012: Async coordinator grows from the synchronous path

- **Context:** Phase 2 needs non-blocking submission and concurrent execution,
  but Phase 1's `Execute` is covered by acceptance tests and used by the CLI.
- **Decision:** Extract `prepare` (persist instance/session/task) and `runTask`
  (harness lifecycle) from `Execute`. `Submit` enqueues prepared work for the
  `Run` worker pool; `Execute` calls the same helpers inline.
- **Alternatives:** Rewrite `Execute` on top of the queue and wait for events;
  keep a separate async coordinator implementation.
- **Reason:** Reusing helpers prevents divergent task semantics, while keeping
  `Execute` blocking preserves the CLI and Phase 1 tests without a hidden
  dependency on a running worker loop.
- **Consequence:** Both paths share persistence and failure handling; tests
  must cover both entry points.

## 2026-11-29 — D013: Delegation is recorded, not autonomous

- **Context:** The vision includes delegation, but an autonomous planner would
  be speculative before real harnesses exist.
- **Decision:** Add `Task.ParentID` and `Delegate(parentID, request)` so callers
  can submit child tasks and the core records/emits the relationship. Harnesses
  do not yet spawn children themselves.
- **Alternatives:** Build an autonomous planner and agent-to-agent messaging in
  Phase 2.
- **Reason:** A parent/child record gives future agents a concrete primitive to
  build on without pretending the coordinator can plan yet.
- **Consequence:** `task.delegated` indicates a relationship recorded by a
  client, not proof that an agent requested the work.

## 2026-11-29 — D014: Persisted pending tasks are requeued on startup

- **Context:** Submitting persists a task before it runs; a restart could leave
  a pending row with no in-memory queue entry.
- **Decision:** `Run` loads pending tasks from `store.ListQueuedTasks` and
  enqueues them before starting workers. Tasks in `assigned` state are also
  requeued because no worker could still own them after a restart.
- **Alternatives:** Treat persisted tasks as abandoned and require clients to
  resubmit.
- **Reason:** The database is the durable source of task state; recovery should
  not require client knowledge.
- **Consequence:** A task interrupted after being assigned may run twice; this
  is acceptable in Phase 2 and must be noted when idempotency is introduced.

## 2026-11-29 — D015: Failure persistence uses a fresh context

- **Context:** Phase 2 shutdown cancels the worker context, while `Shutdown`
  promises that in-flight tasks are recorded as failed. Passing the cancelled
  context to SQLite caused the failure update to be skipped.
- **Decision:** `coordinator.fail` writes task/instance state and publishes the
  failure using a short `context.Background()` timeout.
- **Alternatives:** Ignore cancellation errors in the store; let callers record
  failures themselves.
- **Reason:** The failure record is part of the coordinator's contract and must
  survive the event that caused it.
- **Consequence:** Failure persistence is decoupled from request cancellation;
  tests assert the failed state after shutdown.

## 2026-11-29 — D016: `App.Run` stays synchronous; `App.Serve` runs the worker pool

- **Context:** `App.Run(ctx, agent, message)` was the Phase 1 synchronous API
  used by the CLI; adding a blocking worker-loop method under the same name
  would collide and confuse clients.
- **Decision:** Keep `App.Run` for one inline task and add `App.Serve(ctx)` for
  the async worker pool.
- **Alternatives:** Rename the Phase 1 method and update the CLI; make `Run`
  auto-detect the call shape.
- **Reason:** Preserves compatibility and makes the blocking nature of the
  worker loop explicit at the call site.
- **Consequence:** Clients wanting async work call `Submit`/`Delegate`, start
  `Serve` in a goroutine, then `Shutdown`.

## 2026-11-29 — D017: Subscription cancellation is safe after bus close

- **Context:** `Bus.Close` closes subscription `Done` channels; a later
  `Subscription.Cancel` attempted to close them again and panicked.
- **Decision:** `Cancel` checks that the subscription is still registered before
  closing `Done`; cancellation after bus closure is a no-op.
- **Alternatives:** Require clients never to call Cancel after Close.
- **Reason:** `defer sub.Cancel()` is idiomatic Go and must not panic when the
  app closes the bus first.
- **Consequence:** A regression test covers close-then-cancel.

## 2026-11-29 — D018: gopher-lua as the embedded runtime

- **Context:** Phase 3 needs an embedded Lua interpreter that is pure Go and
  can be embedded without CGO or external processes.
- **Decision:** Use `github.com/yuin/gopher-lua` (latest stable v1.1.x) inside
  `internal/lua`; no other Lua dependency is added.
- **Alternatives:** `aarzilli/golua` (CGO), shelling out to a `lua` binary,
  writing a Lua parser from scratch.
- **Reason:** Pure Go keeps the core portable; the dependency stays confined to
  the Lua package and config loader.
- **Consequence:** Sandboxing depends on gopher-lua's ability to open selected
  libraries and to check a context during execution; tests cover both.

## 2026-11-29 — D019: Lua config uses an explicit DSL, not a general Go bridge

- **Context:** A generic "call any Go function from Lua" bridge would quietly
  expand the attack surface and make config hard to audit.
- **Decision:** Scripts may call only `config`, `harness`, and `agent` with Lua
  tables of allow-listed fields. The callbacks validate types and write into a
  Go builder. No Go objects, methods, file APIs, or `eval` are exposed.
- **Alternatives:** Expose the whole `config.Config` structure via reflection;
  let scripts return arbitrary tables interpreted by Go without validation.
- **Reason:** Configuration is data; an allow-list gives clear errors and keeps
  the sandbox boundary reviewable.
- **Consequence:** New config fields require an explicit Go callback change;
  unknown fields are rejected rather than ignored.
- **Superseded by D030:** the config VM keeps strict field validation, but Lua
  is no longer limited to configuration data; extension VMs receive a documented
  OpenTeam API.

## 2026-11-29 — D020: Lua loading is selected by file extension

- **Context:** Existing users have JSON configs and the CLI defaults to
  `openteam.json`; changing the format silently would be a breaking change.
- **Decision:** `config.Load` sends `.lua` files to `LoadLua` and all other
  paths to the existing JSON loader. Both share normalization and validation.
- **Alternatives:** Auto-detect by content; add a `--format` flag; replace JSON.
- **Reason:** Extension dispatch is predictable, preserves compatibility, and
  needs no new CLI flag.
- **Consequence:** A Lua config must use a `.lua` suffix; JSON remains the
  default for existing paths.
- **Superseded by D029:** Lua is now the only configuration language; JSON
  configs are rejected.

## 2026-11-29 — D021: Lua execution is context-bounded and side-effect free

- **Context:** An infinite loop or an unexpected `print` in a config script
  must not hang or pollute the core process.
- **Decision:** Each Lua state is bound to a `context.Context` with a timeout,
  opens only `base`, `string`, `table`, and `math`, makes `print` a no-op, and
  installs clear denial stubs for OS/file/package/debug and dynamic loading
  functions.
- **Alternatives:** Trust config authors; use OS-level process isolation for
  every config load.
- **Reason:** Config is trusted but still must be bounded; process isolation
  is disproportionate for a local config file.
- **Consequence:** Tests assert forbidden calls fail and an infinite loop is
  stopped by the deadline.

## 2026-11-29 — D022: Module path follows the GitHub remote (supersedes D001)

- **Context:** `gh` is authenticated as `Patient1012`, so the public remote was
  created at `github.com/Patient1012/openteam`. The initial module path from
  D001 (`github.com/noah/openteam`) no longer matches the remote.
- **Decision:** Change the Go module path and all internal imports to
  `github.com/Patient1012/openteam`. D001 remains as the historical starting
  decision; this entry supersedes only its module-path choice.
- **Alternatives:** Keep the mismatched module path; create the repo under a
  different account (not possible with the current token).
- **Reason:** Go import paths should resolve to the canonical public location.
- **Consequence:** Downstream users import `github.com/Patient1012/openteam/...`.
  A full test run verifies import consistency before pushing.

## 2026-11-29 — D023: OpenCode integration uses ACP, not the HTTP API

- **Context:** Phase 4 needs the first real harness. OpenCode exposes both an
  HTTP API and an Agent Client Protocol stdio server (`opencode acp`).
- **Decision:** Implement ACP v1 in `internal/harness/opencode` behind the
  existing `harness.Harness` interface. Do not add an HTTP client or share a
  background service.
- **Alternatives:** Drive `opencode run` with text output; use the HTTP API;
  start Pi first.
- **Reason:** ACP is a structured, session-oriented protocol with streaming
  updates and cancels. It fits the lifecycle contract and keeps the adapter
  process-local like the existing linejson adapter.
- **Consequence:** The adapter validates ACP version 1, treats `end_turn` and
  `max_tokens` as successful stop reasons, and fails other stop reasons.

## 2026-11-29 — D024: Headless permission policy answers ACP requests locally

- **Context:** OpenCode sends `session/request_permission` during tool calls.
  The Go core has no UI, so leaving the request unanswered would hang tasks.
- **Decision:** Answer permission requests from a harness option:
  `allow_once` (default), `allow_always`, `deny`, or `cancelled`. Unknown values
  fail at adapter construction. Cancelling a turn answers pending requests
  with the ACP `cancelled` outcome.
- **Alternatives:** Advertise elicitation and implement a mock UI; deny all
  tools; ignore the request.
- **Reason:** A small explicit policy keeps unattended runs deterministic and
  makes the security trade-off visible in config rather than hidden in code.
- **Consequence:** `allow_once` permits tool execution for one operation; users
  who want stricter runs must set `deny`.

## 2026-11-29 — D025: Harness plugins are selected by the Lua DSL

- **Context:** The maintainer described harnesses as plugin-like units, and
  Phase 3 already provides a sandboxed Lua config DSL.
- **Decision:** Keep harness adapters in Go behind the registry. A Lua
  `harness("name", {type = "opencode", ...})` block is the declarative plugin
  entry point; no Lua-defined adapter behavior or OpenCode-side plugin is added
  in this phase.
- **Alternatives:** Add a Lua plugin runtime for adapter hooks; write an
  OpenCode plugin exposing custom RPC methods.
- **Reason:** The existing allow-listed DSL already validates fields and types,
  and a Go adapter keeps protocol handling testable inside the core boundary.
- **Consequence:** Adding a new harness still requires a registered Go factory,
  but selecting and configuring it stays a config-only change.
- **Superseded by D031:** Lua extensions can now implement harness behavior in
  Lua behind the same universal Go interface.

## 2026-11-29 — D026: ACP fixtures come from a mock agent, not a live provider

- **Context:** Phase 4 protocol tests must be deterministic and must not need
  credentials or network access.
- **Decision:** Share `internal/harness/acphost` between adapter tests,
  app-level tests, and `cmd/mockacp`. Record representative JSON-RPC frames as
  mock behavior instead of calling a live OpenCode provider in CI.
- **Alternatives:** Require a signed-in provider for integration tests; record
  real transcripts and replay them without a mock implementation.
- **Reason:** Protocol-level assertions are about the adapter, not model
  quality or provider availability.
- **Consequence:** A live OpenCode smoke test remains a manual verification
  step before Phase 4 is declared fully complete.

## 2026-11-29 — D027: Pi integration uses RPC mode, not `pi print` output

- **Context:** Phase 4's second harness is Pi. Pi offers a JSONL RPC mode in
  addition to print-oriented CLI output.
- **Decision:** Implement `internal/harness/pi` as a client of `pi --mode rpc`
  behind `harness.Harness`. Do not parse human-readable terminal output.
- **Alternatives:** Use `pi -p` and capture stdout; embed Pi as a library;
  implement an OpenCode-style ACP shim around Pi.
- **Reason:** RPC mode is structured, supports streaming events and abort, and
  keeps process lifecycle identical to the other adapters.
- **Consequence:** The adapter correlates responses by `id`, waits for
  `agent_end` rather than the prompt response, and defaults args to
  `--mode rpc`.

## 2026-11-29 — D028: Pi instructions are prompt context, not a system prompt

- **Context:** Pi RPC has no system-prompt or instruction command. Dropping
  `AgentDefinition.Instructions` would make the harness ignore agent config.
- **Decision:** Prepend instructions to each prompt text, separated by a blank
  line, and require `model` options in `provider/id` form for `set_model`.
- **Alternatives:** Write an instruction file into the cwd; use an extension;
  omit instructions for Pi.
- **Reason:** A prefix is supported by every provider and needs no extra Pi
  extension. The blank line gives mock fixtures a stable way to echo only the
  user message.
- **Consequence:** The mock Pi host strips that prefix; real prompts include
  instructions. `pi.SessionManager` is still not implemented, so capabilities
  report `Sessions: false`.

## 2026-11-29 — D029: Lua is the only configuration language (supersedes D020)

- **Context:** The maintainer clarified that Lua is the primary configuration
  and extension language, not a second declarative format beside JSON.
- **Decision:** `config.Load` accepts only `.lua` files. The CLI defaults to
  `openteam.lua`; JSON loading and `config.example.json` are removed.
- **Alternatives:** Keep JSON for backwards compatibility; auto-detect format;
  add a `--format` flag.
- **Reason:** Two config languages would split the extension model: Lua must
  own global config, harness config, agents, teams, extensions, tools, and
  workflows in one place.
- **Consequence:** Existing JSON configs must be migrated to Lua. Built-in Go
  harnesses and Lua-defined harnesses are configured by the same Lua script.

## 2026-11-29 — D030: Sandboxed extensions use a documented API (supersedes D019/D021 for extensions)

- **Context:** A config-only sandbox cannot support long-lived adapters,
  controlled module loading, or event/message exchange.
- **Decision:** Keep the short-lived config VM side-effect free, and add a
  second extension VM profile. Extension VMs deny raw `os`, `io`, `package`,
  `debug`, `require`, and dynamic loading, but receive a versioned `opent.*`
  API for registration, modules, events, logging, JSON, filesystem reads,
  and controlled process spawning. Every capability is granted by a Lua
  extension manifest and denied by default.
- **Alternatives:** Give every Lua script full standard libraries; expose raw
  Go reflection; run extensions as unrestricted OS processes.
- **Reason:** Lua is now executable extension code, so it needs an API, but the
  security boundary must stay explicit and reviewable.
- **Consequence:** D019's strict config callbacks remain for config values;
  D021's context bound remains, with extension VMs owned by the app lifecycle.
  Raw OS access and network access are still unavailable.

## 2026-11-29 — D031: Lua harnesses implement the universal interface (supersedes D025)

- **Context:** Harnesses must be implementable in Lua, but the Go coordinator
  depends on the stable `harness.Harness` interface.
- **Decision:** Generalize `harness.Registry` to store `harness.Factory`
  implementations. Built-in Go factories and `internal/harness/lua.Factory`
  both register through it. The Lua factory calls a Lua function that returns
  a table implementing `name`, `capabilities`, `start`, `send`, `stop`,
  `events` via `opent.event.publish`, and `close`.
- **Alternatives:** Give Lua a separate harness protocol; make the coordinator
  branch on harness source; parse Lua adapter output from a subprocess.
- **Reason:** The universal interface stays the single contract; only the
  implementation language changes. Go keeps lifecycle and concurrency.
- **Consequence:** Capabilities are reported by Lua and validated in Go;
  `SessionManager` remains false until implemented in the Go proxy. Protocol
  code can live in Lua without changing the coordinator.

## 2026-11-29 — D032: Extension VMs are single-threaded dispatchers

- **Context:** `gopher-lua` states are not safe for concurrent use, while
  harness calls and event callbacks arrive from several goroutines.
- **Decision:** Each extension owns one long-lived VM with a Go dispatcher
  goroutine. All calls, module loads, process callbacks, and event callbacks
  are serialized through that dispatcher. Synchronous calls wait with a
  context; asynchronous callbacks are enqueued.
- **Alternatives:** Create a VM per task; wrap every call in a mutex at call
  sites; allow direct cross-goroutine LState access.
- **Reason:** A single owner prevents races and keeps extension state coherent;
  per-task VMs would duplicate modules and complicate shared tools/workflows.
- **Consequence:** Lua code must not block inside a callback; long work belongs
  in controlled process APIs. `App.Close` closes VMs after harnesses stop.

## 2026-11-29 — D033: Extension process and path access is allow-listed

- **Context:** Lua harnesses need to communicate with subprocesses and read
  local modules, but must not gain arbitrary OS access.
- **Decision:** `opent.process.spawn` accepts only commands named in the
  extension manifest, confines `dir` to the extension root or declared paths,
  and exposes line-oriented stdout to a Lua callback. `opent.fs.read` and
  `opent.require` are confined to the same roots and reject symlinks. Network
  access is not exposed.
- **Alternatives:** Allow `os.execute` and `io.open`; use shell strings;
  permit any absolute path from Lua.
- **Reason:** Controlled APIs cover real harness protocols (ACP, RPC, line
  JSON) without exposing the host.
- **Consequence:** Extension fixtures can spawn allow-listed helpers in tests;
  new integrations require an explicit manifest permission change.

## 2026-11-30 — D034: OpenCode ACP framing lives in a shipped Lua extension

- **Context:** Phase 5 established that Lua extensions can implement harnesses
  behind the unchanged Go interface. `internal/harness/opencode` duplicated
  logic the `opent.*` APIs already support, and its tests could not cover the
  extension path.
- **Decision:** Move ACP v1 negotiation, session setup, permission answers,
  notification translation, prompt completion, and shutdown into
  `extensions/opencode`. Register it from config with `extension("opencode",
  ...)`, remove the Go adapter, and test behavior through `app.Run` against the
  deterministic `acphost` fixture.
- **Alternatives:** Keep the Go adapter and wrap it in Lua; maintain two ACP
  implementations; let the coordinator special-case OpenCode.
- **Reason:** One implementation behind one interface is easier to verify; the
  extension path proves Lua can own a real protocol without weakening the
  sandbox. Go retains lifecycle, event routing, and process privileges.
- **Consequence:** Manifest permissions must name the harness command and ACP
  workspace. Events published by an extension are stamped `OnBus` and not
  republished by the coordinator; forwarded harness events are stamped
  `FromHarness` so Lua subscribers do not see a feedback loop. This refines
  D023/D025 without changing the ACP wire contract.

## 2026-11-30 — D035: The TUI is an asynchronous leaf client

- **Context:** Phase 1 explicitly excluded a UI; later phases added async
  submission, an event bus, and a persistent store. A terminal client now needs
  live updates without coupling the core to Bubble Tea.
- **Decision:** Add `internal/tui` as a Bubble Tea v2 model that calls only
  `App` methods and subscribes to `event.Bus`. Blocking calls become commands
  returning typed messages; the worker pool starts with the model and is shut
  down on quit. `cmd/openteam tui` owns `App` creation and `Close`.
- **Alternatives:** A synchronous CLI-only UI; calling core APIs directly from
  `View`; adding UI callbacks to the coordinator; embedding an HTTP server.
- **Reason:** Bubble Tea's single-threaded update loop cannot tolerate blocking
  calls, and the core must remain UI-agnostic. Commands and bus messages keep
  each state transition deterministic and testable.
- **Consequence:** `store.ListAllTasks` was added as a read-only history query;
  no harness or coordinator behavior changed. Submit uses a fresh store copy
  because the coordinator may mutate its in-memory task immediately after
  queueing. Keyboard help, bounded event history, and alt-screen rendering are
  part of the client, not the core.
