package core_test

import (
	"errors"
	"testing"

	"github.com/Patient1012/openteam/internal/core"
)

func TestNewIDIsUniqueAndPrefixed(t *testing.T) {
	seen := make(map[core.ID]bool)
	for i := 0; i < 1000; i++ {
		id := core.NewID("task")
		if len(id) < 6 || string(id[:5]) != "task_" {
			t.Fatalf("unexpected ID format: %q", id)
		}
		if seen[id] {
			t.Fatalf("duplicate ID: %q", id)
		}
		seen[id] = true
	}
}

func TestAgentDefinitionValidate(t *testing.T) {
	valid := core.AgentDefinition{Name: "assistant", Harness: "mock"}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid definition rejected: %v", err)
	}
	for name, def := range map[string]core.AgentDefinition{
		"no name":    {Harness: "mock"},
		"no harness": {Name: "assistant"},
	} {
		t.Run(name, func(t *testing.T) {
			if err := def.Validate(); err == nil {
				t.Fatal("expected validation error")
			}
		})
	}
}

func TestTaskLifecycle(t *testing.T) {
	task := core.NewTask(core.NewID("agent"), "do work")
	if task.State != core.TaskPending || task.Resolved() {
		t.Fatalf("unexpected initial state: %s", task.State)
	}
	if err := task.Assign(); err != nil {
		t.Fatalf("assign: %v", err)
	}
	if err := task.Assign(); err == nil {
		t.Fatal("assigning twice should fail")
	}
	if err := task.Complete("done"); err != nil {
		t.Fatalf("complete: %v", err)
	}
	if !task.Resolved() || task.Result != "done" {
		t.Fatalf("unexpected completed task: %+v", task)
	}
	if err := task.Complete("again"); err == nil {
		t.Fatal("completing twice should fail")
	}
}

func TestNewChildTask(t *testing.T) {
	task := core.NewChildTask(core.ID("agent_1"), core.ID("parent_1"), "subtask")
	if task.ParentID != "parent_1" || task.State != core.TaskPending {
		t.Fatalf("unexpected child task: %+v", task)
	}
	top := core.NewTask(core.ID("agent_1"), "top level")
	if !top.ParentID.Empty() {
		t.Fatalf("top-level task should have no parent: %+v", top)
	}
}

func TestTaskFail(t *testing.T) {
	task := core.NewTask(core.NewID("agent"), "do work")
	task.Fail(errors.New("boom"))
	if task.State != core.TaskFailed || task.Error != "boom" {
		t.Fatalf("unexpected failed task: %+v", task)
	}
}

func TestStateValidation(t *testing.T) {
	if !core.AgentRunning.Valid() || core.AgentState("bogus").Valid() {
		t.Fatal("agent state validation is wrong")
	}
	if !core.TaskCompleted.Valid() || core.TaskState("bogus").Valid() {
		t.Fatal("task state validation is wrong")
	}
}
