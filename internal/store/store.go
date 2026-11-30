// Package store defines the persistence boundary for OpenTeam. The core uses
// this interface only; SQLite is an implementation detail.
package store

import (
	"context"
	"errors"
	"time"

	"github.com/Patient1012/openteam/internal/core"
)

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("store: not found")

// Store persists the state needed to coordinate agents and tasks.
// Conversation messages are persisted as a first-class concern so that
// transcripts survive application restarts.
type Store interface {
	SaveAgentDefinition(ctx context.Context, def *core.AgentDefinition) error
	GetAgentDefinition(ctx context.Context, id core.ID) (*core.AgentDefinition, error)
	ListAgentDefinitions(ctx context.Context) ([]core.AgentDefinition, error)

	CreateAgentInstance(ctx context.Context, inst *core.AgentInstance) error
	UpdateAgentInstance(ctx context.Context, inst *core.AgentInstance) error
	GetAgentInstance(ctx context.Context, id core.ID) (*core.AgentInstance, error)

	CreateSession(ctx context.Context, sess *core.Session) error
	UpdateSession(ctx context.Context, sess *core.Session) error
	GetSession(ctx context.Context, id core.ID) (*core.Session, error)
	ListSessions(ctx context.Context, instanceID core.ID) ([]core.Session, error)

	CreateTask(ctx context.Context, task *core.Task) error
	UpdateTask(ctx context.Context, task *core.Task) error
	GetTask(ctx context.Context, id core.ID) (*core.Task, error)
	ListTasks(ctx context.Context, agentID core.ID) ([]core.Task, error)
	ListAllTasks(ctx context.Context) ([]core.Task, error)
	ListQueuedTasks(ctx context.Context) ([]core.Task, error)

	CreateMessage(ctx context.Context, msg *Message) error
	UpdateMessage(ctx context.Context, msg *Message) error
	ListMessages(ctx context.Context, taskID core.ID) ([]Message, error)

	Close() error
}

// Message is a persisted conversation message associated with a task.
type Message struct {
	ID          core.ID    // store row ID
	TaskID      core.ID    // which task this message belongs to
	ExternalRef core.ID    // MessagePayload.MessageID for correlating streaming updates
	Role        string     // user, agent, tool, error, system
	Text        string
	ToolName    string
	ToolInput   string
	ToolOutput  string
	Streaming   bool
	CreatedAt   time.Time
}
