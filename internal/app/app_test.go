package app_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/noah/openteam/internal/app"
	"github.com/noah/openteam/internal/config"
	"github.com/noah/openteam/internal/core"
	"github.com/noah/openteam/internal/event"
	"github.com/noah/openteam/internal/harness/mockhost"
	"github.com/noah/openteam/internal/store"
)

func mockhostMain() { mockhost.Main() }

func TestMain(m *testing.M) {
	if os.Getenv("OPENTEAM_APP_HELPER") == "1" {
		mockhostMain()
		return
	}
	os.Exit(m.Run())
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
