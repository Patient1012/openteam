package pi_test

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/event"
	"github.com/Patient1012/openteam/internal/harness"
	"github.com/Patient1012/openteam/internal/harness/pi"
	"github.com/Patient1012/openteam/internal/harness/pihost"
	"github.com/Patient1012/openteam/internal/message"
)

func TestMain(m *testing.M) {
	if os.Getenv("OPENTEAM_PI_HELPER") == "1" {
		pihost.Main()
		return
	}
	os.Exit(m.Run())
}

func newAdapter(t *testing.T, options map[string]string, extraEnv ...string) *pi.Adapter {
	t.Helper()
	env := append([]string{"OPENTEAM_PI_HELPER=1"}, extraEnv...)
	spec := harness.Spec{
		Command: os.Args[0],
		Env:     env,
		Dir:     t.TempDir(),
		Options: options,
	}
	a, err := pi.New("pi", spec, pi.CapabilitiesFromOptions(options))
	if err != nil {
		t.Fatalf("new adapter: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func startAdapter(t *testing.T, a *pi.Adapter) harness.SessionRef {
	t.Helper()
	ref, err := a.Start(t.Context(), harness.StartRequest{
		AgentID:      core.ID("agent_1"),
		SessionID:    core.ID("session_1"),
		TaskID:       core.ID("task_1"),
		Instructions: "You are a helpful test agent.",
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if ref.ID != "ses_mock" {
		t.Fatalf("unexpected session ref %q", ref.ID)
	}
	return ref
}

func sendAndRead(t *testing.T, a *pi.Adapter, ref harness.SessionRef, text string) []event.Event {
	t.Helper()
	events, err := a.Events(t.Context())
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	msg, err := message.New(message.RoleUser, text)
	if err != nil {
		t.Fatalf("message: %v", err)
	}
	if err := a.Send(t.Context(), ref, msg); err != nil {
		t.Fatalf("send: %v", err)
	}
	var collected []event.Event
	for {
		select {
		case e, ok := <-events:
			if !ok {
				return collected
			}
			collected = append(collected, e)
		case <-time.After(200 * time.Millisecond):
			return collected
		}
	}
}

func countEvents(events []event.Event, typ event.Type) int {
	count := 0
	for _, e := range events {
		if e.Type == typ {
			count++
		}
	}
	return count
}

func completedText(t *testing.T, events []event.Event) string {
	t.Helper()
	for _, e := range events {
		if e.Type != event.MessageCompleted || e.TaskID != "task_1" {
			continue
		}
		payload, ok := e.Payload.(event.MessagePayload)
		if !ok {
			t.Fatalf("unexpected payload type %T", e.Payload)
		}
		return payload.Text
	}
	return ""
}

func TestAdapterLifecycle(t *testing.T) {
	a := newAdapter(t, nil)
	if _, err := a.Events(t.Context()); err != harness.ErrNotStarted {
		t.Fatalf("events before start: %v", err)
	}
	ref := startAdapter(t, a)

	caps := a.Capabilities()
	if !caps.Tools || !caps.Interrupt || !caps.ManagedModels || caps.Sessions {
		t.Fatalf("unexpected capabilities: %+v", caps)
	}

	events := sendAndRead(t, a, ref, "hello")
	if got := completedText(t, events); got != "echo: hello" {
		t.Fatalf("unexpected completion text %q", got)
	}
	for _, typ := range []event.Type{event.AgentStarted, event.MessageStarted, event.MessageUpdated, event.ToolStarted, event.ToolCompleted, event.MessageCompleted} {
		if countEvents(events, typ) == 0 {
			t.Errorf("missing event %q in %v", typ, events)
		}
	}
	if countEvents(events, event.AgentError) != 0 {
		t.Errorf("unexpected agent errors: %v", events)
	}

	if err := a.Stop(t.Context(), ref); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := a.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := a.Events(t.Context()); !errors.Is(err, harness.ErrClosed) {
		t.Fatalf("events after close: %v", err)
	}
}

func TestModelOption(t *testing.T) {
	a := newAdapter(t, map[string]string{"model": "mock/test"})
	startAdapter(t, a)
}

func TestBadModelFailsStart(t *testing.T) {
	a := newAdapter(t, map[string]string{"model": "mock/test"}, "OPENTEAM_PI_BAD_MODEL=1")
	if _, err := a.Start(t.Context(), harness.StartRequest{TaskID: "task_1"}); err == nil {
		t.Fatal("expected a set_model error")
	}
}

func TestBadStopReasonFailsTurn(t *testing.T) {
	a := newAdapter(t, nil, "OPENTEAM_PI_BAD_STOP=1")
	ref := startAdapter(t, a)
	events, err := a.Events(t.Context())
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	msg, err := message.New(message.RoleUser, "hello")
	if err != nil {
		t.Fatalf("message: %v", err)
	}
	if err := a.Send(t.Context(), ref, msg); err == nil {
		t.Fatal("expected a failed turn")
	}
	found := false
drain:
	for {
		select {
		case e := <-events:
			if e.Type == event.AgentError {
				found = true
				break drain
			}
		default:
			break drain
		}
	}
	if !found {
		t.Fatal("expected an agent.error event")
	}
}

func TestNewRejectsInvalidModel(t *testing.T) {
	if _, err := pi.New("pi", harness.Spec{Options: map[string]string{"model": "no-slash"}}, harness.Capabilities{}); err == nil {
		t.Fatal("expected an error for a model without provider/id")
	}
}
