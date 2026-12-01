# OpenTeam Functionality Audit

Status: **In progress** - auditing all subsystems before implementation.

## Audit Method

For each subsystem: works / partial / broken / missing / testable.

---

## 1. Build & Toolchain

| Check | Status | Notes |
|-------|--------|-------|
| `go build ./...` | working | All packages compile |
| `go vet ./...` | working | No vet issues |
| `git diff --check` | working | No whitespace/trailing issues |

---

## 2. Unit Tests (per-package)

| Package | Status | Notes |
|---------|--------|-------|
| `internal/core` | working | State transitions/validation covered |
| `internal/event` | working | Bus publish/subscribe/unsubscribe/close/cancel |
| `internal/message` | working | Message format |
| `internal/harness` | working | Registry duplicate/unknown/capabilities |
| `internal/harness/lua` | working | Lua factory proxy |
| `internal/process` | working | Start/write/read/termination |
| `internal/store` | working | CRUD, migrations, sentinel errors |
| `internal/config` | working | Lua config loader, defaults, invalid input |
| `internal/lua` | working | Sandbox, forbidden APIs, infinite loop |
| `internal/extension` | working | Manifest, permissions, module loading |
| `internal/harness/linejson` | working | Mock host protocol |
| `internal/harness/lua` | working | Lua harness proxy |
| `internal/tui` | working | Navigation, paste, quit, focus, streaming |
| `internal/app` | working | End-to-end vertical slice |
| `cmd/openteam` | working | CLI smoke tests |

---

## 3. Conversation System (PRIORITY)

| Requirement | Status | Details |
|-------------|--------|---------|
| Start conversation with selected agent | partial | `App.Submit` works; TUI submits to selected agent |
| Send without blocking TUI | working | Commands return typed messages |
| Receive streaming responses | partial | `message.updated` updates last agent message in place |
| Tool calls/results displayed | partial | Tool events create tool blocks |
| Errors/interrupted responses | partial | `agent.error`/`task.failed` create error blocks |
| Correct conversation/task identity | partial | Events routed by `TaskID` |
| Multiple independent conversations | partial | `conversations` map keyed by `TaskID` |
| No message leakage between conversations | working | `addEvent` checks `e.TaskID != c.taskID` |
| Cancellation handling | partial | `Stop` cancels turn; `pump` reports cancellation |
| Persistent conversation history | partial | `messages` table exists; coordinator persists; TUI loads |
| Session resumption | missing | `SessionManager` interface exists but no harness implements it |

## 4. TUI Functionality

| Requirement | Status | Details |
|-------------|--------|---------|
| Agent selection | working | Focus state machine + Tab cycling |
| Conversation selection/creation | partial | `openTaskConversation` opens existing; no "new conversation" UI |
| Persistent conversation history | partial | Loads from `messages` table |
| Multiline message composer | working | `textarea.go` component |
| Live streaming rendering | working | `message.updated` updates in place |
| Scrollable conversation | working | `ConversationBuffer.scroll` + viewport |
| Tool execution indicators | working | `tool.started`/`tool.completed` blocks |
| Clear error presentation | working | `agent.error`/`task.failed` blocks |
| Cancellation of running tasks | partial | `q` quits from any panel; no per-task cancel |
| Keyboard navigation/focus | working | `focusArea` state machine |
| Keyboard help overlay | working | `help.go` toggle with `?` |
| Responsive layouts | partial | Minimum 48x12; no stacked small-screen fallback |
| Empty states | partial | "no tasks yet", "select a task" messages |
| Loading states | missing | No "submitting…" spinner/disabled input |
| Graceful shutdown | working | `q`/`ctrl+c` → `Shutdown` → `Close` |
| Unicode cursor positioning | unknown | Need to audit `textarea.go` rune handling |

## 5. Harness Implementations

| Harness | Start | Send | Stream | Errors | Auth | Cancel | Clean Shutdown | Multi-conv | Caps Accurate |
|---------|-------|------|--------|--------|------|--------|----------------|------------|---------------|
| mock | working | working | n/a | n/a | n/a | n/a | working | n/a | working |
| linejson | working | working | partial | partial | n/a | partial | working | n/a | working |
| opencode (Lua ext) | working | working | working | working | working | working | working | partial | working |
| pi (Lua ext) | working | working | working | working | working | working | working | partial | working |
| claude (Lua ext) | working | working | working | working | working | working | working | partial | working |
| codex (Lua ext) | working | working | working | working | working | working | working | partial | working |

## 6. Lua Extension System

| Requirement | Status | Notes |
|-------------|--------|-------|
| Extension discovery/loading | working | `extension.Manager.Load` |
| Manifest validation | working | `manifest.go` `parseManifest` |
| Dependency ordering | working | `orderCandidates` topological sort |
| Permission enforcement | working | Deny-by-default manifest permissions |
| Module loading | working | `opent.require` confined to declared paths |
| Harness registration | working | `opent.register.harness` |
| Process spawning | working | `opent.process.spawn` allow-listed commands |
| Event publish/subscribe | working | `opent.event.publish`/`subscribe` |
| Error propagation | working | Lua panics recovered by dispatcher |
| VM lifecycle/shutdown | working | `VM.Close` stops processes/subscriptions |
| Thread safety (dispatcher) | working | All Lua access via `vm.jobs` |
| Tests for simultaneous ops | missing | No concurrency tests for VM |
| Tests for invalid manifests | missing | No manifest rejection tests |
| Tests for permission violations | partial | Extension tests exist |

## 7. Storage & Recovery

| Requirement | Status | Notes |
|-------------|--------|-------|
| Conversations/messages persist | partial | `messages` table + coordinator pump |
| Tasks/results persist | working | `CreateTask`/`UpdateTask` |
| Agent instances persist | working | `CreateAgentInstance`/`UpdateAgentInstance` |
| Sessions associated correctly | working | `CreateSession` links instance → session |
| Restart doesn't corrupt state | working | Migrations in place |
| Interrupted tasks recovered | partial | `ListQueuedTasks` requeues pending/assigned |
| Database migrations | working | Schema + `ensureTaskParentColumn` |
| Concurrent operations safe | unknown | SQLite `SetMaxOpenConns(1)` |

## 8. Error Handling & Reliability

| Scenario | Status | Notes |
|----------|--------|-------|
| Missing executable | working | `process.Start` returns error |
| Invalid config | working | `config.Validate` rejects |
| Invalid Lua extension | working | `App.New` fails on load error |
| Auth errors | partial | Detected from CLI output for claude/codex |
| Provider errors | partial | `agent.error`/`task.failed` |
| Malformed protocol messages | partial | `on_line` decode errors |
| Unexpected process termination | partial | `pump` reports stream closed |
| Cancellation | working | Context propagation to harness |
| Database failures | partial | Store errors propagate |
| Shutdown during active tasks | working | `Shutdown` cancels + waits |

## 9. Automated Testing

| Area | Status | Notes |
|------|--------|-------|
| Mock external deps | working | Mock harnesses, acphost, pihost, mock CLI scripts |
| Normal responses | working | App integration tests |
| Streaming responses | working | TUI + app tests |
| Empty responses | missing | No test for empty message responses |
| Malformed responses | partial | `on_line` decode error handling |
| Auth failures | working | Claude/Codex auth-error mock modes |
| Rate limits | missing | No rate limit simulation |
| Server errors | partial | Bad version/stop reason tests |
| Timeouts | partial | Context cancellation tests |
| Cancellation | working | Shutdown/cancellation tests |
| Unexpected disconnection | partial | Pump stream-closed handling |
| Multiple concurrent conversations | working | `TestClaudeAndCodexMultipleConversations` |
| Real network in tests | absent | No live provider tests (correct) |

## 10. CI / GitHub Actions

| Requirement | Status | Notes |
|-------------|--------|-------|
| Build workflow | missing | No `.github/workflows` |
| Unit tests | missing | No CI |
| Race detection | missing | No CI |
| go vet | missing | No CI |
| Lua config validation | missing | No CI |
| Formatting checks | missing | No CI |
| Live-provider smoke test | missing | Manual only (correct - needs credentials) |

---

## Priority Order for Implementation

1. **Conversation persistence completeness** - verify coordinator pump correctly persists all message types; verify TUI loads/restores correctly
2. **TUI empty states & loading states** - missing "submitting…" state, better empty conversation UX
3. **Session resumption support** - `SessionManager` interface exists but no harness implements it; need at least one harness (pi or opencode) to support it
4. **CI workflow** - GitHub Actions for build/test/race/vet
5. **Error handling gaps** - missing executable, invalid extension, malformed messages
6. **Documentation consistency** - README vs actual implementation