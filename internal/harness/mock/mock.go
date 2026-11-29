// Package mock provides an in-process harness for unit tests. It exercises the
// same interface as real adapters without starting a subprocess.
package mock

import (
	"context"
	"fmt"
	"sync"

	"github.com/Patient1012/openteam/internal/event"
	"github.com/Patient1012/openteam/internal/harness"
	"github.com/Patient1012/openteam/internal/message"
)

// Option configures a Mock.
type Option func(*Mock)

// WithCapabilities sets the capabilities reported by the mock.
func WithCapabilities(caps harness.Capabilities) Option {
	return func(m *Mock) { m.caps = caps }
}

// WithPrefix sets the prefix used in completion text (default "echo").
func WithPrefix(prefix string) Option {
	return func(m *Mock) { m.prefix = prefix }
}

// Mock is a deterministic harness implementation for tests.
type Mock struct {
	mu       sync.Mutex
	name     string
	caps     harness.Capabilities
	prefix   string
	events   chan event.Event
	sessions map[string]bool
	last     harness.StartRequest
	closed   bool
}

// New creates a mock harness.
func New(opts ...Option) *Mock {
	m := &Mock{
		name:     "mock",
		prefix:   "echo",
		events:   make(chan event.Event, 64),
		sessions: make(map[string]bool),
	}
	for _, opt := range opts {
		opt(m)
	}
	return m
}

// Name implements harness.Harness.
func (m *Mock) Name() string { return m.name }

// Capabilities implements harness.Harness.
func (m *Mock) Capabilities() harness.Capabilities { return m.caps }

// Start implements harness.Harness.
func (m *Mock) Start(_ context.Context, req harness.StartRequest) (harness.SessionRef, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return harness.SessionRef{}, harness.ErrClosed
	}
	ref := harness.SessionRef{ID: fmt.Sprintf("mock-session-%s", req.SessionID)}
	m.sessions[ref.ID] = true
	m.last = req
	m.emit(event.AgentStarted, event.ErrorPayload{})
	return ref, nil
}

// Send implements harness.Harness.
func (m *Mock) Send(_ context.Context, session harness.SessionRef, msg message.Message) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return harness.ErrClosed
	}
	if !m.sessions[session.ID] {
		return harness.ErrSessionNotFound
	}
	m.emit(event.MessageStarted, event.MessagePayload{
		MessageID: msg.ID,
		Text:      msg.Text,
	})
	m.emit(event.MessageCompleted, event.MessagePayload{
		MessageID: msg.ID,
		Text:      m.prefix + ": " + msg.Text,
	})
	return nil
}

// Stop implements harness.Harness.
func (m *Mock) Stop(_ context.Context, session harness.SessionRef) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return harness.ErrClosed
	}
	if !m.sessions[session.ID] {
		return harness.ErrSessionNotFound
	}
	delete(m.sessions, session.ID)
	m.emit(event.AgentStopped, event.ErrorPayload{})
	return nil
}

// Events implements harness.Harness.
func (m *Mock) Events(_ context.Context) (<-chan event.Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, harness.ErrClosed
	}
	return m.events, nil
}

// Close implements harness.Harness.
func (m *Mock) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil
	}
	m.closed = true
	m.sessions = make(map[string]bool)
	close(m.events)
	return nil
}

// emit must be called with m.mu held.
func (m *Mock) emit(t event.Type, payload any) {
	e := event.New(t)
	e.AgentID = m.last.AgentID
	e.SessionID = m.last.SessionID
	e.TaskID = m.last.TaskID
	e.Payload = payload
	m.events <- e
}

// ListSessions implements the optional harness.SessionManager interface.
func (m *Mock) ListSessions(_ context.Context) ([]harness.SessionRef, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.caps.Sessions {
		return nil, harness.ErrUnsupported
	}
	refs := make([]harness.SessionRef, 0, len(m.sessions))
	for id := range m.sessions {
		refs = append(refs, harness.SessionRef{ID: id})
	}
	return refs, nil
}

// ResumeSession implements the optional harness.SessionManager interface.
func (m *Mock) ResumeSession(_ context.Context, ref harness.SessionRef) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.caps.Sessions {
		return harness.ErrUnsupported
	}
	if !m.sessions[ref.ID] {
		return harness.ErrSessionNotFound
	}
	return nil
}

// DeleteSession implements the optional harness.SessionManager interface.
func (m *Mock) DeleteSession(_ context.Context, ref harness.SessionRef) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.caps.Sessions {
		return harness.ErrUnsupported
	}
	delete(m.sessions, ref.ID)
	return nil
}

var (
	_ harness.Harness        = (*Mock)(nil)
	_ harness.SessionManager = (*Mock)(nil)
)
