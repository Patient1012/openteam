// Package event contains typed observations emitted by the core and harness
// adapters, plus an in-process publish/subscribe bus.
package event

import (
	"time"

	"github.com/Patient1012/openteam/internal/core"
)

// Type is a clear, namespaced event name.
type Type string

const (
	AgentStarted     Type = "agent.started"
	AgentStopped     Type = "agent.stopped"
	AgentError       Type = "agent.error"
	ProcessExited    Type = "process.exited"
	MessageStarted   Type = "message.started"
	MessageUpdated   Type = "message.updated"
	MessageCompleted Type = "message.completed"
	ToolStarted      Type = "tool.started"
	ToolCompleted    Type = "tool.completed"
	TaskQueued       Type = "task.queued"
	TaskDelegated    Type = "task.delegated"
	TaskAssigned     Type = "task.assigned"
	TaskCompleted    Type = "task.completed"
	TaskFailed       Type = "task.failed"
)

// Event is an observation, never a command. Payload types depend on Type:
// message events use MessagePayload, tool events use ToolPayload, and error
// events use ErrorPayload. Unknown payloads are kept as generic maps by
// adapters.
type Event struct {
	Type      Type      `json:"type"`
	At        time.Time `json:"at"`
	AgentID   core.ID   `json:"agent_id,omitempty"`
	SessionID core.ID   `json:"session_id,omitempty"`
	TaskID    core.ID   `json:"task_id,omitempty"`
	Payload   any       `json:"payload,omitempty"`

	// OnBus marks events that were published by an extension VM. The
	// coordinator does not republish them, avoiding duplicate observations.
	OnBus bool `json:"-"`
	// FromHarness marks events that the coordinator has already republished
	// from a harness channel. Lua adapters subscribe to the bus to observe
	// extension output; skipping republished events prevents a feedback loop.
	FromHarness bool `json:"-"`
}

// New constructs an event with the current UTC timestamp.
func New(t Type) Event {
	return Event{Type: t, At: time.Now().UTC()}
}

// MessagePayload accompanies message events.
type MessagePayload struct {
	MessageID core.ID `json:"message_id,omitempty"`
	Text      string  `json:"text,omitempty"`
}

// ToolPayload accompanies tool events.
type ToolPayload struct {
	Name   string `json:"name,omitempty"`
	Input  string `json:"input,omitempty"`
	Output string `json:"output,omitempty"`
}

// ErrorPayload accompanies error and process-exit events.
type ErrorPayload struct {
	Message string `json:"message,omitempty"`
}
