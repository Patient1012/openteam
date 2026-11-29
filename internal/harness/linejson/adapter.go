package linejson

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Patient1012/openteam/internal/event"
	"github.com/Patient1012/openteam/internal/harness"
	"github.com/Patient1012/openteam/internal/message"
	"github.com/Patient1012/openteam/internal/process"
)

// Adapter drives a harness process that speaks the linejson protocol. One
// adapter owns one local process and one session in Phase 1.
type Adapter struct {
	name string
	spec harness.Spec
	caps harness.Capabilities

	mu       sync.Mutex
	proc     *process.Process
	pumpCtx  context.Context
	cancel   context.CancelFunc
	pumpDone chan struct{}
	pending  map[string]chan Frame
	nextID   atomic.Uint64
	started  bool
	closed   bool
	session  harness.SessionRef

	done      chan struct{}
	events    chan event.Event
	closeOnce sync.Once
	stopOnce  sync.Once
	stopErr   error
}

// New creates an adapter without starting a process.
func New(name string, spec harness.Spec, caps harness.Capabilities) *Adapter {
	return &Adapter{
		name:    name,
		spec:    spec,
		caps:    caps,
		pending: make(map[string]chan Frame),
		done:    make(chan struct{}),
		events:  make(chan event.Event, 128),
	}
}

// Name implements harness.Harness.
func (a *Adapter) Name() string { return a.name }

// Capabilities implements harness.Harness.
func (a *Adapter) Capabilities() harness.Capabilities { return a.caps }

// Start launches the process and begins its "start" request.
func (a *Adapter) Start(ctx context.Context, req harness.StartRequest) (harness.SessionRef, error) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return harness.SessionRef{}, harness.ErrClosed
	}
	if a.started {
		a.mu.Unlock()
		return harness.SessionRef{}, errors.New("linejson: adapter already started")
	}
	proc, err := process.Start(process.Config{
		Command:     a.spec.Command,
		Args:        a.spec.Args,
		Env:         a.spec.Env,
		Dir:         a.spec.Dir,
		StopTimeout: 2 * time.Second,
	})
	if err != nil {
		a.mu.Unlock()
		return harness.SessionRef{}, err
	}
	pumpCtx, cancel := context.WithCancel(context.Background())
	a.proc = proc
	a.pumpCtx = pumpCtx
	a.cancel = cancel
	a.pumpDone = make(chan struct{})
	a.started = true
	a.mu.Unlock()

	go a.pump(pumpCtx)
	go a.watchContext(ctx, proc)

	result, err := a.call(ctx, "start", StartParams{
		AgentID:      req.AgentID,
		SessionID:    req.SessionID,
		TaskID:       req.TaskID,
		Instructions: req.Instructions,
		Config:       req.Config,
	})
	if err != nil {
		_ = a.Stop(context.Background(), harness.SessionRef{})
		return harness.SessionRef{}, err
	}
	var started StartResult
	if len(result.Result) > 0 {
		if err := json.Unmarshal(result.Result, &started); err != nil {
			_ = a.Stop(context.Background(), harness.SessionRef{})
			return harness.SessionRef{}, fmt.Errorf("linejson: decode start result: %w", err)
		}
	}
	if started.SessionRef == "" {
		started.SessionRef = string(req.SessionID)
	}
	a.mu.Lock()
	a.session = harness.SessionRef{ID: started.SessionRef}
	a.mu.Unlock()
	return a.session, nil
}

// Send implements harness.Harness.
func (a *Adapter) Send(ctx context.Context, _ harness.SessionRef, msg message.Message) error {
	if err := a.ensureStarted(); err != nil {
		return err
	}
	_, err := a.call(ctx, "send", SendParams{
		MessageID: msg.ID,
		Text:      msg.Text,
		Role:      string(msg.Role),
	})
	return err
}

// Stop asks the process to stop, then terminates it if needed. It is idempotent.
func (a *Adapter) Stop(ctx context.Context, _ harness.SessionRef) error {
	a.stopOnce.Do(func() {
		a.mu.Lock()
		proc := a.proc
		started := a.started
		a.mu.Unlock()
		if started && proc != nil {
			callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			_, err := a.call(callCtx, "stop", struct{}{})
			cancel()
			if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
				a.stopErr = err
			}
			_ = proc.Stop(time.Second)
		}
	})
	return a.stopErr
}

// Events implements harness.Harness.
func (a *Adapter) Events(_ context.Context) (<-chan event.Event, error) {
	if err := a.ensureStarted(); err != nil {
		return nil, err
	}
	return a.events, nil
}

// Close terminates the process (if still running) and closes the event stream.
func (a *Adapter) Close() error {
	a.closeOnce.Do(func() {
		_ = a.Stop(context.Background(), harness.SessionRef{})

		a.mu.Lock()
		a.closed = true
		proc := a.proc
		pumpDone := a.pumpDone
		cancel := a.cancel
		a.mu.Unlock()

		close(a.done)
		if cancel != nil {
			cancel()
		}
		if proc != nil {
			_ = proc.Kill()
		}
		if pumpDone != nil {
			select {
			case <-pumpDone:
			case <-time.After(time.Second):
			}
		}
	})
	return nil
}

func (a *Adapter) ensureStarted() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return harness.ErrClosed
	}
	if !a.started {
		return harness.ErrNotStarted
	}
	return nil
}

// watchContext stops the process when the context passed to Start is cancelled.
func (a *Adapter) watchContext(ctx context.Context, proc *process.Process) {
	select {
	case <-ctx.Done():
		_ = proc.Stop(time.Second)
	case <-a.done:
	}
}

// call sends a request and waits for its matching response frame.
func (a *Adapter) call(ctx context.Context, method string, params any) (Frame, error) {
	id := strconv.FormatUint(a.nextID.Add(1), 10)
	ch := make(chan Frame, 1)

	a.mu.Lock()
	proc := a.proc
	if a.closed || proc == nil {
		a.mu.Unlock()
		return Frame{}, harness.ErrClosed
	}
	a.pending[id] = ch
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.pending, id)
		a.mu.Unlock()
	}()

	raw, err := json.Marshal(params)
	if err != nil {
		return Frame{}, fmt.Errorf("linejson: marshal params: %w", err)
	}
	if err := proc.WriteLine(string(MustPayload(Frame{
		Type:   TypeRequest,
		ID:     id,
		Method: method,
		Params: raw,
	}))); err != nil {
		return Frame{}, err
	}

	select {
	case frame := <-ch:
		if frame.Error != nil {
			return Frame{}, errors.New(frame.Error.Message)
		}
		return frame, nil
	case <-ctx.Done():
		return Frame{}, ctx.Err()
	case <-a.done:
		return Frame{}, harness.ErrClosed
	}
}

// pump reads frames from the process and routes responses/events. It is the
// sole owner of the events channel and closes it when it exits.
func (a *Adapter) pump(ctx context.Context) {
	a.mu.Lock()
	lines := a.proc.Lines(ctx)
	a.mu.Unlock()
	defer func() {
		close(a.events)
		if a.pumpDone != nil {
			close(a.pumpDone)
		}
	}()

	for {
		select {
		case line, ok := <-lines:
			if !ok {
				return
			}
			if line.Err != nil {
				a.publish(event.Event{
					Type:    event.AgentError,
					At:      timeNow(),
					Payload: event.ErrorPayload{Message: line.Err.Error()},
				})
				return
			}
			frame, err := decodeFrame(line.Text)
			if err != nil {
				a.publish(event.Event{
					Type:    event.AgentError,
					At:      timeNow(),
					Payload: event.ErrorPayload{Message: err.Error()},
				})
				continue
			}
			switch frame.Type {
			case TypeResponse, TypeError:
				a.mu.Lock()
				ch := a.pending[frame.ID]
				a.mu.Unlock()
				if ch != nil {
					select {
					case ch <- frame:
					default:
					}
				}
			case TypeEvent:
				e, err := toEvent(frame)
				if err != nil {
					a.publish(event.Event{
						Type:    event.AgentError,
						At:      timeNow(),
						Payload: event.ErrorPayload{Message: err.Error()},
					})
					continue
				}
				if !a.publish(e) {
					return
				}
			}
		case <-ctx.Done():
			return
		case <-a.done:
			return
		}
	}
}

func (a *Adapter) publish(e event.Event) bool {
	select {
	case a.events <- e:
		return true
	case <-a.done:
		return false
	}
}

func decodeFrame(line string) (Frame, error) {
	var f Frame
	if err := json.Unmarshal([]byte(line), &f); err != nil {
		return Frame{}, fmt.Errorf("linejson: invalid frame %q: %w", line, err)
	}
	return f, nil
}

func toEvent(f Frame) (event.Event, error) {
	e := event.Event{
		Type:      event.Type(f.Name),
		At:        timeNow(),
		AgentID:   f.AgentID,
		SessionID: f.SessionID,
		TaskID:    f.TaskID,
	}
	switch e.Type {
	case event.MessageStarted, event.MessageUpdated, event.MessageCompleted:
		var p event.MessagePayload
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return event.Event{}, fmt.Errorf("linejson: decode message payload: %w", err)
		}
		e.Payload = p
	case event.ToolStarted, event.ToolCompleted:
		var p event.ToolPayload
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return event.Event{}, fmt.Errorf("linejson: decode tool payload: %w", err)
		}
		e.Payload = p
	case event.AgentError, event.ProcessExited:
		var p event.ErrorPayload
		if err := json.Unmarshal(f.Payload, &p); err != nil {
			return event.Event{}, fmt.Errorf("linejson: decode error payload: %w", err)
		}
		e.Payload = p
	default:
		var p map[string]any
		if len(f.Payload) > 0 {
			if err := json.Unmarshal(f.Payload, &p); err != nil {
				return event.Event{}, fmt.Errorf("linejson: decode payload: %w", err)
			}
		}
		e.Payload = p
	}
	return e, nil
}

var _ harness.Harness = (*Adapter)(nil)

func timeNow() time.Time { return time.Now().UTC() }
