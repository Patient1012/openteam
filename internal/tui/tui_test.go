package tui

import (
	"context"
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
		"hello from the tui", "Events", "message.completed", "enter submit",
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

	apply(t, m, key(m, tea.KeyPressMsg{Code: tea.KeyDown}))
	if m.selectedTask != 1 {
		t.Fatalf("selected task = %d, want 1", m.selectedTask)
	}
	apply(t, m, key(m, tea.KeyPressMsg{Code: tea.KeyTab}))
	if m.agents[m.selectedAgent] != "reviewer" {
		t.Fatalf("selected agent = %q", m.agents[m.selectedAgent])
	}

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
