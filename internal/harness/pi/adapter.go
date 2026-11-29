package pi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/event"
	"github.com/Patient1012/openteam/internal/harness"
	"github.com/Patient1012/openteam/internal/message"
	"github.com/Patient1012/openteam/internal/process"
)

// Adapter drives one Pi RPC process. It owns one local process and one Pi
// session, matching the one-task-per-harness lifecycle of the core.
type Adapter struct {
	name string
	spec harness.Spec
	caps harness.Capabilities

	workDir     string
	provider    string
	modelID     string
	defaultArgs bool

	mu           sync.Mutex
	proc         *process.Process
	pumpCtx      context.Context
	cancel       context.CancelFunc
	pumpDone     chan struct{}
	pending      map[string]chan Message
	nextID       atomic.Uint64
	started      bool
	closed       bool
	session      harness.SessionRef
	agentID      core.ID
	internalSID  core.ID
	taskID       core.ID
	instructions string
	turn         *turnState

	done      chan struct{}
	events    chan event.Event
	eventsMu  sync.Mutex
	streamOff bool
	closeOnce sync.Once
	stopOnce  sync.Once
	stopErr   error
}

type turnState struct {
	messageID  core.ID
	text       strings.Builder
	finalText  string
	stopReason string
	failed     error
	done       chan struct{}
	doneOnce   sync.Once
	tools      map[string]string
}

// New creates an adapter without starting a process. Invalid plugin-style
// options fail here so a bad harness entry is reported before any task runs.
func New(name string, spec harness.Spec, caps harness.Capabilities) (*Adapter, error) {
	command := spec.Command
	if command == "" {
		command = "pi"
	}
	workDir := spec.Dir
	if value := spec.Options["cwd"]; value != "" {
		workDir = value
	}
	if workDir == "" {
		current, err := os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("pi: current directory: %w", err)
		}
		workDir = current
	}
	absolute, err := filepath.Abs(workDir)
	if err != nil {
		return nil, fmt.Errorf("pi: resolve cwd %q: %w", workDir, err)
	}

	provider, modelID := "", ""
	if model := spec.Options["model"]; model != "" {
		parts := strings.SplitN(model, "/", 2)
		if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
			return nil, fmt.Errorf("pi: model must be provider/id, got %q", model)
		}
		provider, modelID = parts[0], parts[1]
	}

	args := spec.Args
	if len(args) == 0 {
		args = []string{"--mode", "rpc"}
	}
	spec.Command = command
	return &Adapter{
		name:        name,
		spec:        spec,
		caps:        caps,
		workDir:     absolute,
		provider:    provider,
		modelID:     modelID,
		defaultArgs: len(spec.Args) == 0,
		pending:     make(map[string]chan Message),
		done:        make(chan struct{}),
		events:      make(chan event.Event, 128),
	}, nil
}

// CapabilitiesFromOptions reads the shared capability hints from a harness
// spec. Pi RPC supports tools, interrupts, and managed models in this adapter.
func CapabilitiesFromOptions(options map[string]string) harness.Capabilities {
	boolOption := func(key string, fallback bool) bool {
		value, ok := options[key]
		if !ok {
			return fallback
		}
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return fallback
		}
		return parsed
	}
	return harness.Capabilities{
		// SessionManager is not implemented over Pi RPC yet; never advertise it.
		Sessions:      false,
		Tools:         boolOption("tools", true),
		Interrupt:     boolOption("interrupt", true),
		ManagedModels: boolOption("managed_models", true),
	}
}

// Name implements harness.Harness.
func (a *Adapter) Name() string { return a.name }

// Capabilities implements harness.Harness.
func (a *Adapter) Capabilities() harness.Capabilities { return a.caps }

// Start launches Pi RPC, opens a fresh session, and applies the model option.
func (a *Adapter) Start(ctx context.Context, req harness.StartRequest) (harness.SessionRef, error) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return harness.SessionRef{}, harness.ErrClosed
	}
	if a.started {
		a.mu.Unlock()
		return harness.SessionRef{}, errors.New("pi: adapter already started")
	}
	args := append([]string(nil), a.spec.Args...)
	if a.defaultArgs {
		args = []string{"--mode", "rpc"}
	}
	proc, err := process.Start(process.Config{
		Command:     a.spec.Command,
		Args:        args,
		Env:         a.spec.Env,
		Dir:         a.workDir,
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
	a.agentID = req.AgentID
	a.internalSID = req.SessionID
	a.taskID = req.TaskID
	a.instructions = req.Instructions
	a.mu.Unlock()

	go a.pump(pumpCtx)
	go a.watchContext(ctx, proc)

	newSession, err := a.call(ctx, "new_session", nil)
	if err != nil {
		_ = a.Stop(context.Background(), harness.SessionRef{})
		return harness.SessionRef{}, err
	}
	var created NewSessionData
	if err := json.Unmarshal(newSession.Data, &created); err == nil && created.Cancelled {
		_ = a.Stop(context.Background(), harness.SessionRef{})
		return harness.SessionRef{}, errors.New("pi: new_session was cancelled")
	}

	if a.provider != "" {
		if _, err := a.call(ctx, "set_model", map[string]any{
			"provider": a.provider,
			"modelId":  a.modelID,
		}); err != nil {
			_ = a.Stop(context.Background(), harness.SessionRef{})
			return harness.SessionRef{}, fmt.Errorf("pi: set model: %w", err)
		}
	}

	ref := harness.SessionRef{ID: "pi-session"}
	state, err := a.call(ctx, "get_state", nil)
	if err != nil {
		_ = a.Stop(context.Background(), harness.SessionRef{})
		return harness.SessionRef{}, err
	}
	var current StateData
	if err := json.Unmarshal(state.Data, &current); err == nil {
		switch {
		case current.SessionID != "":
			ref.ID = current.SessionID
		case current.SessionFile != "":
			ref.ID = current.SessionFile
		}
	}
	a.mu.Lock()
	a.session = ref
	a.mu.Unlock()
	a.publish(a.baseEvent(event.AgentStarted))
	return ref, nil
}

// Send runs one Pi prompt and emits a MessageCompleted event when agent_end
// arrives. The prompt response only means the turn was accepted, not finished.
func (a *Adapter) Send(ctx context.Context, session harness.SessionRef, msg message.Message) error {
	if err := a.ensureStarted(); err != nil {
		return err
	}
	a.mu.Lock()
	if a.turn != nil {
		a.mu.Unlock()
		return errors.New("pi: a prompt is already active")
	}
	turn := &turnState{
		messageID: msg.ID,
		done:      make(chan struct{}),
		tools:     make(map[string]string),
	}
	a.turn = turn
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.turn = nil
		a.mu.Unlock()
	}()

	_ = session // Pi's RPC commands address the one active session implicitly.
	e := a.baseEvent(event.MessageStarted)
	e.Payload = event.MessagePayload{MessageID: msg.ID, Text: msg.Text}
	a.publish(e)

	a.mu.Lock()
	instructions := a.instructions
	a.mu.Unlock()
	promptText := msg.Text
	if instructions != "" {
		promptText = instructions + "\n\n" + promptText
	}
	accepted, err := a.call(ctx, "prompt", map[string]any{"message": promptText})
	if err != nil {
		a.publishAgentError(err, true)
		return err
	}
	if accepted.Success != nil && !*accepted.Success {
		err = errors.New(accepted.Error)
		a.publishAgentError(err, false)
		return err
	}

	select {
	case <-turn.done:
	case <-ctx.Done():
		return ctx.Err()
	case <-a.done:
		return harness.ErrClosed
	}

	a.mu.Lock()
	failed := turn.failed
	stopReason := turn.stopReason
	text := turn.text.String()
	if text == "" {
		text = turn.finalText
	}
	a.mu.Unlock()
	if failed != nil {
		a.publishAgentError(failed, false)
		return failed
	}
	if stopReason == "error" || stopReason == "aborted" {
		err = fmt.Errorf("pi: prompt stopped with %q", stopReason)
		a.publishAgentError(err, false)
		return err
	}
	if text == "" {
		text = stopReason
	}
	e = a.baseEvent(event.MessageCompleted)
	e.Payload = event.MessagePayload{MessageID: msg.ID, Text: text}
	a.publish(e)
	return nil
}

// Stop aborts active work and stops the process. It is idempotent.
func (a *Adapter) Stop(ctx context.Context, _ harness.SessionRef) error {
	a.stopOnce.Do(func() {
		a.mu.Lock()
		proc := a.proc
		started := a.started
		a.mu.Unlock()
		if !started || proc == nil {
			return
		}
		a.publish(a.baseEvent(event.AgentStopped))
		stopCtx, cancel := context.WithTimeout(ctx, time.Second)
		if _, err := a.call(stopCtx, "abort", nil); err != nil &&
			!errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) &&
			!errors.Is(err, harness.ErrClosed) {
			a.stopErr = err
		}
		cancel()
		_ = proc.Stop(time.Second)
	})
	return a.stopErr
}

// Events implements harness.Harness. The returned channel is owned by the
// adapter and closed when the harness closes.
func (a *Adapter) Events(_ context.Context) (<-chan event.Event, error) {
	if err := a.ensureStarted(); err != nil {
		return nil, err
	}
	return a.events, nil
}

// Close stops the process, cancels the reader, and closes the event stream.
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

func (a *Adapter) baseEvent(t event.Type) event.Event {
	a.mu.Lock()
	e := event.New(t)
	e.AgentID = a.agentID
	e.SessionID = a.internalSID
	e.TaskID = a.taskID
	a.mu.Unlock()
	return e
}

func (a *Adapter) publish(e event.Event) bool {
	a.eventsMu.Lock()
	defer a.eventsMu.Unlock()
	if a.streamOff {
		return false
	}
	select {
	case a.events <- e:
		return true
	case <-a.done:
		return false
	}
}

func (a *Adapter) publishAgentError(err error, fromContext bool) {
	if fromContext && (errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)) {
		return
	}
	e := a.baseEvent(event.AgentError)
	e.Payload = event.ErrorPayload{Message: err.Error()}
	a.publish(e)
}

func (a *Adapter) watchContext(ctx context.Context, proc *process.Process) {
	select {
	case <-ctx.Done():
		_ = proc.Stop(time.Second)
	case <-a.done:
	}
}

// call sends one Pi command and waits for the response with the same ID.
func (a *Adapter) call(ctx context.Context, command string, fields map[string]any) (Message, error) {
	id := strconv.FormatUint(a.nextID.Add(1), 10)
	record := map[string]any{"id": id, "type": command}
	for key, value := range fields {
		record[key] = value
	}
	data, err := json.Marshal(record)
	if err != nil {
		return Message{}, fmt.Errorf("pi: marshal command: %w", err)
	}

	ch := make(chan Message, 1)
	a.mu.Lock()
	proc := a.proc
	if a.closed || proc == nil {
		a.mu.Unlock()
		return Message{}, harness.ErrClosed
	}
	a.pending[id] = ch
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.pending, id)
		a.mu.Unlock()
	}()

	if err := proc.WriteLine(string(data)); err != nil {
		return Message{}, err
	}
	select {
	case msg := <-ch:
		if msg.Success != nil && !*msg.Success {
			if msg.Error != "" {
				return Message{}, fmt.Errorf("pi: %s failed: %s", command, msg.Error)
			}
			return Message{}, fmt.Errorf("pi: %s failed", command)
		}
		return msg, nil
	case <-ctx.Done():
		return Message{}, ctx.Err()
	case <-a.done:
		return Message{}, harness.ErrClosed
	}
}

// pump routes responses and translates events. It is the sole owner of the
// events channel and closes it when it exits.
func (a *Adapter) pump(ctx context.Context) {
	a.mu.Lock()
	lines := a.proc.Lines(ctx)
	a.mu.Unlock()
	defer func() {
		a.eventsMu.Lock()
		a.streamOff = true
		close(a.events)
		a.eventsMu.Unlock()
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
				a.publishAgentError(line.Err, false)
				return
			}
			msg, err := Decode(line.Text)
			if err != nil {
				a.publishAgentError(err, false)
				continue
			}
			if msg.Type == "response" {
				a.routeResponse(msg)
			} else {
				a.handleEvent(msg)
			}
		case <-ctx.Done():
			return
		case <-a.done:
			return
		}
	}
}

func (a *Adapter) routeResponse(msg Message) {
	a.mu.Lock()
	ch := a.pending[msg.ID]
	a.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- msg:
	default:
	}
}

func (a *Adapter) handleEvent(msg Message) {
	switch msg.Type {
	case "message_update":
		if msg.AssistantMessageEvent == nil || msg.AssistantMessageEvent.Type != "text_delta" {
			return
		}
		delta := msg.AssistantMessageEvent.Delta
		if delta == "" {
			return
		}
		a.mu.Lock()
		turn := a.turn
		if turn == nil {
			a.mu.Unlock()
			return
		}
		turn.text.WriteString(delta)
		snapshot := turn.text.String()
		messageID := turn.messageID
		a.mu.Unlock()
		e := a.baseEvent(event.MessageUpdated)
		e.Payload = event.MessagePayload{MessageID: messageID, Text: snapshot}
		a.publish(e)
	case "tool_execution_start":
		e := a.baseEvent(event.ToolStarted)
		e.Payload = event.ToolPayload{Name: msg.ToolName, Input: string(msg.Args)}
		a.publish(e)
	case "tool_execution_end":
		var result ToolResultData
		_ = json.Unmarshal(msg.Result, &result)
		e := a.baseEvent(event.ToolCompleted)
		e.Payload = event.ToolPayload{Name: msg.ToolName, Output: TextFromContent(result.Content)}
		a.publish(e)
	case "agent_end":
		a.finishTurn(msg.Messages)
	case "extension_error":
		e := a.baseEvent(event.AgentError)
		e.Payload = event.ErrorPayload{Message: fmt.Sprintf("pi: extension %s event %s: %s", msg.ExtensionPath, msg.Event, msg.ErrorMessage)}
		a.publish(e)
	case "auto_retry_end":
		if msg.Success != nil && !*msg.Success {
			e := a.baseEvent(event.AgentError)
			e.Payload = event.ErrorPayload{Message: "pi: auto retry failed: " + msg.ErrorMessage}
			a.publish(e)
		}
	}
}

func (a *Adapter) finishTurn(raws []json.RawMessage) {
	a.mu.Lock()
	turn := a.turn
	if turn == nil {
		a.mu.Unlock()
		return
	}
	text := ""
	stopReason := ""
	var failed error
	for _, raw := range raws {
		var item AgentMessage
		if err := json.Unmarshal(raw, &item); err != nil || item.Role != "assistant" {
			continue
		}
		text += TextFromContent(item.Content)
		if item.StopReason != "" {
			stopReason = item.StopReason
		}
		if item.StopReason == "error" || item.StopReason == "aborted" {
			failed = fmt.Errorf("pi: assistant stopped with %q", item.StopReason)
		}
	}
	turn.finalText = text
	turn.stopReason = stopReason
	turn.failed = failed
	turn.doneOnce.Do(func() { close(turn.done) })
	a.mu.Unlock()
}

var _ harness.Harness = (*Adapter)(nil)
