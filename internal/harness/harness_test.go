package harness_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Patient1012/openteam/internal/harness"
	"github.com/Patient1012/openteam/internal/harness/mock"
	"github.com/Patient1012/openteam/internal/message"
)

func TestRegistry(t *testing.T) {
	registry := harness.NewRegistry()
	factory := func(harness.Spec) (harness.Harness, error) { return mock.New(), nil }
	if err := registry.Register("mock", factory); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := registry.Register("mock", factory); !errors.Is(err, harness.ErrAlreadyRegistered) {
		t.Fatalf("duplicate registration: %v", err)
	}
	if err := registry.Register("", factory); err == nil {
		t.Fatal("empty name should fail")
	}
	if err := registry.Register("nil", nil); err == nil {
		t.Fatal("nil factory should fail")
	}
	if !registry.Has("mock") || registry.Has("missing") {
		t.Fatal("Has reports wrong result")
	}
	if names := registry.Names(); len(names) != 1 || names[0] != "mock" {
		t.Fatalf("unexpected names: %v", names)
	}
	h, err := registry.Create("mock", harness.Spec{})
	if err != nil || h.Name() != "mock" {
		t.Fatalf("create: harness=%v err=%v", h, err)
	}
	if _, err := registry.Create("missing", harness.Spec{}); !errors.Is(err, harness.ErrUnknown) {
		t.Fatalf("unknown type: %v", err)
	}
}

func TestCapabilitiesAreReportedExplicitly(t *testing.T) {
	caps := harness.Capabilities{Sessions: true, Tools: true}
	h := mock.New(mock.WithCapabilities(caps))
	if h.Capabilities() != caps {
		t.Fatalf("capabilities not reported: %+v", h.Capabilities())
	}
	if _, err := h.ListSessions(context.Background()); err != nil {
		t.Fatalf("sessions should be supported: %v", err)
	}

	plain := mock.New()
	if plain.Capabilities().Sessions {
		t.Fatal("sessions should not be assumed")
	}
	if _, err := plain.ListSessions(context.Background()); !errors.Is(err, harness.ErrUnsupported) {
		t.Fatalf("expected ErrUnsupported, got %v", err)
	}
}

func TestMockLifecycle(t *testing.T) {
	ctx := context.Background()
	h := mock.New()
	ref, err := h.Start(ctx, harness.StartRequest{AgentID: "agent_1", SessionID: "session_1", TaskID: "task_1"})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	events, err := h.Events(ctx)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	msg, err := message.New(message.RoleUser, "hello")
	if err != nil {
		t.Fatalf("message: %v", err)
	}
	if err := h.Send(ctx, ref, msg); err != nil {
		t.Fatalf("send: %v", err)
	}
	var seen []string
	for i := 0; i < 3; i++ {
		e := <-events
		seen = append(seen, string(e.Type))
		if e.TaskID != "task_1" {
			t.Fatalf("event %q has wrong task ID %q", e.Type, e.TaskID)
		}
	}
	if len(seen) != 3 || seen[0] != "agent.started" || seen[2] != "message.completed" {
		t.Fatalf("unexpected events: %v", seen)
	}
	if err := h.Stop(ctx, ref); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := h.Send(ctx, ref, msg); !errors.Is(err, harness.ErrSessionNotFound) {
		t.Fatalf("send after stop: %v", err)
	}
	if err := h.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	closed := make(chan struct{})
	go func() {
		for range events {
		}
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("events channel should be closed")
	}
}
