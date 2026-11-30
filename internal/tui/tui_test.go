package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/Patient1012/openteam/internal/app"
	"github.com/Patient1012/openteam/internal/config"
	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/event"
)

func newTestModel(t *testing.T) *Model {
	t.Helper()
	cfg := config.Default()
	cfg.DatabasePath = filepath.Join(t.TempDir(), "openteam.db")
	cfg.DefaultHarness = "mock"
	cfg.MaxConcurrent = 1
	cfg.Harnesses["mock"] = config.HarnessConfig{Type: "mock"}
	for _, name := range []string{"assistant", "reviewer"} {
		cfg.Agents[name] = core.AgentDefinition{
			Name:         name,
			Harness:      "mock",
			Instructions: "You are a helpful test agent.",
		}
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate config: %v", err)
	}
	a, err := app.New(cfg)
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	m, err := New(a)
	if err != nil {
		_ = a.Close()
		t.Fatalf("new model: %v", err)
	}
	t.Cleanup(func() {
		m.cancel()
		_ = a.Close()
	})
	m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	return m
}

func key(m *Model, k tea.KeyPressMsg) tea.Cmd {
	_, cmd := m.Update(k)
	return cmd
}

func apply(t *testing.T, m *Model, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}
	m.Update(cmd())
}

func TestViewShowsWorkspace(t *testing.T) {
	m := newTestModel(t)
	task := core.NewTask(core.NewID("agent"), "hello from the tui")
	_ = task.Assign()
	_ = task.Complete("echo: hello from the tui")
	m.mergeTasks([]core.Task{*task})
	e := event.New(event.MessageCompleted)
	e.TaskID = task.ID
	e.Payload = event.MessagePayload{Text: "echo: hello from the tui"}
	m.appendEvent(e)

	view := m.View()
	if !view.AltScreen {
		t.Fatal("expected the alternate screen to be enabled")
	}
	content := view.Content
	for _, want := range []string{
		"OpenTeam", "Agents", "assistant", "reviewer", "Tasks",
		"hello from the tui", "Activity", "message.completed", "submit",
	} {
		if !strings.Contains(content, want) {
			t.Errorf("view does not contain %q:\n%s", want, content)
		}
	}
}

func TestSubmitQueuesTaskAndClearsInput(t *testing.T) {
	m := newTestModel(t)
	for _, r := range "hello tui" {
		apply(t, m, key(m, tea.KeyPressMsg{Text: string(r), Code: r}))
	}
	if m.input.Text() != "hello tui" {
		t.Fatalf("input = %q", m.input.Text())
	}

	apply(t, m, key(m, tea.KeyPressMsg{Text: "\r", Code: tea.KeyEnter}))
	if m.input.Text() != "" {
		t.Fatalf("input was not cleared: %q", m.input.Text())
	}
	if len(m.tasks) != 1 || m.tasks[0].Description != "hello tui" {
		t.Fatalf("submitted task not shown: %+v", m.tasks)
	}
	if m.tasks[0].State != core.TaskPending {
		t.Fatalf("task state = %q, want pending", m.tasks[0].State)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		stored, err := m.app.Store.GetTask(ctx, m.tasks[0].ID)
		if err == nil && stored.State == core.TaskCompleted {
			if stored.Result != "echo: hello tui" {
				t.Fatalf("unexpected result %q", stored.Result)
			}
			break
		}
		deadline, ok := ctx.Deadline()
		if ok && time.Until(deadline) <= 0 {
			t.Fatalf("task did not complete: %+v err=%v", stored, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestNavigationAndPaste(t *testing.T) {
	m := newTestModel(t)
	m.mergeTasks([]core.Task{
		{ID: "task_a", Description: "older", CreatedAt: time.Now().Add(-time.Minute)},
		{ID: "task_b", Description: "newer", CreatedAt: time.Now()},
	})
	if m.tasks[0].ID != "task_b" {
		t.Fatalf("newest task first: %+v", m.tasks)
	}

	// Move focus to the tasks panel before navigating.
	m.focus = focusTasks
	apply(t, m, key(m, tea.KeyPressMsg{Code: tea.KeyDown}))
	if m.selectedTask != 1 {
		t.Fatalf("selected task = %d, want 1", m.selectedTask)
	}
	// Focus agents panel, move selection to reviewer.
	m.focus = focusAgents
	apply(t, m, key(m, tea.KeyPressMsg{Code: tea.KeyDown}))
	if m.agents[m.selectedAgent] != "reviewer" {
		t.Fatalf("selected agent = %q", m.agents[m.selectedAgent])
	}
	// Return focus to input for paste/backspace tests.
	m.focus = focusInput

	m.Update(tea.PasteMsg{Content: "pasted\nmessage"})
	if m.input.Text() != "pasted\nmessage" {
		t.Fatalf("paste = %q", m.input.Text())
	}
	apply(t, m, key(m, tea.KeyPressMsg{Code: tea.KeyBackspace}))
	if m.input.Text() != "pasted\nmessag" {
		t.Fatalf("backspace = %q", m.input.Text())
	}
}

func TestQuitShutsDownWorkerPool(t *testing.T) {
	m := newTestModel(t)
	shutdownCmd := key(m, tea.KeyPressMsg{Text: "q", Code: 'q'})
	if shutdownCmd == nil {
		t.Fatal("q did not return a shutdown command")
	}
	apply(t, m, shutdownCmd)
	if !m.quitting {
		t.Fatal("model did not enter quitting state")
	}
	if _, err := m.app.Submit(context.Background(), "assistant", "after quit"); err == nil {
		t.Fatal("submissions still accepted after shutdown")
	}
}

func TestFocusCycling(t *testing.T) {
	m := newTestModel(t)
	if m.focus != focusInput {
		t.Fatalf("initial focus = %v, want input", m.focus)
	}

	// Tab cycles: input -> agents -> tasks -> conversation -> input
	apply(t, m, key(m, tea.KeyPressMsg{Code: tea.KeyTab}))
	if m.focus != focusAgents {
		t.Fatalf("after tab: focus = %v, want agents", m.focus)
	}
	apply(t, m, key(m, tea.KeyPressMsg{Code: tea.KeyTab}))
	if m.focus != focusTasks {
		t.Fatalf("after tab: focus = %v, want tasks", m.focus)
	}
	apply(t, m, key(m, tea.KeyPressMsg{Code: tea.KeyTab}))
	if m.focus != focusConversation {
		t.Fatalf("after tab: focus = %v, want conversation", m.focus)
	}
	apply(t, m, key(m, tea.KeyPressMsg{Code: tea.KeyTab}))
	if m.focus != focusInput {
		t.Fatalf("after tab: focus = %v, want input", m.focus)
	}

	// Shift+Tab cycles backward: input -> conversation -> tasks -> agents -> input
	apply(t, m, key(m, tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}))
	if m.focus != focusConversation {
		t.Fatalf("after shift+tab: focus = %v, want conversation", m.focus)
	}
	apply(t, m, key(m, tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}))
	if m.focus != focusTasks {
		t.Fatalf("after shift+tab: focus = %v, want tasks", m.focus)
	}
}

func TestAgentSelection(t *testing.T) {
	m := newTestModel(t)
	m.focus = focusAgents

	if m.agents[m.selectedAgent] != "assistant" {
		t.Fatalf("initial agent = %q, want assistant", m.agents[m.selectedAgent])
	}

	apply(t, m, key(m, tea.KeyPressMsg{Code: tea.KeyDown}))
	if m.agents[m.selectedAgent] != "reviewer" {
		t.Fatalf("after down: agent = %q, want reviewer", m.agents[m.selectedAgent])
	}

	apply(t, m, key(m, tea.KeyPressMsg{Code: tea.KeyUp}))
	if m.agents[m.selectedAgent] != "assistant" {
		t.Fatalf("after up: agent = %q, want assistant", m.agents[m.selectedAgent])
	}

	// Enter selects agent and returns focus to input
	apply(t, m, key(m, tea.KeyPressMsg{Code: tea.KeyEnter}))
	if m.focus != focusInput {
		t.Fatalf("after enter: focus = %v, want input", m.focus)
	}
}

func TestTaskConversationOpening(t *testing.T) {
	m := newTestModel(t)
	task := core.NewTask(core.NewID("agent"), "hello conversation")
	_ = task.Assign()
	m.mergeTasks([]core.Task{*task})

	m.focus = focusTasks
	apply(t, m, key(m, tea.KeyPressMsg{Code: tea.KeyEnter}))
	if m.focus != focusConversation {
		t.Fatalf("after enter on task: focus = %v, want conversation", m.focus)
	}
	if m.convID != task.ID {
		t.Fatalf("convID = %v, want %v", m.convID, task.ID)
	}

	// Esc returns focus to input
	apply(t, m, key(m, tea.KeyPressMsg{Code: tea.KeyEscape}))
	if m.focus != focusInput {
		t.Fatalf("after esc: focus = %v, want input", m.focus)
	}
}

func TestConversationScrolling(t *testing.T) {
	m := newTestModel(t)
	task := core.NewTask(core.NewID("agent"), "first message")
	_ = task.Assign()
	m.mergeTasks([]core.Task{*task})
	m.openTaskConversation(task.ID)

	buf := m.conversations[task.ID]
	if buf == nil {
		t.Fatal("conversation buffer not created")
	}

	// Add several messages to test scrolling
	for i := 0; i < 5; i++ {
		e := event.New(event.MessageUpdated)
		e.TaskID = task.ID
		e.Payload = event.MessagePayload{Text: fmt.Sprintf("streaming %d", i)}
		m.appendEvent(e)
		if b, ok := m.conversations[task.ID]; ok {
			buf = b
		}
	}

	// Scroll up
	buf.scroll(5)
	if buf.offset != 5 {
		t.Fatalf("scroll offset = %d, want 5", buf.offset)
	}

	// Scroll to bottom
	buf.scrollToBottom()
	if buf.offset != 0 {
		t.Fatalf("scroll to bottom: offset = %d, want 0", buf.offset)
	}
}

func TestStreamingMessageUpdate(t *testing.T) {
	m := newTestModel(t)
	task := core.NewTask(core.NewID("agent"), "hello stream")
	_ = task.Assign()
	m.mergeTasks([]core.Task{*task})
	m.openTaskConversation(task.ID)

	// First streaming update creates a new agent message
	e1 := event.New(event.MessageUpdated)
	e1.TaskID = task.ID
	e1.Payload = event.MessagePayload{Text: "hello"}
	m.Update(eventMsg{e: e1})

	buf := m.conversations[task.ID]
	last := buf.lastMessage()
	if last == nil || last.Role != RoleAgent || last.Text != "hello" || !last.Streaming {
		t.Fatalf("expected streaming agent message, got %+v", last)
	}

	// Second streaming update modifies in place
	e2 := event.New(event.MessageUpdated)
	e2.TaskID = task.ID
	e2.Payload = event.MessagePayload{Text: "hello world"}
	m.Update(eventMsg{e: e2})

	buf = m.conversations[task.ID]
	last = buf.lastMessage()
	if last == nil || last.Text != "hello world" || !last.Streaming {
		t.Fatalf("expected updated streaming message, got %+v", last)
	}

	// Completed finalizes the message
	e3 := event.New(event.MessageCompleted)
	e3.TaskID = task.ID
	e3.Payload = event.MessagePayload{Text: "hello world"}
	m.Update(eventMsg{e: e3})

	buf = m.conversations[task.ID]
	last = buf.lastMessage()
	if last == nil || last.Text != "hello world" || last.Streaming {
		t.Fatalf("expected finalized agent message, got %+v", last)
	}
}

func TestSmallTerminalView(t *testing.T) {
	m := newTestModel(t)
	m.Update(tea.WindowSizeMsg{Width: 40, Height: 10})
	view := m.View()
	if !view.AltScreen {
		t.Fatal("expected alternate screen")
	}
	content := view.Content
	// Small terminal should show the compact message, not full layout
	if !strings.Contains(content, "OpenTeam needs a larger terminal") {
		t.Fatalf("small terminal should show compact view, got:\n%s", content)
	}
}

func TestHelpOverlay(t *testing.T) {
	m := newTestModel(t)
	if m.help.visible {
		t.Fatal("help should start hidden")
	}

	// Press ? to show help
	m.Update(tea.KeyPressMsg{Text: "?", Code: '?'})
	if !m.help.visible {
		t.Fatal("help should be visible after ?")
	}

	// Press ? again to hide
	m.Update(tea.KeyPressMsg{Text: "?", Code: '?'})
	if m.help.visible {
		t.Fatal("help should be hidden after second ?")
	}

	// Press Esc to hide
	m.Update(tea.KeyPressMsg{Text: "?", Code: '?'})
	if !m.help.visible {
		t.Fatal("help should be visible after ?")
	}
	m.Update(tea.KeyPressMsg{Code: tea.KeyEscape})
	if m.help.visible {
		t.Fatal("help should be hidden after Esc")
	}
}
