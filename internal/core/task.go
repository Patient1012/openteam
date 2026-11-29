package core

import (
	"errors"
	"strings"
	"time"
)

// TaskState is the lifecycle state of a task.
type TaskState string

const (
	TaskPending   TaskState = "pending"
	TaskAssigned  TaskState = "assigned"
	TaskCompleted TaskState = "completed"
	TaskFailed    TaskState = "failed"
)

// Valid reports whether s is a known task state.
func (s TaskState) Valid() bool {
	switch s {
	case TaskPending, TaskAssigned, TaskCompleted, TaskFailed:
		return true
	default:
		return false
	}
}

// Task is a unit of work assigned to an agent instance.
type Task struct {
	ID          ID        `json:"id"`
	AgentID     ID        `json:"agent_id"`
	ParentID    ID        `json:"parent_id,omitempty"`
	Description string    `json:"description"`
	State       TaskState `json:"state"`
	Result      string    `json:"result,omitempty"`
	Error       string    `json:"error,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// NewTask creates a pending task for the given agent instance.
func NewTask(agentID ID, description string) *Task {
	return NewChildTask(agentID, "", description)
}

// NewChildTask creates a pending task linked to a parent task. An empty parent
// ID produces a top-level task.
func NewChildTask(agentID, parentID ID, description string) *Task {
	now := time.Now().UTC()
	return &Task{
		ID:          NewID("task"),
		AgentID:     agentID,
		ParentID:    parentID,
		Description: description,
		State:       TaskPending,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
}

// Assign marks the task as assigned to its agent.
func (t *Task) Assign() error {
	if t.State != TaskPending {
		return errors.New("task: only pending tasks can be assigned")
	}
	t.State = TaskAssigned
	t.UpdatedAt = time.Now().UTC()
	return nil
}

// Complete records a successful result.
func (t *Task) Complete(result string) error {
	if t.State != TaskAssigned && t.State != TaskPending {
		return errors.New("task: task is already resolved")
	}
	t.State = TaskCompleted
	t.Result = result
	t.Error = ""
	t.UpdatedAt = time.Now().UTC()
	return nil
}

// Fail records a task failure.
func (t *Task) Fail(err error) {
	if err == nil {
		err = errors.New("unknown task failure")
	}
	t.State = TaskFailed
	t.Error = strings.TrimSpace(err.Error())
	t.UpdatedAt = time.Now().UTC()
}

// Resolved reports whether the task reached a terminal state.
func (t *Task) Resolved() bool {
	return t.State == TaskCompleted || t.State == TaskFailed
}
