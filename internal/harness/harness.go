// Package harness defines the universal interface between OpenTeam and any AI
// harness. It contains no protocol or process-specific code.
package harness

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/event"
	"github.com/Patient1012/openteam/internal/message"
)

var (
	// ErrAlreadyRegistered indicates a duplicate registry name.
	ErrAlreadyRegistered = errors.New("harness already registered")
	// ErrUnknown indicates that no factory is registered for a type.
	ErrUnknown = errors.New("unknown harness type")
	// ErrUnsupported indicates use of a capability the harness does not report.
	ErrUnsupported = errors.New("harness capability not supported")
	// ErrNotStarted indicates an operation that requires Start first.
	ErrNotStarted = errors.New("harness is not started")
	// ErrClosed indicates use of a closed harness.
	ErrClosed = errors.New("harness is closed")
	// ErrSessionNotFound indicates an unknown harness session.
	ErrSessionNotFound = errors.New("harness session not found")
)

// Capabilities describes optional features. Required lifecycle methods are part
// of Harness itself and are not listed here.
type Capabilities struct {
	Sessions      bool // list/resume/delete sessions via SessionManager
	Streaming     bool // incremental message updates are emitted
	Tools         bool // tool start/complete events are expected
	Interrupt     bool // in-flight messages can be interrupted (cancellation)
	ManagedModels bool // harness owns model/provider selection
}

// Spec is protocol-independent harness configuration supplied by the client.
// Options is the legacy string map used by built-in adapters; Settings carries
// structured values for Lua extensions.
type Spec struct {
	Command  string
	Args     []string
	Env      []string
	Dir      string
	Options  map[string]string
	Settings map[string]any
}

// StartRequest carries the agent definition details needed to begin a run.
type StartRequest struct {
	AgentID      core.ID
	SessionID    core.ID
	TaskID       core.ID
	Instructions string
	Config       map[string]string
}

// SessionRef is an opaque harness-side session identifier.
type SessionRef struct {
	ID string `json:"id"`
}

// Harness is the common lifecycle and communication contract. Every method
// must be safe for concurrent use. Events returns a channel owned by the
// adapter; the channel is closed when the harness closes.
type Harness interface {
	Name() string
	Capabilities() Capabilities
	Start(ctx context.Context, req StartRequest) (SessionRef, error)
	Send(ctx context.Context, session SessionRef, msg message.Message) error
	Stop(ctx context.Context, session SessionRef) error
	Events(ctx context.Context) (<-chan event.Event, error)
	Close() error
}

// SessionManager is an optional interface for harnesses that report
// Capabilities.Sessions. Callers must check before using it.
type SessionManager interface {
	ListSessions(ctx context.Context) ([]SessionRef, error)
	ResumeSession(ctx context.Context, ref SessionRef) error
	DeleteSession(ctx context.Context, ref SessionRef) error
}

// Factory constructs a harness from a spec without starting a process. Go
// adapters and Lua extensions both implement this interface.
type Factory interface {
	Create(spec Spec) (Harness, error)
}

type funcFactory struct {
	create func(Spec) (Harness, error)
}

// FuncFactory adapts a Go function to Factory.
func FuncFactory(create func(Spec) (Harness, error)) Factory {
	if create == nil {
		return nil
	}
	return &funcFactory{create: create}
}

func (f *funcFactory) Create(spec Spec) (Harness, error) {
	return f.create(spec)
}

// Registry maps stable type names (e.g. "linejson") to factories.
type Registry struct {
	mu        sync.RWMutex
	factories map[string]Factory
}

// NewRegistry creates an empty registry.
func NewRegistry() *Registry {
	return &Registry{factories: make(map[string]Factory)}
}

// Register adds a Go function or a Factory. Names are case-sensitive;
// duplicates are errors.
func (r *Registry) Register(name string, factory any) error {
	if name == "" {
		return errors.New("harness: factory name is required")
	}
	var resolved Factory
	switch value := factory.(type) {
	case Factory:
		resolved = value
	case func(Spec) (Harness, error):
		resolved = FuncFactory(value)
	case nil:
		return errors.New("harness: factory is required")
	default:
		return fmt.Errorf("harness: unsupported factory type %T", factory)
	}
	if resolved == nil {
		return errors.New("harness: factory is required")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.factories[name]; exists {
		return ErrAlreadyRegistered
	}
	r.factories[name] = resolved
	return nil
}

// Create builds a harness of the requested type.
func (r *Registry) Create(name string, spec Spec) (Harness, error) {
	r.mu.RLock()
	factory, ok := r.factories[name]
	r.mu.RUnlock()
	if !ok {
		return nil, ErrUnknown
	}
	return factory.Create(spec)
}

// Has reports whether a factory is registered.
func (r *Registry) Has(name string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.factories[name]
	return ok
}

// Names returns the registered type names in sorted order.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	names := make([]string, 0, len(r.factories))
	for name := range r.factories {
		names = append(names, name)
	}
	return names
}
