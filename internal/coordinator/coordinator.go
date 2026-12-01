// Package coordinator assigns work to agents, forwards harness events, and
// records results. `Execute` runs one task inline; `Submit` and `Delegate`
// enqueue work for the asynchronous `Run` worker pool.
package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/event"
	"github.com/Patient1012/openteam/internal/harness"
	"github.com/Patient1012/openteam/internal/message"
	"github.com/Patient1012/openteam/internal/store"
)

var (
	// ErrAlreadyRunning indicates that Run was called twice.
	ErrAlreadyRunning = errors.New("coordinator is already running")
	// ErrClosed indicates a submission after Shutdown.
	ErrClosed = errors.New("coordinator is shut down")
	// ErrTaskNotFound indicates an unknown parent task.
	ErrTaskNotFound = errors.New("task not found")
)

// Resolver supplies a harness instance for a configured agent harness name.
type Resolver interface {
	HarnessFor(ctx context.Context, name string) (harness.Harness, error)
}

// Request is one unit of work for the coordinator.
type Request struct {
	Definition core.AgentDefinition
	Message    message.Message
}

// DefinitionResolver supplies an agent definition by ID. It is needed only to
// rebuild tasks recovered from persistent storage after a restart.
type DefinitionResolver interface {
	DefinitionFor(ctx context.Context, id core.ID) (core.AgentDefinition, error)
}

// Option configures a Coordinator.
type Option func(*Coordinator)

// WithDefinitions enables recovery of persisted queued tasks.
func WithDefinitions(resolver DefinitionResolver) Option {
	return func(c *Coordinator) { c.definitions = resolver }
}

// WithMaxConcurrent sets the number of tasks the worker pool may run at once.
func WithMaxConcurrent(n int) Option {
	return func(c *Coordinator) {
		if n > 0 {
			c.maxConcurrent = n
		}
	}
}

// WithRegistry sets the harness registry for testing session management
// and capability inspection.
func WithRegistry(registry *harness.Registry) Option {
	return func(c *Coordinator) { c.registry = registry }
}

// Coordinator runs tasks and records their outcomes.
type Coordinator struct {
	resolver    Resolver
	registry    *harness.Registry
	definitions DefinitionResolver
	store       store.Store
	bus         *event.Bus

	maxConcurrent int

	mu      sync.Mutex
	queue   []*preparedTask
	running map[core.ID]*preparedTask
	notify  chan struct{}
	closed  bool

	// Async lifecycle fields are used by Run/Shutdown.
	started      bool
	runCtx       context.Context
	runCancel    context.CancelFunc
	workersDone  chan struct{}
	shutdownDone chan struct{}
}

// preparedTask holds everything needed to run a task without further lookups.
type preparedTask struct {
	req  Request
	h    harness.Harness
	inst *core.AgentInstance
	sess *core.Session
	task *core.Task
}

type outcome struct {
	payload event.MessagePayload
	err     error
}

// New creates a coordinator. Max concurrency defaults to one worker.
func New(resolver Resolver, st store.Store, bus *event.Bus, opts ...Option) *Coordinator {
	c := &Coordinator{
		resolver:      resolver,
		store:         st,
		bus:           bus,
		maxConcurrent: 1,
		running:       make(map[core.ID]*preparedTask),
		notify:        make(chan struct{}, 1),
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Registry returns the harness registry for testing session management
// and capability inspection.
func (c *Coordinator) Registry() *harness.Registry {
	return c.registry
}

// Execute prepares and runs one task inline. It preserves the Phase 1 API:
// harness-level failures are recorded on the returned task with a nil error;
// infrastructure failures return an error.
func (c *Coordinator) Execute(ctx context.Context, req Request) (*core.Task, error) {
	p, err := c.prepare(ctx, req, "", false)
	if err != nil {
		return nil, err
	}
	return c.runTask(ctx, p)
}

// Submit persists a pending task and enqueues it for Run. It returns before any
// harness process is started.
func (c *Coordinator) Submit(ctx context.Context, req Request) (*core.Task, error) {
	p, err := c.prepare(ctx, req, "", true)
	if err != nil {
		return nil, err
	}
	if err := c.enqueue(p); err != nil {
		_ = p.h.Close()
		return nil, err
	}
	return p.task, nil
}

// Delegate submits a child task linked to an existing parent task. The core
// records the relationship; it does not decide what should be delegated.
func (c *Coordinator) Delegate(ctx context.Context, parentID core.ID, req Request) (*core.Task, error) {
	if parentID.Empty() {
		return nil, errors.New("coordinator: parent task ID is required")
	}
	if _, err := c.store.GetTask(ctx, parentID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrTaskNotFound
		}
		return nil, err
	}
	p, err := c.prepare(ctx, req, parentID, true)
	if err != nil {
		return nil, err
	}
	c.publish(ctx, tagged(event.New(event.TaskDelegated), p.inst.ID, p.sess.ID, p.task.ID,
		event.MessagePayload{Text: string(parentID)}))
	if err := c.enqueue(p); err != nil {
		_ = p.h.Close()
		return nil, err
	}
	return p.task, nil
}

// Status returns the current persisted state of a task.
func (c *Coordinator) Status(ctx context.Context, id core.ID) (*core.Task, error) {
	task, err := c.store.GetTask(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrTaskNotFound
	}
	return task, err
}

// prepare validates a request, creates and persists an instance, session, and
// pending task, and resolves the harness. No process is started here.
func (c *Coordinator) prepare(ctx context.Context, req Request, parentID core.ID, queued bool) (*preparedTask, error) {
	c.mu.Lock()
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return nil, ErrClosed
	}
	if err := req.Definition.Validate(); err != nil {
		return nil, err
	}
	if req.Message.Text == "" {
		return nil, errors.New("coordinator: message text is required")
	}
	h, err := c.resolver.HarnessFor(ctx, req.Definition.Harness)
	if err != nil {
		return nil, fmt.Errorf("coordinator: resolve harness: %w", err)
	}

	inst := core.NewAgentInstance(req.Definition, core.NewID("session"))
	sess := core.NewSession(inst.ID, req.Definition.Harness)
	sess.ID = inst.SessionID
	if err := c.store.CreateAgentInstance(ctx, inst); err != nil {
		_ = h.Close()
		return nil, err
	}
	if err := c.store.CreateSession(ctx, sess); err != nil {
		_ = h.Close()
		return nil, err
	}

	task := core.NewChildTask(inst.ID, parentID, req.Message.Text)
	if err := c.store.CreateTask(ctx, task); err != nil {
		_ = h.Close()
		return nil, err
	}
	if queued {
		c.publish(ctx, tagged(event.New(event.TaskQueued), inst.ID, sess.ID, task.ID,
			event.MessagePayload{MessageID: req.Message.ID, Text: req.Message.Text}))
	}
	return &preparedTask{req: req, h: h, inst: inst, sess: sess, task: task}, nil
}

func (c *Coordinator) enqueue(p *preparedTask) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClosed
	}
	c.queue = append(c.queue, p)
	c.mu.Unlock()
	select {
	case c.notify <- struct{}{}:
	default:
	}
	return nil
}

func (c *Coordinator) take() *preparedTask {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.queue) == 0 {
		return nil
	}
	p := c.queue[0]
	c.queue = c.queue[1:]
	c.running[p.task.ID] = p
	return p
}

func (c *Coordinator) finish(p *preparedTask) {
	c.mu.Lock()
	delete(c.running, p.task.ID)
	c.mu.Unlock()
}

func (c *Coordinator) hasTask(id core.ID) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.running[id]; ok {
		return true
	}
	for _, p := range c.queue {
		if p.task.ID == id {
			return true
		}
	}
	return false
}

// Run starts the worker pool and blocks until Shutdown or ctx cancellation.
// Persisted queued tasks are recovered before workers start.
func (c *Coordinator) Run(ctx context.Context) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return ErrClosed
	}
	if c.started {
		c.mu.Unlock()
		return ErrAlreadyRunning
	}
	c.started = true
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel() // also satisfies vet on early returns
	c.runCtx = runCtx
	c.runCancel = cancel
	c.workersDone = make(chan struct{})
	c.shutdownDone = make(chan struct{})
	c.mu.Unlock()

	c.recover(ctx)

	var wg sync.WaitGroup
	for i := 0; i < c.maxConcurrent; i++ {
		wg.Add(1)
		go c.worker(runCtx, &wg)
	}
	go func() {
		wg.Wait()
		close(c.workersDone)
	}()

	<-runCtx.Done()
	cancel()
	<-c.workersDone

	c.mu.Lock()
	c.started = false
	c.mu.Unlock()
	close(c.shutdownDone)
	return nil
}

// Shutdown stops accepting work, cancels in-flight tasks, and waits for the
// worker pool. Its ctx bounds how long the caller waits.
func (c *Coordinator) Shutdown(ctx context.Context) error {
	c.mu.Lock()
	c.closed = true
	started := c.started
	cancel := c.runCancel
	shutdownDone := c.shutdownDone
	c.mu.Unlock()

	if started && cancel != nil {
		cancel()
	}
	if shutdownDone != nil {
		select {
		case <-shutdownDone:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (c *Coordinator) worker(ctx context.Context, wg *sync.WaitGroup) {
	defer wg.Done()
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		p := c.take()
		if p == nil {
			select {
			case <-c.notify:
			case <-ctx.Done():
				return
			}
			continue
		}
		_, _ = c.runTask(ctx, p)
		c.finish(p)
	}
}

// recover requeues tasks that were persisted before a restart. An assigned
// task is reset to pending because no live worker can still own it.
func (c *Coordinator) recover(ctx context.Context) {
	if c.definitions == nil {
		return
	}
	tasks, err := c.store.ListQueuedTasks(ctx)
	if err != nil {
		c.publish(ctx, event.New(event.AgentError))
		return
	}
	for i := range tasks {
		stored := tasks[i]
		if c.hasTask(stored.ID) {
			continue
		}
		if stored.State == core.TaskAssigned {
			stored.State = core.TaskPending
			_ = c.store.UpdateTask(ctx, &stored)
		}
		p, err := c.rebuild(ctx, &stored)
		if err != nil {
			e := event.New(event.AgentError)
			e.TaskID = stored.ID
			e.Payload = event.ErrorPayload{Message: "recover task: " + err.Error()}
			c.publish(ctx, e)
			continue
		}
		if err := c.enqueue(p); err != nil {
			_ = p.h.Close()
			return
		}
		c.publish(ctx, tagged(event.New(event.TaskQueued), p.inst.ID, p.sess.ID, p.task.ID,
			event.MessagePayload{Text: p.task.Description}))
	}
}

func (c *Coordinator) rebuild(ctx context.Context, task *core.Task) (*preparedTask, error) {
	inst, err := c.store.GetAgentInstance(ctx, task.AgentID)
	if err != nil {
		return nil, err
	}
	def, err := c.definitions.DefinitionFor(ctx, inst.DefinitionID)
	if err != nil {
		return nil, err
	}
	sessions, err := c.store.ListSessions(ctx, inst.ID)
	if err != nil || len(sessions) == 0 {
		if err == nil {
			err = errors.New("no session for instance")
		}
		return nil, err
	}
	h, err := c.resolver.HarnessFor(ctx, def.Harness)
	if err != nil {
		return nil, err
	}
	msg := message.Message{
		ID:        core.NewID("message"),
		Role:      message.RoleUser,
		Text:      task.Description,
		CreatedAt: task.CreatedAt,
	}
	return &preparedTask{
		req:  Request{Definition: def, Message: msg},
		h:    h,
		inst: inst,
		sess: &sessions[0],
		task: task,
	}, nil
}

// runTask starts the harness, sends the message, waits for completion, persists
// the result, and stops the harness. It is shared by Execute and Run.
func (c *Coordinator) runTask(ctx context.Context, p *preparedTask) (*core.Task, error) {
	task, inst, sess, h := p.task, p.inst, p.sess, p.h

	if err := task.Assign(); err != nil {
		return c.fail(ctx, task, inst, err)
	}
	_ = c.store.UpdateTask(ctx, task)
	c.publish(ctx, tagged(event.New(event.TaskAssigned), inst.ID, sess.ID, task.ID,
		event.MessagePayload{MessageID: p.req.Message.ID, Text: p.req.Message.Text}))

	pumpCancel := &canceller{}
	defer pumpCancel.cancel()

	var ref harness.SessionRef
	var started bool
	var pumpDone chan struct{}
	defer func() {
		stopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if started {
			if stopErr := h.Stop(stopCtx, ref); stopErr != nil {
				c.publish(stopCtx, tagged(event.New(event.AgentError), inst.ID, sess.ID, task.ID,
					event.ErrorPayload{Message: "stop: " + stopErr.Error()}))
			}
		}
		if closeErr := h.Close(); closeErr != nil {
			c.publish(stopCtx, tagged(event.New(event.AgentError), inst.ID, sess.ID, task.ID,
				event.ErrorPayload{Message: "close: " + closeErr.Error()}))
		}
		if pumpDone != nil {
			select {
			case <-pumpDone:
			case <-time.After(time.Second):
			}
		}
		now := time.Now().UTC()
		inst.StoppedAt = &now
		if inst.State != core.AgentFailed {
			inst.State = core.AgentStopped
		}
		_ = c.store.UpdateAgentInstance(stopCtx, inst)
	}()

	ref, err := h.Start(ctx, harness.StartRequest{
		AgentID:      inst.ID,
		SessionID:    sess.ID,
		TaskID:       task.ID,
		Instructions: p.req.Definition.Instructions,
		Config:       p.req.Definition.Config,
	})
	if err != nil {
		return c.fail(ctx, task, inst, fmt.Errorf("start harness: %w", err))
	}
	started = true
	sess.ExternalRef = ref.ID
	_ = c.store.UpdateSession(ctx, sess)

	now := time.Now().UTC()
	inst.State = core.AgentRunning
	inst.StartedAt = &now
	_ = c.store.UpdateAgentInstance(ctx, inst)

	events, err := h.Events(ctx)
	if err != nil {
		return c.fail(ctx, task, inst, fmt.Errorf("subscribe to harness events: %w", err))
	}

	pumpCtx, cancel := context.WithCancel(ctx)
	pumpCancel.fn = cancel
	pumpDone = make(chan struct{})
	results := make(chan outcome, 1)
	go c.pump(pumpCtx, events, inst.ID, sess.ID, task.ID, results, pumpDone)

	if err := h.Send(ctx, ref, p.req.Message); err != nil {
		return c.fail(ctx, task, inst, fmt.Errorf("send message: %w", err))
	}

	var result outcome
	select {
	case result = <-results:
	case <-pumpDone:
		result = outcome{err: errors.New("harness event stream closed before completion")}
	case <-ctx.Done():
		result = outcome{err: ctx.Err()}
	}

	if result.err != nil {
		return c.fail(ctx, task, inst, result.err)
	}
	if err := task.Complete(result.payload.Text); err != nil {
		return c.fail(ctx, task, inst, err)
	}
	_ = c.store.UpdateTask(ctx, task)
	c.publish(ctx, tagged(event.New(event.TaskCompleted), inst.ID, sess.ID, task.ID, result.payload))
	return task, nil
}

// pump forwards harness events to the bus and reports the first task result or
// error. It exits when the adapter closes its channel or its context ends.
func (c *Coordinator) pump(ctx context.Context, events <-chan event.Event, agentID, sessionID, taskID core.ID, results chan outcome, done chan struct{}) {
	defer close(done)
	reported := false
	report := func(o outcome) {
		if !reported {
			reported = true
			select {
			case results <- o:
			default:
			}
		}
	}
	// msgMap correlates MessagePayload.MessageID to the store row ID so that
	// streaming updates (MessageUpdated) can update the same stored message.
	msgMap := make(map[core.ID]core.ID)
	persist := func(e event.Event) {
		persistCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		switch e.Type {
		case event.MessageStarted:
			p, _ := e.Payload.(event.MessagePayload)
			msg := &store.Message{
				ID:          core.NewID("message"),
				TaskID:      taskID,
				ExternalRef: p.MessageID,
				Role:        string(message.RoleUser),
				Text:        p.Text,
				CreatedAt:   e.At,
			}
			if err := c.store.CreateMessage(persistCtx, msg); err != nil {
				return
			}
			msgMap[p.MessageID] = msg.ID
		case event.MessageUpdated:
			p, _ := e.Payload.(event.MessagePayload)
			msgID, ok := msgMap[p.MessageID]
			if !ok {
				msg := &store.Message{
					ID:          core.NewID("message"),
					TaskID:      taskID,
					ExternalRef: p.MessageID,
					Role:        string(message.RoleAgent),
					Text:        p.Text,
					Streaming:   true,
					CreatedAt:   e.At,
				}
				if err := c.store.CreateMessage(persistCtx, msg); err != nil {
					return
				}
				msgMap[p.MessageID] = msg.ID
			} else {
				msg := &store.Message{
					ID:          msgID,
					TaskID:      taskID,
					ExternalRef: p.MessageID,
					Role:        string(message.RoleAgent),
					Text:        p.Text,
					Streaming:   true,
					CreatedAt:   e.At,
				}
				if err := c.store.UpdateMessage(persistCtx, msg); err != nil {
					return
				}
			}
		case event.MessageCompleted:
			p, _ := e.Payload.(event.MessagePayload)
			msgID, ok := msgMap[p.MessageID]
			if !ok {
				msg := &store.Message{
					ID:          core.NewID("message"),
					TaskID:      taskID,
					ExternalRef: p.MessageID,
					Role:        string(message.RoleAgent),
					Text:        p.Text,
					Streaming:   false,
					CreatedAt:   e.At,
				}
				if err := c.store.CreateMessage(persistCtx, msg); err != nil {
					return
				}
				msgMap[p.MessageID] = msg.ID
			} else {
				msg := &store.Message{
					ID:          msgID,
					TaskID:      taskID,
					ExternalRef: p.MessageID,
					Role:        string(message.RoleAgent),
					Text:        p.Text,
					Streaming:   false,
					CreatedAt:   e.At,
				}
				if err := c.store.UpdateMessage(persistCtx, msg); err != nil {
					return
				}
			}
		case event.ToolStarted:
			p, _ := e.Payload.(event.ToolPayload)
			msg := &store.Message{
				ID:        core.NewID("message"),
				TaskID:    taskID,
				Role:      string(message.RoleTool),
				ToolName:  p.Name,
				ToolInput: p.Input,
				CreatedAt: e.At,
			}
			if err := c.store.CreateMessage(persistCtx, msg); err != nil {
				return
			}
		case event.ToolCompleted:
			p, _ := e.Payload.(event.ToolPayload)
			msgs, err := c.store.ListMessages(persistCtx, taskID)
			if err != nil {
				return
			}
			for i := len(msgs) - 1; i >= 0; i-- {
				if msgs[i].Role == string(message.RoleTool) &&
					msgs[i].ToolName == p.Name &&
					msgs[i].ToolOutput == "" {
					msgs[i].ToolOutput = p.Output
					msgs[i].Text = p.Output
					msgs[i].Streaming = false
					msgs[i].CreatedAt = e.At
					if err := c.store.UpdateMessage(persistCtx, &msgs[i]); err != nil {
						return
					}
					break
				}
			}
		case event.AgentError:
			p, _ := e.Payload.(event.ErrorPayload)
			msg := &store.Message{
				ID:        core.NewID("message"),
				TaskID:    taskID,
				Role:      string(message.RoleError),
				Text:      p.Message,
				CreatedAt: e.At,
			}
			if err := c.store.CreateMessage(persistCtx, msg); err != nil {
				return
			}
		case event.TaskFailed:
			p, _ := e.Payload.(event.ErrorPayload)
			msg := &store.Message{
				ID:        core.NewID("message"),
				TaskID:    taskID,
				Role:      string(message.RoleError),
				Text:      fmt.Sprintf("task failed: %s", p.Message),
				CreatedAt: e.At,
			}
			if err := c.store.CreateMessage(persistCtx, msg); err != nil {
				return
			}
		}
	}
	for {
		select {
		case e, ok := <-events:
			if !ok {
				report(outcome{err: errors.New("harness event stream closed")})
				return
			}
			e.FromHarness = true
			if !e.OnBus {
				c.publish(ctx, e)
			}
			if e.TaskID != taskID {
				continue
			}
			switch e.Type {
			case event.MessageCompleted:
				var payload event.MessagePayload
				if p, ok := e.Payload.(event.MessagePayload); ok {
					payload = p
				} else if raw, err := json.Marshal(e.Payload); err == nil {
					_ = json.Unmarshal(raw, &payload)
				}
				report(outcome{payload: payload})
			case event.AgentError, event.ProcessExited:
				messageText := "harness error"
				if p, ok := e.Payload.(event.ErrorPayload); ok && p.Message != "" {
					messageText = p.Message
				}
				report(outcome{err: errors.New(messageText)})
			}
			persist(e)
		case <-ctx.Done():
			if ctx.Err() != context.Canceled {
				report(outcome{err: ctx.Err()})
			}
			return
		}
	}
}

// fail records a task and instance failure and returns the failed task.
func (c *Coordinator) fail(_ context.Context, task *core.Task, inst *core.AgentInstance, err error) (*core.Task, error) {
	task.Fail(err)
	// Failure must be recorded even when the cause was cancellation of ctx.
	persistCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = c.store.UpdateTask(persistCtx, task)
	c.publish(persistCtx, tagged(event.New(event.TaskFailed), inst.ID, inst.SessionID, task.ID,
		event.ErrorPayload{Message: err.Error()}))
	inst.State = core.AgentFailed
	inst.Error = err.Error()
	_ = c.store.UpdateAgentInstance(persistCtx, inst)
	return task, nil
}

func (c *Coordinator) publish(ctx context.Context, e event.Event) {
	_ = c.bus.Publish(ctx, e)
}

// canceller defers cancellation until after the cleanup defer has stopped the
// harness and drained its events.
type canceller struct {
	fn context.CancelFunc
}

func (c *canceller) cancel() {
	if c.fn != nil {
		c.fn()
	}
}

func tagged(e event.Event, agentID, sessionID, taskID core.ID, payload any) event.Event {
	e.AgentID = agentID
	e.SessionID = sessionID
	e.TaskID = taskID
	e.Payload = payload
	return e
}
