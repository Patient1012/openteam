package opencode_test

import (
	"errors"
	"os"
	"testing"
	"time"

	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/event"
	"github.com/Patient1012/openteam/internal/harness"
	"github.com/Patient1012/openteam/internal/harness/acphost"
	"github.com/Patient1012/openteam/internal/harness/opencode"
	"github.com/Patient1012/openteam/internal/message"
)

func TestMain(m *testing.M) {
	if os.Getenv("OPENTEAM_OPENCODE_HELPER") == "1" {
		acphost.Main()
		return
	}
	os.Exit(m.Run())
}

func newAdapter(t *testing.T, options map[string]string) *opencode.Adapter {
	t.Helper()
	spec := harness.Spec{
		Command: os.Args[0],
		Env:     []string{"OPENTEAM_OPENCODE_HELPER=1"},
		Dir:     t.TempDir(),
		Options: options,
	}
	a, err := opencode.New("opencode", spec, opencode.CapabilitiesFromOptions(options))
	if err != nil {
		t.Fatalf("new adapter: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	return a
}

func startAdapter(t *testing.T, a *opencode.Adapter) harness.SessionRef {
	t.Helper()
	ctx := t.Context()
	ref, err := a.Start(ctx, harness.StartRequest{
		AgentID:      core.ID("agent_1"),
		SessionID:    core.ID("session_1"),
		TaskID:       core.ID("task_1"),
		Instructions: "You are a helpful test agent.",
	})
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	if ref.ID == "" {
		t.Fatal("empty session ref")
	}
	return ref
}

func sendAndRead(t *testing.T, a *opencode.Adapter, ref harness.SessionRef, text string) []event.Event {
	t.Helper()
	ctx := t.Context()
	events, err := a.Events(ctx)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	msg, err := message.New(message.RoleUser, text)
	if err != nil {
		t.Fatalf("message: %v", err)
	}
	if err := a.Send(ctx, ref, msg); err != nil {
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
	ctx := t.Context()
	if _, err := a.Events(ctx); err != harness.ErrNotStarted {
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

	if err := a.Stop(ctx, ref); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if err := a.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	eventsAfter, err := a.Events(ctx)
	if err == nil || !errors.Is(err, harness.ErrClosed) {
		t.Fatalf("events after close: events=%v err=%v", eventsAfter, err)
	}
}

func TestPermissionDeny(t *testing.T) {
	a := newAdapter(t, map[string]string{"permission": "deny"})
	ref := startAdapter(t, a)
	events := sendAndRead(t, a, ref, "hello")
	if got := completedText(t, events); got != "denied: hello" {
		t.Fatalf("unexpected completion text %q", got)
	}
}

func TestBadProtocolVersion(t *testing.T) {
	// Helper mode is selected per process, so a fresh adapter is needed.
	a, err := opencode.New("opencode", harness.Spec{
		Command: os.Args[0],
		Env:     []string{"OPENTEAM_OPENCODE_HELPER=1", "OPENTEAM_ACP_BAD_VERSION=1"},
		Dir:     t.TempDir(),
	}, harness.Capabilities{})
	if err != nil {
		t.Fatalf("new adapter: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })

	ctx := t.Context()
	if _, err := a.Start(ctx, harness.StartRequest{TaskID: "task_1"}); err == nil {
		t.Fatal("expected a protocol version error")
	}
}

func TestBadStopReasonFailsTurn(t *testing.T) {
	a, err := opencode.New("opencode", harness.Spec{
		Command: os.Args[0],
		Env:     []string{"OPENTEAM_OPENCODE_HELPER=1", "OPENTEAM_ACP_BAD_STOP=1"},
		Dir:     t.TempDir(),
	}, harness.Capabilities{})
	if err != nil {
		t.Fatalf("new adapter: %v", err)
	}
	t.Cleanup(func() { _ = a.Close() })
	ref := startAdapter(t, a)

	ctx := t.Context()
	events, err := a.Events(ctx)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	msg, err := message.New(message.RoleUser, "hello")
	if err != nil {
		t.Fatalf("message: %v", err)
	}
	if err := a.Send(ctx, ref, msg); err == nil {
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

func TestNewRejectsInvalidOptions(t *testing.T) {
	if _, err := opencode.New("opencode", harness.Spec{}, harness.Capabilities{}); err == nil {
		t.Fatal("expected an error for a missing command")
	}
	if _, err := opencode.New("opencode", harness.Spec{
		Command: "opencode",
		Options: map[string]string{"permission": "maybe"},
	}, harness.Capabilities{}); err == nil {
		t.Fatal("expected an error for an invalid permission option")
	}
}
