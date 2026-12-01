package app_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Patient1012/openteam/internal/app"
	"github.com/Patient1012/openteam/internal/config"
	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/event"
	"github.com/Patient1012/openteam/internal/harness"
)

// TestClaudeExtensionLoad verifies that the Claude extension loads and
// registers its harness factory.
func TestClaudeExtensionLoad(t *testing.T) {
	workspace := t.TempDir()
	cfg := config.Default()
	cfg.DatabasePath = filepath.Join(t.TempDir(), "openteam.db")
	cfg.DefaultHarness = "claude"
	extCfg, mockPath := luaClaudeExtension(t, workspace, "success")
	cfg.Extensions = []config.ExtensionConfig{extCfg}
	cfg.Harnesses["claude"] = config.HarnessConfig{
		Type:    "claude",
		Command: mockPath,
		Env:     []string{"MOCK_CLAUDE_MODE=success"},
		Dir:     workspace,
		Options: map[string]string{},
	}
	cfg.Agents["assistant"] = core.AgentDefinition{
		Name:         "assistant",
		Harness:      "claude",
		Instructions: "You are a helpful test agent.",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate test config: %v", err)
	}

	a, err := app.New(cfg)
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	task, err := a.Run(ctx, "assistant", "hello claude")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if task.State != core.TaskCompleted {
		t.Fatalf("expected completed task, got %+v", task)
	}
	expected := "echo: You are a helpful test agent.\n\nhello claude"
	if task.Result != expected {
		t.Fatalf("unexpected result: %q, want %q", task.Result, expected)
	}
}

// TestClaudeSuccess verifies a successful Claude conversation end-to-end.
func TestClaudeSuccess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := app.New(claudeTestConfig(t, nil, "success"))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	sub := a.Bus.Subscribe(64)
	defer sub.Cancel()

	task, err := a.Run(ctx, "assistant", "hello claude")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if task.State != core.TaskCompleted {
		t.Fatalf("expected completed task, got %+v", task)
	}
	expected := "echo: You are a helpful test agent.\n\nhello claude"
	if task.Result != expected {
		t.Fatalf("unexpected result: %q, want %q", task.Result, expected)
	}

	// Verify expected events were published.
	counts := make(map[event.Type]int)
drain:
	for {
		select {
		case e := <-sub.C():
			counts[e.Type]++
		default:
			break drain
		}
	}
	for _, typ := range []event.Type{
		event.TaskAssigned, event.AgentStarted, event.MessageStarted,
		event.MessageUpdated, event.MessageCompleted, event.TaskCompleted,
		event.AgentStopped,
	} {
		if counts[typ] == 0 {
			t.Errorf("missing event %q (counts: %v)", typ, counts)
		}
	}
	if counts[event.AgentError] > 0 {
		t.Errorf("unexpected agent errors: %d", counts[event.AgentError])
	}
}

// TestClaudeStreaming verifies that streaming response chunks are delivered.
func TestClaudeStreaming(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := app.New(claudeTestConfig(t, nil, "streaming"))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	sub := a.Bus.Subscribe(64)
	defer sub.Cancel()

	task, err := a.Run(ctx, "assistant", "stream this")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if task.State != core.TaskCompleted {
		t.Fatalf("expected completed task, got %+v", task)
	}
	if task.Result != "Streaming response parts" {
		t.Fatalf("unexpected result: %q", task.Result)
	}

	// Verify at least one message.updated event was published (streaming).
	var updatedCount int
drain:
	for {
		select {
		case e := <-sub.C():
			if e.Type == event.MessageUpdated {
				updatedCount++
			}
		default:
			break drain
		}
	}
	if updatedCount < 1 {
		t.Fatalf("expected at least 1 message.updated event, got %d", updatedCount)
	}
}

// TestClaudeAuthError verifies that an unauthenticated Claude installation
// produces a clear error.
func TestClaudeAuthError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := app.New(claudeTestConfig(t, nil, "auth-error"))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	sub := a.Bus.Subscribe(64)
	defer sub.Cancel()

	task, err := a.Run(ctx, "assistant", "hello")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if task.State != core.TaskFailed {
		t.Fatalf("expected failed task, got %+v", task)
	}
	if task.Error == "" {
		t.Fatal("expected non-empty error on failed task")
	}

	// Verify an agent.error event was published.
	var errorCount int
drain:
	for {
		select {
		case e := <-sub.C():
			if e.Type == event.AgentError {
				errorCount++
			}
		default:
			break drain
		}
	}
	if errorCount == 0 {
		t.Fatal("expected at least 1 agent.error event")
	}
}

// TestClaudeNoAuth verifies that a missing API key source produces an error.
func TestClaudeNoAuth(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := app.New(claudeTestConfig(t, nil, "no-auth"))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	task, err := a.Run(ctx, "assistant", "hello")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if task.State != core.TaskFailed {
		t.Fatalf("expected failed task, got %+v", task)
	}
}

// TestClaudeModelOption verifies that the model option is accepted.
func TestClaudeModelOption(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cfg := claudeTestConfig(t, map[string]string{"model": "claude-opus-5-5"}, "success")
	a, err := app.New(cfg)
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	task, err := a.Run(ctx, "assistant", "hello")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if task.State != core.TaskCompleted {
		t.Fatalf("expected completed task, got %+v", task)
	}
}

// TestCodexExtensionLoad verifies that the Codex extension loads and
// registers its harness factory.
func TestCodexExtensionLoad(t *testing.T) {
	workspace := t.TempDir()
	cfg := config.Default()
	cfg.DatabasePath = filepath.Join(t.TempDir(), "openteam.db")
	cfg.DefaultHarness = "codex"
	extCfg, mockPath := luaCodexExtension(t, workspace, "success")
	cfg.Extensions = []config.ExtensionConfig{extCfg}
	cfg.Harnesses["codex"] = config.HarnessConfig{
		Type:    "codex",
		Command: mockPath,
		Env:     []string{"MOCK_CODEX_MODE=success"},
		Dir:     workspace,
		Options: map[string]string{},
	}
	cfg.Agents["assistant"] = core.AgentDefinition{
		Name:         "assistant",
		Harness:      "codex",
		Instructions: "You are a helpful test agent.",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate test config: %v", err)
	}

	a, err := app.New(cfg)
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	task, err := a.Run(ctx, "assistant", "hello codex")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if task.State != core.TaskCompleted {
		t.Fatalf("expected completed task, got %+v", task)
	}
	expected := "echo: You are a helpful test agent.\n\nhello codex"
	if task.Result != expected {
		t.Fatalf("unexpected result: %q, want %q", task.Result, expected)
	}
}

// TestCodexSuccess verifies a successful Codex conversation end-to-end.
func TestCodexSuccess(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := app.New(codexTestConfig(t, nil, "success"))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	sub := a.Bus.Subscribe(64)
	defer sub.Cancel()

	task, err := a.Run(ctx, "assistant", "hello codex")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if task.State != core.TaskCompleted {
		t.Fatalf("expected completed task, got %+v", task)
	}
	expected := "echo: You are a helpful test agent.\n\nhello codex"
	if task.Result != expected {
		t.Fatalf("unexpected result: %q, want %q", task.Result, expected)
	}

	counts := make(map[event.Type]int)
drain:
	for {
		select {
		case e := <-sub.C():
			counts[e.Type]++
		default:
			break drain
		}
	}
	for _, typ := range []event.Type{
		event.TaskAssigned, event.AgentStarted, event.MessageStarted,
		event.MessageUpdated, event.MessageCompleted, event.TaskCompleted,
		event.AgentStopped,
	} {
		if counts[typ] == 0 {
			t.Errorf("missing event %q (counts: %v)", typ, counts)
		}
	}
}

// TestCodexStreaming verifies that streaming response chunks are delivered.
func TestCodexStreaming(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := app.New(codexTestConfig(t, nil, "streaming"))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	sub := a.Bus.Subscribe(64)
	defer sub.Cancel()

	task, err := a.Run(ctx, "assistant", "stream this")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if task.State != core.TaskCompleted {
		t.Fatalf("expected completed task, got %+v", task)
	}
	if task.Result != "Streaming response parts" {
		t.Fatalf("unexpected result: %q", task.Result)
	}

	var updatedCount int
drain:
	for {
		select {
		case e := <-sub.C():
			if e.Type == event.MessageUpdated {
				updatedCount++
			}
		default:
			break drain
		}
	}
	if updatedCount < 1 {
		t.Fatalf("expected at least 1 message.updated event, got %d", updatedCount)
	}
}

// TestCodexAuthError verifies that an unauthenticated Codex installation
// produces a clear error.
func TestCodexAuthError(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := app.New(codexTestConfig(t, nil, "auth-error"))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	sub := a.Bus.Subscribe(64)
	defer sub.Cancel()

	task, err := a.Run(ctx, "assistant", "hello")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if task.State != core.TaskFailed {
		t.Fatalf("expected failed task, got %+v", task)
	}
	if task.Error == "" {
		t.Fatal("expected non-empty error on failed task")
	}

	var errorCount int
drain:
	for {
		select {
		case e := <-sub.C():
			if e.Type == event.AgentError {
				errorCount++
			}
		default:
			break drain
		}
	}
	if errorCount == 0 {
		t.Fatal("expected at least 1 agent.error event")
	}
}

// TestCodexModelOption verifies that the model option is accepted.
func TestCodexModelOption(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cfg := codexTestConfig(t, map[string]string{"model": "o3"}, "success")
	a, err := app.New(cfg)
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	task, err := a.Run(ctx, "assistant", "hello")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if task.State != core.TaskCompleted {
		t.Fatalf("expected completed task, got %+v", task)
	}
}

// TestClaudeAndCodexMultipleConversations verifies that Claude and Codex
// can each have independent conversations.
func TestClaudeAndCodexMultipleConversations(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	// Claude conversation.
	claudeCfg := claudeTestConfig(t, nil, "success")
	claudeA, err := app.New(claudeCfg)
	if err != nil {
		t.Fatalf("new claude app: %v", err)
	}
	defer func() { _ = claudeA.Close() }()

	claudeTask, err := claudeA.Run(ctx, "assistant", "claude message")
	if err != nil {
		t.Fatalf("claude run: %v", err)
	}
	expected := "echo: You are a helpful test agent.\n\nclaude message"
	if claudeTask.Result != expected {
		t.Fatalf("claude unexpected result: %q, want %q", claudeTask.Result, expected)
	}

	// Codex conversation.
	codexCfg := codexTestConfig(t, nil, "success")
	codexA, err := app.New(codexCfg)
	if err != nil {
		t.Fatalf("new codex app: %v", err)
	}
	defer func() { _ = codexA.Close() }()

	codexTask, err := codexA.Run(ctx, "assistant", "codex message")
	if err != nil {
		t.Fatalf("codex run: %v", err)
	}
	expected = "echo: You are a helpful test agent.\n\ncodex message"
	if codexTask.Result != expected {
		t.Fatalf("codex unexpected result: %q, want %q", codexTask.Result, expected)
	}

	// Results should be independent.
	if claudeTask.ID == codexTask.ID {
		t.Fatal("expected different task IDs for different harnesses")
	}
}

// TestClaudeCancellation verifies that cancelling a Claude task fails it.
func TestClaudeCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, err := app.New(claudeTestConfig(t, nil, "slow"))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	done := make(chan *core.Task, 1)
	go func() {
		task, _ := a.Run(ctx, "assistant", "hello")
		done <- task
	}()
	time.Sleep(100 * time.Millisecond)
	cancel()

	select {
	case task := <-done:
		if task != nil && task.State != core.TaskFailed {
			t.Fatalf("cancelled task did not fail: %+v", task)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("Run did not return after cancellation")
	}
}

// TestCodexSandboxOption verifies that the sandbox option is accepted.
func TestCodexSandboxOption(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cfg := codexTestConfig(t, map[string]string{"sandbox": "read-only"}, "success")
	a, err := app.New(cfg)
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	task, err := a.Run(ctx, "assistant", "hello")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if task.State != core.TaskCompleted {
		t.Fatalf("expected completed task, got %+v", task)
	}
}

// Verify that task results are persisted in SQLite.
func TestClaudeTaskPersisted(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := app.New(claudeTestConfig(t, nil, "success"))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	task, err := a.Run(ctx, "assistant", "persist me")
	if err != nil {
		t.Fatalf("run: %v", err)
	}

	stored, err := a.Store.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("get task: %v", err)
	}
	if stored.State != core.TaskCompleted {
		t.Fatalf("stored task state = %q, want completed", stored.State)
	}
	expected := "echo: You are a helpful test agent.\n\npersist me"
	if stored.Result != expected {
		t.Fatalf("stored task result = %q, want %q", stored.Result, expected)
	}

	// Verify the instance is stopped after completion.
	inst, err := a.Store.GetAgentInstance(ctx, task.AgentID)
	if err != nil {
		t.Fatalf("get instance: %v", err)
	}
	if inst.State != core.AgentStopped {
		t.Fatalf("instance state = %q, want stopped", inst.State)
	}
	if inst.StoppedAt == nil {
		t.Fatal("instance stopped_at should not be nil")
	}
}

// Ensure the error message from the mock contains the auth error.
func TestClaudeErrorContainsAuthMessage(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := app.New(claudeTestConfig(t, nil, "auth-error"))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	task, err := a.Run(ctx, "assistant", "hello")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if task.State != core.TaskFailed {
		t.Fatalf("expected failed task, got %+v", task)
	}
	if !strings.Contains(task.Error, "authenticated") {
		t.Fatalf("error should mention authentication, got %q", task.Error)
	}
}

// TestPiSessionManagement verifies that the Pi harness implements
// SessionManager with list_sessions, resume_session, and delete_session.
func TestPiSessionManagement(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := app.New(piTestConfig(t, nil))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	// Get the harness from the registry and call Start to create a session.
	entry := a.Config.Harnesses["pi"]
	h, err := a.Coordinator.Registry().Create(entry.Type, entry.Spec())
	if err != nil {
		t.Fatalf("create harness: %v", err)
	}
	sm, ok := h.(harness.SessionManager)
	if !ok {
		t.Fatal("pi harness does not implement SessionManager")
	}

	ref, err := h.Start(ctx, harness.StartRequest{
		AgentID:      core.ID("test-agent"),
		SessionID:    core.ID("test-session"),
		TaskID:       core.ID("test-task"),
		Instructions: "test",
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}

	// List sessions should return the session we just created.
	refs, err := sm.ListSessions(ctx)
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	if len(refs) == 0 {
		t.Fatal("expected at least one session")
	}
	found := false
	for _, r := range refs {
		if r.ID == ref.ID {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("created session %q not found in list: %+v", ref.ID, refs)
	}

	// Resume the session.
	err = sm.ResumeSession(ctx, ref)
	if err != nil {
		t.Fatalf("resume session: %v", err)
	}

	// Delete the session.
	err = sm.DeleteSession(ctx, ref)
	if err != nil {
		t.Fatalf("delete session: %v", err)
	}

	_ = h.Close()
}


