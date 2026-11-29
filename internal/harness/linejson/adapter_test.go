package linejson_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/event"
	"github.com/Patient1012/openteam/internal/harness"
	"github.com/Patient1012/openteam/internal/harness/linejson"
	"github.com/Patient1012/openteam/internal/harness/mockhost"
	"github.com/Patient1012/openteam/internal/message"
)

func TestMain(m *testing.M) {
	if os.Getenv("OPENTEAM_LINEJSON_HELPER") == "1" {
		mockhost.Main()
		return
	}
	os.Exit(m.Run())
}

func newAdapter(t *testing.T) *linejson.Adapter {
	t.Helper()
	spec := harness.Spec{
		Command: os.Args[0],
		Env:     []string{"OPENTEAM_LINEJSON_HELPER=1"},
	}
	a := linejson.New("linejson", spec, harness.Capabilities{ManagedModels: true})
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func TestAdapterLifecycle(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a := newAdapter(t)

	if _, err := a.Events(ctx); err != harness.ErrNotStarted {
		t.Fatalf("events before start: %v", err)
	}
	ref, err := a.Start(ctx, harness.StartRequest{
		AgentID:   core.ID("agent_1"),
		SessionID: core.ID("session_1"),
		TaskID:    core.ID("task_1"),
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if ref.ID == "" {
		t.Fatal("empty session ref")
	}
	events, err := a.Events(ctx)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	msg, err := message.New(message.RoleUser, "hello")
	if err != nil {
		t.Fatalf("message: %v", err)
	}
	if err := a.Send(ctx, ref, msg); err != nil {
		t.Fatalf("send: %v", err)
	}

	var completed event.MessagePayload
	deadline := time.After(3 * time.Second)
	for completed.Text == "" {
		select {
		case e, ok := <-events:
			if !ok {
				t.Fatal("events closed before completion")
			}
			if e.Type == event.MessageCompleted && e.TaskID == "task_1" {
				var ok bool
				completed, ok = e.Payload.(event.MessagePayload)
				if !ok {
					t.Fatalf("unexpected payload type %T", e.Payload)
				}
			}
		case <-deadline:
			t.Fatal("completion event timed out")
		}
	}
	if completed.Text != "echo: hello" {
		t.Fatalf("unexpected completion text %q", completed.Text)
	}

	if err := a.Stop(ctx, ref); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := a.Close(); err != nil {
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
	case <-time.After(2 * time.Second):
		t.Fatal("events channel should be closed after close")
	}
}
