package coordinator_test

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Patient1012/openteam/internal/coordinator"
	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/event"
	"github.com/Patient1012/openteam/internal/harness"
	"github.com/Patient1012/openteam/internal/message"
	"github.com/Patient1012/openteam/internal/store"
)

type stubHarness struct {
	mu      sync.Mutex
	events  chan event.Event
	started bool
	closed  bool
	lastReq harness.StartRequest

	onStart func(context.Context, harness.StartRequest) error
	onSend  func(context.Context, message.Message) error
}

func newStubHarness() *stubHarness {
	return &stubHarness{events: make(chan event.Event, 32)}
}

func (s *stubHarness) Name() string                                       { return "stub" }
func (s *stubHarness) Capabilities() harness.Capabilities                 { return harness.Capabilities{} }
func (s *stubHarness) Events(context.Context) (<-chan event.Event, error) { return s.events, nil }

func (s *stubHarness) Start(ctx context.Context, req harness.StartRequest) (harness.SessionRef, error) {
	s.mu.Lock()
	s.lastReq = req
	s.started = true
	s.mu.Unlock()
	if s.onStart != nil {
		if err := s.onStart(ctx, req); err != nil {
			return harness.SessionRef{}, err
		}
	}
	e := event.New(event.AgentStarted)
	e.AgentID, e.SessionID, e.TaskID = req.AgentID, req.SessionID, req.TaskID
	s.events <- e
	return harness.SessionRef{ID: "stub-session"}, nil
}

func (s *stubHarness) Send(ctx context.Context, _ harness.SessionRef, msg message.Message) error {
	if s.onSend != nil {
		return s.onSend(ctx, msg)
	}
	s.emit(event.MessageCompleted, event.MessagePayload{MessageID: msg.ID, Text: "echo: " + msg.Text})
	return nil
}

func (s *stubHarness) Stop(context.Context, harness.SessionRef) error {
	s.emit(event.AgentStopped, event.ErrorPayload{})
	return nil
}

func (s *stubHarness) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	close(s.events)
	return nil
}

func (s *stubHarness) emit(t event.Type, payload any) {
	s.mu.Lock()
	req := s.lastReq
	s.mu.Unlock()
	e := event.New(t)
	e.AgentID, e.SessionID, e.TaskID = req.AgentID, req.SessionID, req.TaskID
	e.Payload = payload
	select {
	case s.events <- e:
	default:
	}
}

func (s *stubHarness) wasStarted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.started
}

type stubResolver struct {
	mu          sync.Mutex
	makeHarness func() *stubHarness
	created     []*stubHarness
}

func (r *stubResolver) HarnessFor(context.Context, string) (harness.Harness, error) {
	h := r.makeHarness()
	r.mu.Lock()
	r.created = append(r.created, h)
	r.mu.Unlock()
	return h, nil
}

func (r *stubResolver) harnesses() []*stubHarness {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*stubHarness(nil), r.created...)
}

func newTestCoordinator(t *testing.T, resolver *stubResolver, opts ...coordinator.Option) (*coordinator.Coordinator, *store.SQLite, *event.Bus) {
	t.Helper()
	st, err := store.OpenSQLite(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	bus := event.NewBus()
	coord := coordinator.New(resolver, st, bus, opts...)
	t.Cleanup(func() {
		bus.Close()
		_ = st.Close()
	})
	return coord, st, bus
}

func testRequest(text string) coordinator.Request {
	msg, _ := message.New(message.RoleUser, text)
	return coordinator.Request{
		Definition: core.AgentDefinition{ID: core.ID("assistant"), Name: "assistant", Harness: "stub"},
		Message:    msg,
	}
}

func waitForEvent(t *testing.T, sub *event.Subscription, want event.Type) event.Event {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case e := <-sub.C():
			if e.Type == want {
				return e
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %q", want)
		}
	}
}

func TestSubmitPersistsPendingTaskWithoutStartingHarness(t *testing.T) {
	ctx := context.Background()
	resolver := &stubResolver{makeHarness: newStubHarness}
	coord, st, bus := newTestCoordinator(t, resolver)
	sub := bus.Subscribe(16)
	defer sub.Cancel()

	task, err := coord.Submit(ctx, testRequest("hello"))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	if task.State != core.TaskPending {
		t.Fatalf("unexpected state %q", task.State)
	}
	stored, err := st.GetTask(ctx, task.ID)
	if err != nil || stored.State != core.TaskPending {
		t.Fatalf("task not persisted: %+v err=%v", stored, err)
	}
	if _, err := st.GetAgentInstance(ctx, task.AgentID); err != nil {
		t.Fatalf("instance not persisted: %v", err)
	}
	if got := waitForEvent(t, sub, event.TaskQueued); got.TaskID != task.ID {
		t.Fatalf("queued event has wrong task ID: %q", got.TaskID)
	}
	for _, h := range resolver.harnesses() {
		if h.wasStarted() {
			t.Fatal("harness started before Run")
		}
	}
}

func TestDelegateRecordsParent(t *testing.T) {
	ctx := context.Background()
	resolver := &stubResolver{makeHarness: newStubHarness}
	coord, st, bus := newTestCoordinator(t, resolver)
	sub := bus.Subscribe(16)
	defer sub.Cancel()

	parent, err := coord.Submit(ctx, testRequest("parent"))
	if err != nil {
		t.Fatalf("submit parent: %v", err)
	}
	child, err := coord.Delegate(ctx, parent.ID, testRequest("child"))
	if err != nil {
		t.Fatalf("delegate: %v", err)
	}
	stored, err := st.GetTask(ctx, child.ID)
	if err != nil || stored.ParentID != parent.ID {
		t.Fatalf("parent not persisted: %+v err=%v", stored, err)
	}
	delegated := waitForEvent(t, sub, event.TaskDelegated)
	if delegated.TaskID != child.ID || delegated.Payload.(event.MessagePayload).Text != string(parent.ID) {
		t.Fatalf("unexpected delegated event: %+v", delegated)
	}
	if _, err := coord.Delegate(ctx, core.ID("missing"), testRequest("orphan")); !errors.Is(err, coordinator.ErrTaskNotFound) {
		t.Fatalf("delegate with missing parent: %v", err)
	}
}

func TestExecuteStillRunsInline(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resolver := &stubResolver{makeHarness: newStubHarness}
	coord, _, _ := newTestCoordinator(t, resolver)

	task, err := coord.Execute(ctx, testRequest("hello"))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if task.State != core.TaskCompleted || task.Result != "echo: hello" {
		t.Fatalf("unexpected task: %+v", task)
	}
}

func TestRunExecutesQueuedTasksConcurrently(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resolver := &stubResolver{makeHarness: newStubHarness}
	coord, st, bus := newTestCoordinator(t, resolver, coordinator.WithMaxConcurrent(2))
	sub := bus.Subscribe(32)
	defer sub.Cancel()

	var started int32
	gate := make(chan struct{})
	resolver.makeHarness = func() *stubHarness {
		h := newStubHarness()
		h.onStart = func(context.Context, harness.StartRequest) error {
			if atomic.AddInt32(&started, 1) == 2 {
				close(gate)
			}
			select {
			case <-gate:
				return nil
			case <-time.After(2 * time.Second):
				return errors.New("workers did not run concurrently")
			}
		}
		return h
	}

	first, err := coord.Submit(ctx, testRequest("one"))
	if err != nil {
		t.Fatalf("submit first: %v", err)
	}
	second, err := coord.Submit(ctx, testRequest("two"))
	if err != nil {
		t.Fatalf("submit second: %v", err)
	}
	runDone := make(chan error, 1)
	go func() { runDone <- coord.Run(ctx) }()

	waitForTaskState(t, ctx, st, first.ID, core.TaskCompleted)
	waitForTaskState(t, ctx, st, second.ID, core.TaskCompleted)
	waitForEventCount(t, sub, event.TaskCompleted, 2)

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutdownCancel()
	if err := coord.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not exit after shutdown")
	}
}

func TestRunRecordsAsyncFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	resolver := &stubResolver{makeHarness: func() *stubHarness {
		h := newStubHarness()
		h.onSend = func(context.Context, message.Message) error { return errors.New("send failed") }
		return h
	}}
	coord, st, _ := newTestCoordinator(t, resolver)
	task, err := coord.Submit(ctx, testRequest("hello"))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	runDone := make(chan error, 1)
	go func() { runDone <- coord.Run(ctx) }()

	waitForTaskState(t, ctx, st, task.ID, core.TaskFailed)
	if err := coord.Shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	<-runDone
}

func TestRunRecoversPersistedPendingTask(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	path := filepath.Join(t.TempDir(), "recovery.db")
	st, err := store.OpenSQLite(path)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	defs := stubDefinitions{
		core.ID("assistant"): {
			ID: core.ID("assistant"), Name: "assistant", Harness: "stub", Instructions: "recover me",
		},
	}
	firstResolver := &stubResolver{makeHarness: newStubHarness}
	firstCoord := coordinator.New(firstResolver, st, event.NewBus())
	task, err := firstCoord.Submit(ctx, testRequest("recover"))
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	for _, h := range firstResolver.harnesses() {
		_ = h.Close()
	}

	secondResolver := &stubResolver{makeHarness: newStubHarness}
	bus := event.NewBus()
	secondCoord := coordinator.New(secondResolver, st, bus, coordinator.WithDefinitions(defs))
	runDone := make(chan error, 1)
	go func() { runDone <- secondCoord.Run(ctx) }()

	completed := waitForTaskState(t, ctx, st, task.ID, core.TaskCompleted)
	if completed.Result != "echo: recover" {
		t.Fatalf("unexpected recovered result %q", completed.Result)
	}
	if err := secondCoord.Shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	<-runDone
}

func TestShutdownCancelsRunningTaskAndRejectsNewWork(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	resolver := &stubResolver{makeHarness: newStubHarness}
	coord, st, _ := newTestCoordinator(t, resolver)
	started := make(chan struct{}, 1)
	resolver.makeHarness = func() *stubHarness {
		h := newStubHarness()
		h.onStart = func(startCtx context.Context, _ harness.StartRequest) error {
			select {
			case started <- struct{}{}:
			default:
			}
			<-startCtx.Done()
			return startCtx.Err()
		}
		return h
	}

	running, err := coord.Submit(ctx, testRequest("running"))
	if err != nil {
		t.Fatalf("submit running: %v", err)
	}
	queued, err := coord.Submit(ctx, testRequest("queued"))
	if err != nil {
		t.Fatalf("submit queued: %v", err)
	}
	runDone := make(chan error, 1)
	go func() { runDone <- coord.Run(ctx) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("first task did not start")
	}

	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer shutdownCancel()
	if err := coord.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	select {
	case err := <-runDone:
		if err != nil {
			t.Fatalf("run: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Run did not exit after shutdown")
	}

	failed := waitForTaskState(t, ctx, st, running.ID, core.TaskFailed)
	if failed.Error == "" {
		t.Fatal("cancelled task has no error")
	}
	pending := waitForTaskState(t, ctx, st, queued.ID, core.TaskPending)
	if pending.State != core.TaskPending {
		t.Fatalf("queued task was executed during shutdown: %+v", pending)
	}
	if _, err := coord.Submit(ctx, testRequest("late")); !errors.Is(err, coordinator.ErrClosed) {
		t.Fatalf("submit after shutdown: %v", err)
	}
}

func TestRunTwiceAndExecuteAfterShutdown(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resolver := &stubResolver{makeHarness: newStubHarness}
	coord, _, _ := newTestCoordinator(t, resolver)
	runDone := make(chan error, 1)
	go func() { runDone <- coord.Run(ctx) }()
	time.Sleep(20 * time.Millisecond)
	if err := coord.Run(ctx); !errors.Is(err, coordinator.ErrAlreadyRunning) {
		t.Fatalf("second Run: %v", err)
	}
	if err := coord.Shutdown(context.Background()); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	<-runDone
	if _, err := coord.Execute(ctx, testRequest("late")); !errors.Is(err, coordinator.ErrClosed) {
		t.Fatalf("Execute after shutdown: %v", err)
	}
}

type stubDefinitions map[core.ID]core.AgentDefinition

func (d stubDefinitions) DefinitionFor(_ context.Context, id core.ID) (core.AgentDefinition, error) {
	def, ok := d[id]
	if !ok {
		return core.AgentDefinition{}, coordinator.ErrTaskNotFound
	}
	return def, nil
}

func waitForTaskState(t *testing.T, ctx context.Context, st store.Store, id core.ID, want core.TaskState) *core.Task {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		task, err := st.GetTask(ctx, id)
		if err == nil && task.State == want {
			return task
		}
		select {
		case <-ctx.Done():
			t.Fatalf("context ended before task %q reached %q: %v", id, want, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	t.Fatalf("task %q did not reach %q", id, want)
	return nil
}

func waitForEventCount(t *testing.T, sub *event.Subscription, typ event.Type, want int) {
	t.Helper()
	count := 0
	deadline := time.After(2 * time.Second)
	for count < want {
		select {
		case e := <-sub.C():
			if e.Type == typ {
				count++
			}
		case <-deadline:
			t.Fatalf("got %d %q events, wanted %d", count, typ, want)
		}
	}
}

func TestExecuteRecordsHarnessFailure(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	resolver := &stubResolver{makeHarness: func() *stubHarness {
		h := newStubHarness()
		h.onSend = func(context.Context, message.Message) error {
			return errors.New("harness exploded")
		}
		return h
	}}
	coord, st, _ := newTestCoordinator(t, resolver)

	task, err := coord.Execute(ctx, testRequest("hello"))
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	if task.State != core.TaskFailed {
		t.Fatalf("expected failed task, got %+v", task)
	}
	stored, err := st.GetTask(ctx, task.ID)
	if err != nil || stored.State != core.TaskFailed {
		t.Fatalf("failure not persisted: %+v err=%v", stored, err)
	}
}
