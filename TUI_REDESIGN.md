# OpenTeam TUI Redesign — Design & Implementation Plan

Status: **Implemented** (Phases 1–5 complete)

This document analyzes the existing TUI, identifies gaps, proposes a layout and
interaction model, and lays out a phased implementation plan. All phases have
been implemented and verified with tests.

---

## 1. Existing TUI Assessment

**File:** `internal/tui/tui.go` (614 lines, single file)
**Tests:** `internal/tui/tui_test.go` (171 lines)

### Strengths
- Bubble Tea model with async command pattern (submissions, refreshes, shutdown
  all return typed messages — no blocking calls in Update).
- Event bus subscription; live events flow into the model.
- Store-backed task history via `ListAllTasks`; persists across restarts.
- Responsive minimum-size handling (`>= 48x12`).
- Agent switching (Tab), task navigation (arrows), paste, quit/shutdown.

### Weaknesses vs. requirements
1. **No panel focus.** Tab switches the default agent, not focus between panels.
2. **No keyboard help overlay.** Key hints are a single status line only.
3. **No multiline text area.** Input is a single string; paste collapses
   newlines to spaces; no cursor movement or multiline composition.
4. **No conversation view.** Events are dumped as a raw timestamped log.
   User/agent/tool messages are not grouped by task or styled as a
   conversation.
5. **No streaming message rendering.** `message.updated` events appear as raw
   log lines rather than in-place agent message updates.
6. **No agent status/harness detail in sidebar.** Agents list shows only name +
   harness; no running/stopped state or active task.
7. **Scrolling limited to task list.** Conversation/event log has no viewport.
8. **Monolithic file.** One 614-line file mixing model, view, styles, and
   input handling — hard to extend safely.

---

## 2. Missing Core APIs / Event Information

**No new core APIs are strictly required.** The existing surface is sufficient:

| Need | Existing API | Status |
|------|-------------|--------|
| Submit task async | `app.Submit(ctx, agent, text)` | ✓ |
| Run task inline | `app.Run(ctx, agent, text)` | ✓ |
| Task history | `store.ListAllTasks(ctx)` | ✓ |
| Individual task | `store.GetTask(ctx, id)` | ✓ |
| Agent instance/status | `store.GetAgentInstance(ctx, id)` | ✓ |
| Live events | `app.Bus.Subscribe(n)` | ✓ |
| Event types | `TaskQueued/Delegated/Assigned/Completed/Failed`, `MessageStarted/Updated/Completed`, `ToolStarted/Completed`, `AgentStarted/Stopped/Error` | ✓ |

**What the TUI must build itself:**
- **Conversation reconstruction** from the event stream: group events by
  `TaskID`, order by `At`, emit user messages (`message.started`/`description`),
  agent streaming messages (`message.updated`), final agent text
  (`message.completed`), tool activity (`tool.started`/`tool.completed`), and
  errors (`agent.error`/`task.failed`).
- **In-memory message buffer per task.** There is no persistent message store;
  conversations survive only for the current session. This is acceptable for
  Phase 1 — task results and state persist in SQLite; messages are rebuilt from
  live events.

No changes to `internal/app`, `internal/store`, `internal/core`, or
`internal/event` are needed for this redesign.

---

## 3. Proposed Screen Layout

### Full screen (>= 60 columns, >= 20 rows)

```
┌ OpenTeam ──────────────────────────────────────────────────────────────┐
│  ready  ● 2 agents  ● 5 tasks  ● 12 events                           │
├──────────┬────────────────────────────────────────────────────────────┤
│          │  Conversation — task_xxx (assistant · linejson)           │
│  Agents  │  ┌ user ┐   How do I refactor this function?               │
│  ● assistant│  ┌ agent┐   Let me look at that…                        │
│    reviewer │  ┌ tool ┘   grep: searching src/…                       │
│             │  ┌ agent┐   Done. See result below.                     │
│             │                                                          │
│  Tasks    │                                                          │
│  [ok]  how do I refactor│                                             │
│  [>>]  review this code │                                             │
│  [..]  check details    │                                             │
├──────────┴────────────────────────────────────────────────────────────┤
│ [assistant] ▶ Type your message… (Enter send · C-Enter newline)      │
│  Tab: focus panels  ↑↓: navigate  Enter: open  Esc: help  q: quit    │
└──────────────────────────────────────────────────────────────────────┘
```

**Regions:**
1. **Header** — app name, status, counters (agents/tasks/events).
2. **Left sidebar** (~30% width):
   - **Agents panel:** list of configured agents with a filled dot for the
     selected/default agent, harness name, and status (running/stopped).
   - **Tasks panel:** recent tasks with state indicators (`[ok]`, `[>>]`,
     `[!!]`, `[..]`) and truncated description.
3. **Main conversation panel** (~70% width): scrollable message history for
   the selected task, with user/agent/tool message styling and in-place
   streaming updates.
4. **Input strip** (bottom): multiline text area showing the selected
   destination agent, plus key hints.

### Small screen (< 60 columns or < 20 rows)
Stacked fallback: conversation takes full width above the input strip; the
sidebar is reachable via focus cycling but not simultaneously visible. The
minimum-size message ("Terminal too small…") is removed in favor of a usable
stacked view.

---

## 4. Interaction Model

### Focus states
`input` (default) → `agents` → `tasks` → `conversation` → back to `input`.
A `help` overlay can be opened from any state.

### Key bindings

| Key | input focus | agents focus | tasks focus | conversation focus | help open |
|-----|-------------|--------------|-------------|---------------------|-----------|
| `Tab` | → agents | → tasks | → conversation | → input | — |
| `Shift+Tab` | → conversation | → input | → agents | → tasks | — |
| `Esc` | clear input | → input | → input | → input | close help |
| `↑`/`↓` | scroll conversation | select agent | select task | scroll conversation | — |
| `PgUp`/`PgDn` | — | — | — | scroll page | — |
| `Enter` | submit message | set default agent | open task conversation | — | — |
| `Ctrl+Enter` | insert newline | — | — | — | — |
| `Ctrl+U` | clear input | — | — | — | — |
| `Ctrl+R` | refresh | refresh | refresh | refresh | — |
| `q` / `Ctrl+C` | quit | quit | quit | quit | — |
| `?` | toggle help | toggle help | toggle help | toggle help | toggle help |

### Input (multiline text area)
- `Enter` — submit the composed message to the selected agent.
- `Ctrl+Enter` / `Ctrl+J` — insert a line break without submitting.
- `↑`/`↓`/`←`/`→` — cursor movement within the buffer.
- `Backspace`/`Delete` — deletion at cursor.
- Paste — multiline paste preserved (newlines not collapsed).
- The strip shows `[agent] ▶` so the destination is always visible.

### Conversation
- Selecting a task in the tasks panel opens its conversation in the main
  panel; the header shows `Conversation — <task> (<agent> · <harness>)`.
- Streaming agent text updates the last agent message in place.
- Tool calls/results appear as indented tool blocks between messages.
- Errors and failed tasks are shown as highlighted error blocks.
- `↑`/`↓`/`PgUp`/`PgDn` scroll the viewport when focus is in the conversation.

---

## 5. Architectural Changes

Split `internal/tui/tui.go` into focused components:

| File | Responsibility |
|------|----------------|
| `tui.go` | Model, `Init`/`Update`/`View`, focus state machine, command wiring |
| `style.go` | Shared lipgloss theme (colors, borders, padding) |
| `textarea.go` | Multiline text area component (buffer, cursor, wrap, paste) |
| `conversation.go` | Event→message reconstruction, per-task message buffer, scrolling viewport, message rendering |
| `sidebar.go` | Agents panel + tasks panel with state indicators |
| `help.go` | Keyboard help overlay |
| `tui_test.go` | Tests (navigation, resizing, streaming, scrolling, submission) |

**Guiding principles (preserved from current design):**
- TUI is harness-independent — uses only `app.App` public APIs and the event
  bus; no harness-specific UI logic.
- Blocking operations (submit, reload, shutdown) run as commands and return
  typed messages; Update never blocks.
- Existing Bubble Tea (`charm.land/bubbletea/v2`) and Lipgloss
  (`charm.land/lipgloss/v2`) dependencies only — no new dependencies
  (no `x/textarea` or `x/textinput` available in the module cache).
- Multiline text area built from scratch.

---

## 6. Implementation Plan (phases)

Each phase must pass `go test ./...`, `go test -race ./...`, `go vet ./...`,
and `git diff --check` before the next phase begins. Tests are added for
keyboard navigation, resizing, streaming, scrolling, and message submission.

### Phase 1 — Component scaffolding & multiline input
- Extract shared lipgloss styles into `style.go`.
- Create `textarea.go`: a multiline text area with buffer, cursor position,
  line wrapping, multiline paste, `Enter`/`Ctrl+Enter`/`Backspace`/`Delete`.
- Replace the single-line `m.input` string with the textarea component.
- Keep existing submit/clear/quit behavior working through the textarea.

### Phase 2 — Conversation view
- Create `conversation.go`:
  - Per-task message buffer reconstructed from bus events
  - Map `message.started`/`description` → user message; `message.updated` →
    streaming agent update; `message.completed` → final agent message;
    `tool.started`/`tool.completed` → tool blocks; `agent.error`/`task.failed`
    → error blocks.
  - Scrollable viewport with line offset.
  - Render user/agent/tool/error messages with distinct styles.
- Wire conversation into the main panel; selecting a task opens its
  conversation.

### Phase 3 — Sidebar panels & focus
- Create `sidebar.go`:
  - Agents panel: name, harness, status (running/stopped from
    `GetAgentInstance`), selected-agent marker.
  - Tasks panel: state indicators (`[ok]`, `[>>]`, `[!!]`, `[..]`) +
    description.
- Implement focus state machine (`input`/`agents`/`tasks`/`conversation`).
- `Tab`/`Shift+Tab` cycle focus; arrows are context-sensitive per panel;
  `Esc` returns focus to input; `Enter` selects/opens.

### Phase 4 — Help overlay, responsive layout & polish
- Create `help.go`: discoverable keyboard help overlay (toggle with `?`).
- Header shows status, agent/task/event counts, selected agent + harness.
- Small-screen stacked layout (< 60×20).
- Status bar in input strip shows selected destination agent.

### Phase 5 — Tests & final checks
- Tests: keyboard navigation (Tab/Shift+Tab/arrows/Enter/Esc), resizing
  (small/large terminals), streaming (message.updated updates in place),
  scrolling (conversation viewport), message submission (multiline, paste,
  clear).
- `go test ./...`, `go test -race ./...`, `go vet ./...`, `git diff --check`.
- Update `README.md` TUI section if behavior changes.

---

## 7. Conversation History Persistence — Proposed Approach

### Current behavior (implemented)

Conversations are reconstructed **only from live events** during the current
session. The `ConversationBuffer` holds messages in memory, keyed by
`TaskID`. When a task is opened, a system note `"task created: <description>"`
is shown — this is clearly distinguished from live user/agent messages, since
only the task description is persisted in SQLite, not individual messages.

On restart, the TUI reloads tasks from SQLite via `ListAllTasks`, but the
conversation buffer for each task starts empty (except for the system note).
This means:

- ✅ Task state, result, and timestamps are persisted across restarts.
- ❌ Individual conversation messages (user text, agent streaming text, tool
  calls/results, errors) are lost on restart.
- ✅ The TUI never pretends a persisted task description is a live user
  message; it is shown as a system note.

### Proposed persistence approach (not implemented)

To persist full conversation history across restarts, add a `messages` table
to SQLite:

```sql
CREATE TABLE IF NOT EXISTS messages (
    id           TEXT PRIMARY KEY,
    task_id      TEXT NOT NULL REFERENCES tasks(id),
    role         TEXT NOT NULL,        -- user, agent, tool, error, system
    text         TEXT NOT NULL,
    tool_name    TEXT,
    tool_input   TEXT,
    tool_output  TEXT,
    streaming    INTEGER NOT NULL DEFAULT 0,
    created_at   TIMESTAMP NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_messages_task_id ON messages(task_id);
CREATE INDEX IF NOT EXISTS idx_messages_created_at ON messages(created_at);
```

**Write path:** When the coordinator or an event handler observes a
conversation-relevant event (`message.started`, `message.updated`,
`message.completed`, `tool.started`, `tool.completed`, `agent.error`,
`task.failed`, `task.completed`), insert or update a row in `messages`.
Streaming updates (`message.updated`) update the existing row by `message_id`
rather than inserting a new row.

**Read path:** On TUI startup or task open, load messages for the task from
SQLite ordered by `created_at`, and seed the `ConversationBuffer` with them.
Live events continue to append/update the buffer in memory and are also
persisted to SQLite.

**Key design decision:** Store messages keyed by `message_id` (from
`MessagePayload.MessageID`), not by auto-increment row ID. This allows
streaming updates to overwrite the same row. The `message_id` is generated by
the coordinator when a task is submitted and is stable for the lifetime of
the task.

This approach does not require changes to the harness interface, coordinator,
or event types — only a new store table and write/read methods. It should be
presented for review before implementation.

## 8. Open questions

1. **Task creation from TUI:** The TUI submits to existing agents only; there
   is no UI for creating new agents or harnesses. This matches the current
   design and is intentional.
2. **Small-screen layout details:** The exact breakpoint and stacking order
   can be refined based on terminal testing.
