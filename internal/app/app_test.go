package app_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Patient1012/openteam/internal/app"
	"github.com/Patient1012/openteam/internal/config"
	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/event"
	"github.com/Patient1012/openteam/internal/harness/acphost"
	"github.com/Patient1012/openteam/internal/harness/mockhost"
	"github.com/Patient1012/openteam/internal/harness/pihost"
	"github.com/Patient1012/openteam/internal/store"
)

func mockhostMain() { mockhost.Main() }

func TestMain(m *testing.M) {
	switch os.Getenv("OPENTEAM_APP_HELPER") {
	case "1":
		mockhostMain()
		return
	case "acp":
		acphost.Main()
		return
	case "pi":
		pihost.Main()
		return
	}
	os.Exit(m.Run())
}

// luaIntegrationExtension copies a shipped Lua integration into a temp dir
// and grants it the test helper command and workspace path from the manifest.
// The manifest is rewritten because tests launch this binary as the harness.
func luaIntegrationExtension(t *testing.T, name, module, workspace string) config.ExtensionConfig {
	t.Helper()
	source := filepath.Join("..", "..", "extensions", name)
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s extension: %v", name, err)
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		t.Fatalf("read %s extension: %v", name, err)
	}
	for _, entry := range entries {
		if entry.IsDir() || entry.Name() == "manifest.lua" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(source, entry.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		if err := os.WriteFile(filepath.Join(dir, entry.Name()), data, 0o600); err != nil {
			t.Fatalf("write %s: %v", entry.Name(), err)
		}
	}
	manifest := fmt.Sprintf(`
extension {
    name = %q,
    permissions = {
        modules = {%q},
        commands = {%q},
        paths = {%q},
        events = {"agent.*", "message.*", "tool.*"},
    },
}
`, name, module, os.Args[0], workspace)
	if err := os.WriteFile(filepath.Join(dir, "manifest.lua"), []byte(manifest), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	return config.ExtensionConfig{Name: name, Path: dir}
}

func luaOpenCodeExtension(t *testing.T, workspace string) config.ExtensionConfig {
	return luaIntegrationExtension(t, "opencode", "acp", workspace)
}

func luaPiExtension(t *testing.T, workspace string) config.ExtensionConfig {
	return luaIntegrationExtension(t, "pi", "pi", workspace)
}

// luaMockExtension copies a shipped Lua integration that uses a separate mock
// CLI script into a temp dir, grants the mock script as a permitted command,
// and sets the mock mode via an environment variable. It returns the extension
// config and the absolute path to the mock script (suitable for HarnessConfig.Command).
func luaMockExtension(t *testing.T, name, module, mockScript, mode, workspace string) (config.ExtensionConfig, string) {
	t.Helper()
	source := filepath.Join("..", "..", "extensions", name)
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s extension: %v", name, err)
	}
	entries, err := os.ReadDir(source)
	if err != nil {
		t.Fatalf("read %s extension: %v", name, err)
	}
	for _, entry := range entries {
		if entry.IsDir() || entry.Name() == "manifest.lua" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(source, entry.Name()))
		if err != nil {
			t.Fatalf("read %s: %v", entry.Name(), err)
		}
		if err := os.WriteFile(filepath.Join(dir, entry.Name()), data, 0o600); err != nil {
			t.Fatalf("write %s: %v", entry.Name(), err)
		}
	}
	// Make the mock script executable.
	mockPath := filepath.Join(dir, mockScript)
	if err := os.Chmod(mockPath, 0o755); err != nil {
		t.Fatalf("chmod mock script: %v", err)
	}
	manifest := fmt.Sprintf(`
extension {
    name = %q,
    permissions = {
        modules = {%q},
        commands = {%q},
        paths = {%q},
        events = {"agent.*", "message.*", "tool.*"},
    },
}
`, name, module, mockPath, workspace)
	if err := os.WriteFile(filepath.Join(dir, "manifest.lua"), []byte(manifest), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	return config.ExtensionConfig{Name: name, Path: dir}, mockPath
}

func luaClaudeExtension(t *testing.T, workspace string, mode string) (config.ExtensionConfig, string) {
	return luaMockExtension(t, "claude", "claude", "mock-claude.sh", mode, workspace)
}

func luaCodexExtension(t *testing.T, workspace string, mode string) (config.ExtensionConfig, string) {
	return luaMockExtension(t, "codex", "codex", "mock-codex.sh", mode, workspace)
}

// claudeTestConfig builds a config whose Claude harness is the shipped Lua
// extension and whose mock Claude CLI is a shell script.
func claudeTestConfig(t *testing.T, options map[string]string, mode string, env ...string) *config.Config {
	t.Helper()
	workspace := t.TempDir()
	cfg := config.Default()
	cfg.DatabasePath = filepath.Join(t.TempDir(), "openteam.db")
	cfg.DefaultHarness = "claude"
	extCfg, mockPath := luaClaudeExtension(t, workspace, mode)
	cfg.Extensions = []config.ExtensionConfig{extCfg}
	extEnv := append([]string{"MOCK_CLAUDE_MODE=" + mode}, env...)
	cfg.Harnesses["claude"] = config.HarnessConfig{
		Type:    "claude",
		Command: mockPath,
		Env:     extEnv,
		Dir:     workspace,
		Options: options,
	}
	cfg.Agents["assistant"] = core.AgentDefinition{
		Name:         "assistant",
		Harness:      "claude",
		Instructions: "You are a helpful test agent.",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate test config: %v", err)
	}
	return cfg
}

// codexTestConfig builds a config whose Codex harness is the shipped Lua
// extension and whose mock Codex CLI is a shell script.
func codexTestConfig(t *testing.T, options map[string]string, mode string, env ...string) *config.Config {
	t.Helper()
	workspace := t.TempDir()
	cfg := config.Default()
	cfg.DatabasePath = filepath.Join(t.TempDir(), "openteam.db")
	cfg.DefaultHarness = "codex"
	extCfg, mockPath := luaCodexExtension(t, workspace, mode)
	cfg.Extensions = []config.ExtensionConfig{extCfg}
	extEnv := append([]string{"MOCK_CODEX_MODE=" + mode}, env...)
	cfg.Harnesses["codex"] = config.HarnessConfig{
		Type:    "codex",
		Command: mockPath,
		Env:     extEnv,
		Dir:     workspace,
		Options: options,
	}
	cfg.Agents["assistant"] = core.AgentDefinition{
		Name:         "assistant",
		Harness:      "codex",
		Instructions: "You are a helpful test agent.",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate test config: %v", err)
	}
	return cfg
}

// openCodeTestConfig builds a config whose OpenCode harness is the shipped Lua
// extension and whose mock ACP host is this test binary.
func openCodeTestConfig(t *testing.T, options map[string]string, env ...string) *config.Config {
	t.Helper()
	workspace := t.TempDir()
	cfg := config.Default()
	cfg.DatabasePath = filepath.Join(t.TempDir(), "openteam.db")
	cfg.DefaultHarness = "opencode"
	cfg.Extensions = []config.ExtensionConfig{luaOpenCodeExtension(t, workspace)}
	cfg.Harnesses["opencode"] = config.HarnessConfig{
		Type:    "opencode",
		Command: os.Args[0],
		Env:     append([]string{"OPENTEAM_APP_HELPER=acp"}, env...),
		Dir:     workspace,
		Options: options,
	}
	cfg.Agents["assistant"] = core.AgentDefinition{
		Name:         "assistant",
		Harness:      "opencode",
		Instructions: "You are a helpful test agent.",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate test config: %v", err)
	}
	return cfg
}

// piTestConfig builds a config whose Pi harness is the shipped Lua extension
// and whose mock Pi host is this test binary.
func piTestConfig(t *testing.T, options map[string]string, env ...string) *config.Config {
	t.Helper()
	workspace := t.TempDir()
	cfg := config.Default()
	cfg.DatabasePath = filepath.Join(t.TempDir(), "openteam.db")
	cfg.DefaultHarness = "pi"
	cfg.Extensions = []config.ExtensionConfig{luaPiExtension(t, workspace)}
	cfg.Harnesses["pi"] = config.HarnessConfig{
		Type:    "pi",
		Command: os.Args[0],
		Env:     append([]string{"OPENTEAM_APP_HELPER=pi"}, env...),
		Dir:     workspace,
		Options: options,
	}
	cfg.Agents["assistant"] = core.AgentDefinition{
		Name:         "assistant",
		Harness:      "pi",
		Instructions: "You are a helpful test agent.",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate test config: %v", err)
	}
	return cfg
}

func testConfig(t *testing.T) *config.Config {
	t.Helper()
	cfg := config.Default()
	cfg.DatabasePath = filepath.Join(t.TempDir(), "openteam.db")
	cfg.DefaultHarness = "mock"
	cfg.Harnesses["mock"] = config.HarnessConfig{
		Type:    "linejson",
		Command: os.Args[0],
		Env:     []string{"OPENTEAM_APP_HELPER=1"},
	}
	cfg.Agents["assistant"] = core.AgentDefinition{
		Name:         "assistant",
		Harness:      "mock",
		Instructions: "You are a helpful test agent.",
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate test config: %v", err)
	}
	return cfg
}

// TestVerticalSlice is the core acceptance test: start a harness process,
// send a message, receive events, persist the result, and shut down cleanly.
func TestVerticalSlice(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	a, err := app.New(testConfig(t))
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
	if task.State != core.TaskCompleted || task.Result != "echo: hello" {
		t.Fatalf("unexpected task result: %+v", task)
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
		event.MessageCompleted, event.TaskCompleted, event.AgentStopped,
	} {
		if counts[typ] == 0 {
			t.Errorf("missing event %q (counts: %v)", typ, counts)
		}
	}
	if counts[event.AgentError] > 0 {
		t.Errorf("unexpected agent errors: %d", counts[event.AgentError])
	}

	stored, err := a.Store.GetTask(ctx, task.ID)
	if err != nil || stored.State != core.TaskCompleted || stored.Result != "echo: hello" {
		t.Fatalf("task not persisted: %+v err=%v", stored, err)
	}
	inst, err := a.Store.GetAgentInstance(ctx, task.AgentID)
	if err != nil || inst.State != core.AgentStopped || inst.StoppedAt == nil {
		t.Fatalf("instance not stopped: %+v err=%v", inst, err)
	}
	sessions, err := a.Store.ListSessions(ctx, inst.ID)
	if err != nil || len(sessions) != 1 || sessions[0].ExternalRef == "" {
		t.Fatalf("session not persisted: %+v err=%v", sessions, err)
	}
	if _, err := a.Store.GetAgentDefinition(ctx, core.ID("assistant")); err != store.ErrNotFound {
		// Definitions are supplied by config in Phase 1; no DB row is expected.
		t.Errorf("unexpected definition lookup result: %v", err)
	}
}

// TestOpenCodeEndToEnd proves the Lua ACP harness works through the app: a
// mock ACP agent negotiates, streams a response, and shuts down with the task.
func TestOpenCodeEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cfg := openCodeTestConfig(t, map[string]string{"permission": "allow_once"})

	a, err := app.New(cfg)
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
	if task.State != core.TaskCompleted || task.Result != "echo: hello" {
		t.Fatalf("unexpected task result: %+v", task)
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
		event.MessageUpdated, event.ToolStarted, event.ToolCompleted,
		event.MessageCompleted, event.TaskCompleted, event.AgentStopped,
	} {
		if counts[typ] == 0 {
			t.Errorf("missing event %q (counts: %v)", typ, counts)
		}
	}
	if counts[event.AgentError] > 0 {
		t.Errorf("unexpected agent errors: %d", counts[event.AgentError])
	}

	inst, err := a.Store.GetAgentInstance(ctx, task.AgentID)
	if err != nil {
		t.Fatalf("get instance: %v", err)
	}
	sessions, err := a.Store.ListSessions(ctx, inst.ID)
	if err != nil || len(sessions) != 1 || sessions[0].ExternalRef == "" {
		t.Fatalf("ACP session not persisted: %+v err=%v", sessions, err)
	}
}

func TestOpenCodePermissionPolicies(t *testing.T) {
	for _, tc := range []struct {
		permission string
		want       string
	}{
		{"allow_once", "echo: hello"},
		{"allow_always", "echo: hello"},
		{"deny", "denied: hello"},
		{"cancelled", "denied: hello"},
	} {
		t.Run(tc.permission, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			a, err := app.New(openCodeTestConfig(t, map[string]string{"permission": tc.permission}))
			if err != nil {
				t.Fatalf("new app: %v", err)
			}
			defer func() { _ = a.Close() }()

			task, err := a.Run(ctx, "assistant", "hello")
			if err != nil {
				t.Fatalf("run: %v", err)
			}
			if task.State != core.TaskCompleted || task.Result != tc.want {
				t.Fatalf("permission %q: got %+v, want %q", tc.permission, task, tc.want)
			}
		})
	}
}

func TestOpenCodeInvalidPermissionOption(t *testing.T) {
	a, err := app.New(openCodeTestConfig(t, map[string]string{"permission": "maybe"}))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	if _, err := a.Run(context.Background(), "assistant", "hello"); err == nil ||
		!strings.Contains(err.Error(), "unknown permission option") {
		t.Fatalf("expected an invalid permission error, got %v", err)
	}
}

func TestOpenCodeProtocolFailures(t *testing.T) {
	for _, tc := range []struct {
		name    string
		env     string
		message string
	}{
		{"bad version", "OPENTEAM_ACP_BAD_VERSION=1", "unsupported ACP version"},
		{"bad stop", "OPENTEAM_ACP_BAD_STOP=1", `prompt stopped with "refusal"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			a, err := app.New(openCodeTestConfig(t, nil, tc.env))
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
				t.Fatalf("task did not fail: %+v", task)
			}
			if got := waitForTaskFailedMessage(t, sub); !strings.Contains(got, tc.message) {
				t.Fatalf("failure %q does not contain %q", got, tc.message)
			}
		})
	}
}

// TestOpenCodeCancellation proves a slow ACP turn does not block shutdown: the
// coordinator fails the task and stops the Lua harness even while the mock
// agent is still working.
func TestOpenCodeCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, err := app.New(openCodeTestConfig(t, nil, "OPENTEAM_ACP_SLOW=1"))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	done := make(chan *core.Task, 1)
	go func() {
		task, _ := a.Run(ctx, "assistant", "hello")
		done <- task
	}()
	time.Sleep(200 * time.Millisecond)
	cancel()

	select {
	case task := <-done:
		if task == nil || task.State != core.TaskFailed {
			t.Fatalf("cancelled task did not fail: %+v", task)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("Run did not return after cancellation")
	}
}

func waitForTaskFailedMessage(t *testing.T, sub *event.Subscription) string {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case e := <-sub.C():
			if e.Type != event.TaskFailed {
				continue
			}
			payload, ok := e.Payload.(event.ErrorPayload)
			if !ok {
				t.Fatalf("unexpected task.failed payload %T", e.Payload)
			}
			return payload.Message
		case <-deadline:
			t.Fatal("no task.failed event")
			return ""
		}
	}
}

// TestPiEndToEnd proves the shipped Lua Pi harness works through the app: a
// mock Pi RPC process accepts a prompt, streams events, and shuts down with
// the task.
func TestPiEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cfg := piTestConfig(t, nil)

	a, err := app.New(cfg)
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
	if task.State != core.TaskCompleted || task.Result != "echo: hello" {
		t.Fatalf("unexpected task result: %+v", task)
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
		event.MessageCompleted, event.TaskCompleted, event.AgentStopped,
	} {
		if counts[typ] == 0 {
			t.Errorf("missing event %q (counts: %v)", typ, counts)
		}
	}
	if counts[event.AgentError] > 0 {
		t.Errorf("unexpected agent errors: %d", counts[event.AgentError])
	}

	inst, err := a.Store.GetAgentInstance(ctx, task.AgentID)
	if err != nil {
		t.Fatalf("get instance: %v", err)
	}
	sessions, err := a.Store.ListSessions(ctx, inst.ID)
	if err != nil || len(sessions) != 1 || sessions[0].ExternalRef == "" {
		t.Fatalf("Pi session not persisted: %+v err=%v", sessions, err)
	}
}

func TestPiModelValidation(t *testing.T) {
	a, err := app.New(piTestConfig(t, map[string]string{"model": "invalid-model"}))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	if _, err := a.Run(context.Background(), "assistant", "hello"); err == nil ||
		!strings.Contains(err.Error(), "model must be provider/id") {
		t.Fatalf("expected an invalid model error, got %v", err)
	}
}

func TestPiProtocolFailures(t *testing.T) {
	for _, tc := range []struct {
		name    string
		env     string
		message string
	}{
		{"bad model", "OPENTEAM_PI_BAD_MODEL=1", "Model not found: invalid/model"},
		{"bad stop", "OPENTEAM_PI_BAD_STOP=1", `prompt stopped with "error"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			a, err := app.New(piTestConfig(t, map[string]string{"model": "invalid/model"}, tc.env))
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
				t.Fatalf("task did not fail: %+v", task)
			}
			if got := waitForTaskFailedMessage(t, sub); !strings.Contains(got, tc.message) {
				t.Fatalf("failure %q does not contain %q", got, tc.message)
			}
		})
	}
}

// TestPiCancellation proves a slow Pi RPC turn does not block shutdown: the
// coordinator fails the task and stops the Lua harness even while the mock
// process is still working.
func TestPiCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a, err := app.New(piTestConfig(t, nil, "OPENTEAM_PI_SLOW=1"))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	done := make(chan *core.Task, 1)
	go func() {
		task, _ := a.Run(ctx, "assistant", "hello")
		done <- task
	}()
	time.Sleep(200 * time.Millisecond)
	cancel()

	select {
	case task := <-done:
		if task == nil || task.State != core.TaskFailed {
			t.Fatalf("cancelled task did not fail: %+v", task)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("Run did not return after cancellation")
	}
}

func TestAsyncSubmissionAndDelegation(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cfg := testConfig(t)
	cfg.MaxConcurrent = 2
	a, err := app.New(cfg)
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	sub := a.Bus.Subscribe(128)
	defer sub.Cancel()

	first, err := a.Submit(ctx, "assistant", "one")
	if err != nil {
		t.Fatalf("submit first: %v", err)
	}
	second, err := a.Submit(ctx, "assistant", "two")
	if err != nil {
		t.Fatalf("submit second: %v", err)
	}
	child, err := a.Delegate(ctx, first.ID, "assistant", "child")
	if err != nil {
		t.Fatalf("delegate: %v", err)
	}
	for _, task := range []*core.Task{first, second, child} {
		if task.State != core.TaskPending {
			t.Fatalf("task %q is not pending: %s", task.ID, task.State)
		}
	}

	serveDone := make(chan error, 1)
	go func() { serveDone <- a.Serve(ctx) }()

	for _, task := range []*core.Task{first, second, child} {
		waitForTaskState(t, ctx, a.Store, task.ID, core.TaskCompleted)
	}
	storedChild, err := a.Store.GetTask(ctx, child.ID)
	if err != nil || storedChild.ParentID != first.ID {
		t.Fatalf("child relationship not persisted: %+v err=%v", storedChild, err)
	}
	waitForEventCounts(t, sub, map[event.Type]int{
		event.TaskCompleted: 3,
		event.TaskDelegated: 1,
	})

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer shutdownCancel()
	if err := a.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	select {
	case err := <-serveDone:
		if err != nil {
			t.Fatalf("serve: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Serve did not exit after shutdown")
	}
	if err := a.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

func waitForTaskState(t *testing.T, ctx context.Context, st store.Store, id core.ID, want core.TaskState) *core.Task {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		task, err := st.GetTask(ctx, id)
		if err == nil && task.State == want {
			return task
		}
		select {
		case <-ctx.Done():
			t.Fatalf("context ended before task %q reached %q: %v", id, want, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatalf("task %q did not reach %q", id, want)
	return nil
}

func waitForEventCounts(t *testing.T, sub *event.Subscription, wants map[event.Type]int) map[event.Type]int {
	t.Helper()
	counts := make(map[event.Type]int)
	deadline := time.After(5 * time.Second)
	remaining := len(wants)
	for remaining > 0 {
		select {
		case e := <-sub.C():
			counts[e.Type]++
			if want, ok := wants[e.Type]; ok && counts[e.Type] == want {
				remaining--
			}
		case <-deadline:
			t.Fatalf("event counts %v did not reach %v", counts, wants)
		}
	}
	return counts
}

func waitForEventCount(t *testing.T, sub *event.Subscription, typ event.Type, want int) {
	t.Helper()
	count := 0
	deadline := time.After(5 * time.Second)
	for count < want {
		select {
		case e := <-sub.C():
			if e.Type == typ {
				count++
			}
		case <-deadline:
			t.Fatalf("got %d %q events, wanted %d", count, typ, want)
		}
	}
}

func TestLuaConfigEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dir := t.TempDir()
	configPath := filepath.Join(dir, "openteam.lua")
	script := fmt.Sprintf(`
config {
    database_path = %q,
    default_harness = "mock",
    max_concurrent = 2,
}
harness("mock", {
    type = "linejson",
    command = %q,
    env = {"OPENTEAM_APP_HELPER=1"},
})
agent("assistant", {instructions = "You are a helpful test agent."})
`, filepath.Join(dir, "openteam.db"), os.Args[0])
	if err := os.WriteFile(configPath, []byte(script), 0o600); err != nil {
		t.Fatalf("write lua config: %v", err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("load lua config: %v", err)
	}
	a, err := app.New(cfg)
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	task, err := a.Run(ctx, "assistant", "hello")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if task.State != core.TaskCompleted || task.Result != "echo: hello" {
		t.Fatalf("unexpected task from Lua config: %+v", task)
	}
}

// TestLuaHarnessEndToEnd proves a harness implemented entirely in Lua satisfies
// the universal Go harness interface and completes a task through the app.
func TestLuaHarnessEndToEnd(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dir := t.TempDir()
	extDir := filepath.Join(dir, "extensions", "echo")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatalf("mkdir extension: %v", err)
	}
	files := map[string]string{
		"manifest.lua": `
extension {
    name = "echo",
    version = "1.0.0",
    permissions = {events = {"message.*"}},
}
`,
		"init.lua": `
opent.register.harness("echo", function(spec)
    local state
    return {
        name = function() return "lua-echo" end,
        capabilities = function() return {tools = true} end,
        start = function(req)
            state = req
            return {id = "lua-session"}
        end,
        send = function(ref, msg)
            opent.event.publish({
                type = "message.completed",
                task_id = state.task_id,
                agent_id = state.agent_id,
                session_id = state.session_id,
                payload = {message_id = msg.id, text = "lua: " .. msg.text},
            })
        end,
        stop = function(ref) end,
        close = function() end,
    }
end)
`,
	}
	for name, source := range files {
		if err := os.WriteFile(filepath.Join(extDir, name), []byte(source), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	configPath := filepath.Join(dir, "openteam.lua")
	script := fmt.Sprintf(`
config {database_path = %q, default_harness = "echo"}
extension("echo", {path = %q})
harness("echo", {type = "echo"})
agent("assistant", {instructions = "You are a helpful test agent."})
`, filepath.Join(dir, "openteam.db"), extDir)
	if err := os.WriteFile(configPath, []byte(script), 0o600); err != nil {
		t.Fatalf("write lua config: %v", err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatalf("load lua config: %v", err)
	}
	a, err := app.New(cfg)
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()

	task, err := a.Run(ctx, "assistant", "hello")
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if task.State != core.TaskCompleted || task.Result != "lua: hello" {
		t.Fatalf("unexpected task from Lua harness: %+v", task)
	}
	inst, err := a.Store.GetAgentInstance(ctx, task.AgentID)
	if err != nil {
		t.Fatalf("get agent instance: %v", err)
	}
	sessions, err := a.Store.ListSessions(ctx, inst.ID)
	if err != nil || len(sessions) != 1 || sessions[0].ExternalRef != "lua-session" {
		t.Fatalf("Lua session not persisted: %+v err=%v", sessions, err)
	}
}

func TestUnknownAgent(t *testing.T) {
	a, err := app.New(testConfig(t))
	if err != nil {
		t.Fatalf("new app: %v", err)
	}
	defer func() { _ = a.Close() }()
	if _, err := a.Run(context.Background(), "missing", "hello"); err == nil {
		t.Fatal("unknown agent should fail")
	}
}
