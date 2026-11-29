package store_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/noah/openteam/internal/core"
	"github.com/noah/openteam/internal/store"
)

func openTestStore(t *testing.T) *store.SQLite {
	t.Helper()
	st, err := store.OpenSQLite(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestDefinitionPersistence(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	def := &core.AgentDefinition{
		ID:           core.ID("assistant"),
		Name:         "assistant",
		Harness:      "mock",
		Instructions: "be helpful",
		Config:       map[string]string{"tone": "calm"},
		CreatedAt:    time.Now().UTC().Truncate(time.Microsecond),
	}
	if err := st.SaveAgentDefinition(ctx, def); err != nil {
		t.Fatalf("save: %v", err)
	}
	got, err := st.GetAgentDefinition(ctx, def.ID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if got.Name != def.Name || got.Config["tone"] != "calm" || !got.CreatedAt.Equal(def.CreatedAt) {
		t.Fatalf("unexpected definition: %+v", got)
	}
	list, err := st.ListAgentDefinitions(ctx)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %+v err=%v", list, err)
	}
	if _, err := st.GetAgentDefinition(ctx, core.ID("missing")); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing definition: %v", err)
	}
}

func TestInstanceSessionAndTaskPersistence(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	now := time.Now().UTC().Truncate(time.Microsecond)
	inst := &core.AgentInstance{
		ID:           core.NewID("agent"),
		DefinitionID: core.ID("assistant"),
		Harness:      "mock",
		State:        core.AgentRunning,
		SessionID:    core.NewID("session"),
		StartedAt:    &now,
	}
	if err := st.CreateAgentInstance(ctx, inst); err != nil {
		t.Fatalf("create instance: %v", err)
	}
	inst.State = core.AgentStopped
	inst.StoppedAt = &now
	if err := st.UpdateAgentInstance(ctx, inst); err != nil {
		t.Fatalf("update instance: %v", err)
	}
	gotInst, err := st.GetAgentInstance(ctx, inst.ID)
	if err != nil || gotInst.State != core.AgentStopped || gotInst.StartedAt == nil || gotInst.StoppedAt == nil {
		t.Fatalf("unexpected instance: %+v err=%v", gotInst, err)
	}

	sess := &core.Session{
		ID:          inst.SessionID,
		InstanceID:  inst.ID,
		Harness:     "mock",
		ExternalRef: "mock-session-1",
		CreatedAt:   now,
	}
	if err := st.CreateSession(ctx, sess); err != nil {
		t.Fatalf("create session: %v", err)
	}
	sess.ExternalRef = "mock-session-2"
	if err := st.UpdateSession(ctx, sess); err != nil {
		t.Fatalf("update session: %v", err)
	}
	gotSessions, err := st.ListSessions(ctx, inst.ID)
	if err != nil || len(gotSessions) != 1 || gotSessions[0].ExternalRef != "mock-session-2" {
		t.Fatalf("unexpected sessions: %+v err=%v", gotSessions, err)
	}

	task := core.NewTask(inst.ID, "hello")
	if err := task.Assign(); err != nil {
		t.Fatalf("assign: %v", err)
	}
	if err := st.CreateTask(ctx, task); err != nil {
		t.Fatalf("create task: %v", err)
	}
	if err := task.Complete("echo: hello"); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if err := st.UpdateTask(ctx, task); err != nil {
		t.Fatalf("update task: %v", err)
	}
	gotTask, err := st.GetTask(ctx, task.ID)
	if err != nil || gotTask.State != core.TaskCompleted || gotTask.Result != "echo: hello" {
		t.Fatalf("unexpected task: %+v err=%v", gotTask, err)
	}
	tasks, err := st.ListTasks(ctx, inst.ID)
	if err != nil || len(tasks) != 1 {
		t.Fatalf("list tasks: %+v err=%v", tasks, err)
	}
}

func TestUpdateMissingRows(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	if err := st.UpdateAgentInstance(ctx, &core.AgentInstance{ID: core.ID("missing")}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("update missing instance: %v", err)
	}
	if err := st.UpdateSession(ctx, &core.Session{ID: core.ID("missing")}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("update missing session: %v", err)
	}
	if err := st.UpdateTask(ctx, &core.Task{ID: core.ID("missing")}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("update missing task: %v", err)
	}
}
