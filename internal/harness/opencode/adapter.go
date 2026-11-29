package opencode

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

// Adapter drives one OpenCode process over ACP. It owns one local process and
// one ACP session, matching the one-task-per-harness lifecycle of the core.
type Adapter struct {
	name string
	spec harness.Spec
	caps harness.Capabilities

	workDir     string
	model       string
	permission  string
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
	agentCaps    AgentCapabilities
	instructions string
	systemPrompt bool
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
	messageID core.ID
	text      strings.Builder
	seen      bool
	cancelled bool
	tools     map[string]string
}

// New creates an adapter without starting a process. Invalid plugin-style
// options fail here so a bad harness entry is reported before any task runs.
func New(name string, spec harness.Spec, caps harness.Capabilities) (*Adapter, error) {
	if strings.TrimSpace(spec.Command) == "" {
		return nil, errors.New("opencode: command is required (use \"opencode\")")
	}
	workDir := spec.Dir
	if value := spec.Options["cwd"]; value != "" {
		workDir = value
	}
	if workDir == "" {
		current, err := os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("opencode: current directory: %w", err)
		}
		workDir = current
	}
	absolute, err := filepath.Abs(workDir)
	if err != nil {
		return nil, fmt.Errorf("opencode: resolve cwd %q: %w", workDir, err)
	}

	permission := spec.Options["permission"]
	if permission == "" {
		permission = "allow_once"
	}
	switch permission {
	case "allow", "allow_once":
		permission = "allow_once"
	case "allow_always":
	case "deny", "reject":
		permission = "deny"
	case "cancelled":
	default:
		return nil, fmt.Errorf("opencode: unknown permission option %q", permission)
	}

	args := spec.Args
	if len(args) == 0 {
		args = []string{"acp"}
	}
	return &Adapter{
		name:        name,
		spec:        spec,
		caps:        caps,
		workDir:     absolute,
		model:       spec.Options["model"],
		permission:  permission,
		defaultArgs: len(spec.Args) == 0,
		pending:     make(map[string]chan Message),
		done:        make(chan struct{}),
		events:      make(chan event.Event, 128),
	}, nil
}

// CapabilitiesFromOptions reads the shared capability hints from a harness
// spec. ACP-specific features default to the features this adapter implements.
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
		// SessionManager is not implemented over ACP yet; never advertise it.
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

// Start launches OpenCode, negotiates ACP, and creates a session.
func (a *Adapter) Start(ctx context.Context, req harness.StartRequest) (harness.SessionRef, error) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return harness.SessionRef{}, harness.ErrClosed
	}
	if a.started {
		a.mu.Unlock()
		return harness.SessionRef{}, errors.New("opencode: adapter already started")
	}
	args := append([]string(nil), a.spec.Args...)
	if a.defaultArgs {
		args = []string{"acp"}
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
	a.mu.Unlock()

	go a.pump(pumpCtx)
	go a.watchContext(ctx, proc)

	initResult, err := a.call(ctx, "initialize", InitParams{
		ProtocolVersion:    ProtocolVersion,
		ClientCapabilities: json.RawMessage("{}"),
		ClientInfo: Implementation{
			Name:    "openteam",
			Title:   "OpenTeam Go core",
			Version: "dev",
		},
	})
	if err != nil {
		_ = a.Stop(context.Background(), harness.SessionRef{})
		return harness.SessionRef{}, err
	}
	var negotiated InitResult
	if err := json.Unmarshal(initResult.Result, &negotiated); err != nil {
		_ = a.Stop(context.Background(), harness.SessionRef{})
		return harness.SessionRef{}, fmt.Errorf("opencode: decode initialize result: %w", err)
	}
	if negotiated.ProtocolVersion != ProtocolVersion {
		_ = a.Stop(context.Background(), harness.SessionRef{})
		return harness.SessionRef{}, fmt.Errorf("opencode: unsupported ACP version %d", negotiated.ProtocolVersion)
	}

	a.mu.Lock()
	a.agentCaps = negotiated.AgentCapabilities
	a.mu.Unlock()

	params := NewSessionParams{CWD: a.workDir, MCPServers: []json.RawMessage{}}
	if req.Instructions != "" && negotiated.AgentCapabilities.HasSessionCapability("systemPrompt") {
		params.SystemPrompt = &SystemPrompt{
			Content: []ContentBlock{{Type: "text", Text: req.Instructions}},
			Mode:    "append",
		}
	}
	a.mu.Lock()
	a.instructions = req.Instructions
	a.systemPrompt = params.SystemPrompt != nil
	a.mu.Unlock()
	sessionResult, err := a.call(ctx, "session/new", params)
	if err != nil {
		_ = a.Stop(context.Background(), harness.SessionRef{})
		return harness.SessionRef{}, err
	}
	var created NewSessionResult
	if err := json.Unmarshal(sessionResult.Result, &created); err != nil {
		_ = a.Stop(context.Background(), harness.SessionRef{})
		return harness.SessionRef{}, fmt.Errorf("opencode: decode session/new result: %w", err)
	}
	if created.SessionID == "" {
		_ = a.Stop(context.Background(), harness.SessionRef{})
		return harness.SessionRef{}, errors.New("opencode: session/new returned an empty session ID")
	}

	ref := harness.SessionRef{ID: created.SessionID}
	a.mu.Lock()
	a.session = ref
	a.mu.Unlock()

	if a.model != "" {
		if _, err := a.call(ctx, "session/set_config_option", SetConfigOptionParams{
			SessionID: ref.ID,
			ConfigID:  "model",
			Value:     a.model,
		}); err != nil {
			_ = a.Stop(context.Background(), harness.SessionRef{})
			return harness.SessionRef{}, fmt.Errorf("opencode: set model: %w", err)
		}
	}
	a.publish(a.baseEvent(event.AgentStarted))
	return ref, nil
}

// Send runs one ACP prompt turn and emits a MessageCompleted event with the
// aggregated agent text when the turn ends.
func (a *Adapter) Send(ctx context.Context, session harness.SessionRef, msg message.Message) error {
	if err := a.ensureStarted(); err != nil {
		return err
	}
	a.mu.Lock()
	if a.turn != nil {
		a.mu.Unlock()
		return errors.New("opencode: a prompt is already active")
	}
	a.turn = &turnState{messageID: msg.ID, tools: make(map[string]string)}
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.turn = nil
		a.mu.Unlock()
	}()

	e := a.baseEvent(event.MessageStarted)
	e.Payload = event.MessagePayload{MessageID: msg.ID, Text: msg.Text}
	a.publish(e)

	a.mu.Lock()
	instructions := a.instructions
	systemPrompt := a.systemPrompt
	a.mu.Unlock()
	blocks := make([]ContentBlock, 0, 2)
	if instructions != "" && !systemPrompt {
		blocks = append(blocks, ContentBlock{
			Type:        "text",
			Text:        instructions,
			Annotations: &ContentAnnotations{Audience: []string{"assistant"}},
		})
	}
	blocks = append(blocks, ContentBlock{Type: "text", Text: msg.Text})

	result, err := a.call(ctx, "session/prompt", PromptParams{
		SessionID: session.ID,
		Prompt:    blocks,
	})
	if err != nil {
		a.publishAgentError(err, true)
		return err
	}
	var prompt PromptResult
	if err := json.Unmarshal(result.Result, &prompt); err != nil {
		err = fmt.Errorf("opencode: decode prompt result: %w", err)
		a.publishAgentError(err, false)
		return err
	}

	a.mu.Lock()
	text := a.turn.text.String()
	cancelled := a.turn.cancelled
	a.mu.Unlock()
	if cancelled || (prompt.StopReason != "end_turn" && prompt.StopReason != "max_tokens") {
		err = fmt.Errorf("opencode: prompt stopped with %q", prompt.StopReason)
		a.publishAgentError(err, false)
		return err
	}
	if text == "" {
		text = prompt.StopReason
	}
	e = a.baseEvent(event.MessageCompleted)
	e.Payload = event.MessagePayload{MessageID: msg.ID, Text: text}
	a.publish(e)
	return nil
}

// Stop cancels active work, closes the ACP session when supported, and stops
// the process. It is idempotent.
func (a *Adapter) Stop(ctx context.Context, _ harness.SessionRef) error {
	a.stopOnce.Do(func() {
		a.mu.Lock()
		proc := a.proc
		started := a.started
		ref := a.session
		closeCapable := a.agentCaps.HasSessionCapability("close")
		if a.turn != nil {
			a.turn.cancelled = true
		}
		a.mu.Unlock()
		if !started || proc == nil {
			return
		}
		a.publish(a.baseEvent(event.AgentStopped))
		if ref.ID != "" {
			stopCtx, cancel := context.WithTimeout(ctx, time.Second)
			_ = a.notify(stopCtx, "session/cancel", CancelParams{SessionID: ref.ID})
			if closeCapable {
				if _, err := a.call(stopCtx, "session/close", CloseParams{SessionID: ref.ID}); err != nil {
					if !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
						a.stopErr = err
					}
				}
			}
			cancel()
		}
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

// call sends a JSON-RPC request and waits for the response with the same ID.
func (a *Adapter) call(ctx context.Context, method string, params any) (Message, error) {
	id := strconv.FormatUint(a.nextID.Add(1), 10)
	rawID, err := json.Marshal(id)
	if err != nil {
		return Message{}, fmt.Errorf("opencode: encode request ID: %w", err)
	}
	ch := make(chan Message, 1)

	a.mu.Lock()
	proc := a.proc
	if a.closed || proc == nil {
		a.mu.Unlock()
		return Message{}, harness.ErrClosed
	}
	a.pending[string(rawID)] = ch
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.pending, string(rawID))
		a.mu.Unlock()
	}()

	if err := a.write(proc, Message{
		JSONRPC: "2.0",
		ID:      rawID,
		Method:  method,
		Params:  MustParams(params),
	}); err != nil {
		return Message{}, err
	}
	select {
	case msg := <-ch:
		if msg.Error != nil {
			return Message{}, msg.Error
		}
		return msg, nil
	case <-ctx.Done():
		return Message{}, ctx.Err()
	case <-a.done:
		return Message{}, harness.ErrClosed
	}
}

// notify sends a JSON-RPC notification; notifications have no response.
func (a *Adapter) notify(ctx context.Context, method string, params any) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	a.mu.Lock()
	proc := a.proc
	closed := a.closed
	a.mu.Unlock()
	if closed || proc == nil {
		return harness.ErrClosed
	}
	return a.write(proc, Message{
		JSONRPC: "2.0",
		Method:  method,
		Params:  MustParams(params),
	})
}

func (a *Adapter) write(proc *process.Process, msg Message) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("opencode: marshal message: %w", err)
	}
	return proc.WriteLine(string(data))
}

// pump routes responses and handles agent notifications/requests. It is the
// sole owner of the events channel and closes it when it exits.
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
			switch {
			case msg.Method != "" && hasID(msg):
				a.handleAgentRequest(msg)
			case msg.Method != "":
				a.handleNotification(msg)
			case hasID(msg):
				a.routeResponse(msg)
			}
		case <-ctx.Done():
			return
		case <-a.done:
			return
		}
	}
}

func hasID(msg Message) bool {
	return len(msg.ID) > 0 && string(msg.ID) != "null"
}

func (a *Adapter) routeResponse(msg Message) {
	a.mu.Lock()
	ch := a.pending[string(msg.ID)]
	a.mu.Unlock()
	if ch == nil {
		return
	}
	select {
	case ch <- msg:
	default:
	}
}

func (a *Adapter) handleAgentRequest(msg Message) {
	var outcome any
	if msg.Method == "session/request_permission" {
		var params PermissionParams
		if err := json.Unmarshal(msg.Params, &params); err == nil {
			outcome = PermissionResult{Outcome: a.permissionOutcome(params)}
		}
	}
	a.mu.Lock()
	proc := a.proc
	a.mu.Unlock()
	if proc == nil {
		return
	}
	response := Message{JSONRPC: "2.0", ID: msg.ID}
	if outcome != nil {
		response.Result = MustParams(outcome)
	} else {
		response.Error = &RPCError{Code: -32601, Message: "unsupported client method: " + msg.Method}
	}
	if err := a.write(proc, response); err != nil {
		a.publishAgentError(err, false)
	}
}

func (a *Adapter) permissionOutcome(params PermissionParams) PermissionOutcome {
	a.mu.Lock()
	cancelled := a.turn != nil && a.turn.cancelled
	a.mu.Unlock()
	if cancelled || a.permission == "cancelled" {
		return PermissionOutcome{Outcome: "cancelled"}
	}
	order := []string{"allow_once", "allow_always"}
	if a.permission == "allow_always" {
		order = []string{"allow_always", "allow_once"}
	}
	if a.permission == "deny" {
		order = []string{"reject_once", "reject_always"}
	}
	for _, kind := range order {
		for _, option := range params.Options {
			if option.Kind == kind {
				return PermissionOutcome{Outcome: "selected", OptionID: option.OptionID}
			}
		}
	}
	return PermissionOutcome{Outcome: "cancelled"}
}

func (a *Adapter) handleNotification(msg Message) {
	if msg.Method != "session/update" {
		return
	}
	var notice SessionNotification
	if err := json.Unmarshal(msg.Params, &notice); err != nil {
		return
	}
	switch notice.Update.SessionUpdate {
	case "agent_message_chunk", "agent_message":
		text := TextFromContent(notice.Update.Content)
		if text == "" {
			return
		}
		a.mu.Lock()
		turn := a.turn
		if turn == nil {
			a.mu.Unlock()
			return
		}
		turn.text.WriteString(text)
		snapshot := turn.text.String()
		messageID := turn.messageID
		turn.seen = true
		a.mu.Unlock()

		e := a.baseEvent(event.MessageUpdated)
		e.Payload = event.MessagePayload{MessageID: messageID, Text: snapshot}
		a.publish(e)
	case "tool_call":
		a.mu.Lock()
		turn := a.turn
		if turn != nil && notice.Update.ToolCallID != "" {
			turn.tools[notice.Update.ToolCallID] = notice.Update.Title
		}
		a.mu.Unlock()
		e := a.baseEvent(event.ToolStarted)
		e.Payload = event.ToolPayload{Name: notice.Update.Title, Input: notice.Update.Kind}
		a.publish(e)
	case "tool_call_update":
		status := notice.Update.Status
		if status != "completed" && status != "failed" {
			return
		}
		a.mu.Lock()
		turn := a.turn
		name := notice.Update.Title
		if turn != nil {
			if stored := turn.tools[notice.Update.ToolCallID]; stored != "" {
				name = stored
			}
		}
		a.mu.Unlock()
		e := a.baseEvent(event.ToolCompleted)
		e.Payload = event.ToolPayload{Name: name, Output: TextFromContent(notice.Update.Content)}
		a.publish(e)
	}
}

var _ harness.Harness = (*Adapter)(nil)
