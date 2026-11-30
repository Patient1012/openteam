// Package store defines the persistence boundary for OpenTeam. The core uses
// this interface only; SQLite is an implementation detail.
package store

import (
	"context"
	"errors"

	"github.com/Patient1012/openteam/internal/core"
)

// ErrNotFound is returned when a requested row does not exist.
var ErrNotFound = errors.New("store: not found")

// Store persists the state needed to coordinate agents and tasks. Large
// conversation transcripts are deliberately out of scope.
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

	Close() error
}
