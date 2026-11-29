// Package coordinator assigns work to agents, forwards harness events, and
// records results. Phase 1 exposes a synchronous Execute for one task;
// asynchronous delegation is planned for Phase 2.
package coordinator

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/noah/openteam/internal/core"
	"github.com/noah/openteam/internal/event"
	"github.com/noah/openteam/internal/harness"
	"github.com/noah/openteam/internal/message"
	"github.com/noah/openteam/internal/store"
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

// Coordinator runs tasks and records their outcomes.
type Coordinator struct {
	resolver Resolver
	store    store.Store
	bus      *event.Bus
}

// New creates a coordinator.
func New(resolver Resolver, st store.Store, bus *event.Bus) *Coordinator {
	return &Coordinator{resolver: resolver, store: st, bus: bus}
}

type outcome struct {
	payload event.MessagePayload
	err     error
}

// Execute starts an agent, sends one message, waits for a completion event,
// persists the result, and stops the agent. A harness-level failure is returned
// as a failed Task (with nil error); infrastructure failures return an error.
func (c *Coordinator) Execute(ctx context.Context, req Request) (*core.Task, error) {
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
		return nil, err
	}
	if err := c.store.CreateSession(ctx, sess); err != nil {
		return nil, err
	}

	task := core.NewTask(inst.ID, req.Message.Text)
	if err := task.Assign(); err != nil {
		return nil, err
	}
	if err := c.store.CreateTask(ctx, task); err != nil {
		return nil, err
	}
	c.publish(ctx, tagged(event.New(event.TaskAssigned), inst.ID, sess.ID, task.ID,
		event.MessagePayload{MessageID: req.Message.ID, Text: req.Message.Text}))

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

	ref, err = h.Start(ctx, harness.StartRequest{
		AgentID:      inst.ID,
		SessionID:    sess.ID,
		TaskID:       task.ID,
		Instructions: req.Definition.Instructions,
		Config:       req.Definition.Config,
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

	if err := h.Send(ctx, ref, req.Message); err != nil {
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
	for {
		select {
		case e, ok := <-events:
			if !ok {
				report(outcome{err: errors.New("harness event stream closed")})
				return
			}
			c.publish(ctx, e)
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
		case <-ctx.Done():
			if ctx.Err() != context.Canceled {
				report(outcome{err: ctx.Err()})
			}
			return
		}
	}
}

// fail records a task and instance failure and returns the failed task.
func (c *Coordinator) fail(ctx context.Context, task *core.Task, inst *core.AgentInstance, err error) (*core.Task, error) {
	task.Fail(err)
	_ = c.store.UpdateTask(ctx, task)
	c.publish(ctx, tagged(event.New(event.TaskFailed), inst.ID, inst.SessionID, task.ID,
		event.ErrorPayload{Message: err.Error()}))
	inst.State = core.AgentFailed
	inst.Error = err.Error()
	_ = c.store.UpdateAgentInstance(ctx, inst)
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
