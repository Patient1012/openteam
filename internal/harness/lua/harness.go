// Package lua implements the universal harness contract with a Lua extension.
// The Go adapter owns lifecycle, events, and concurrency; Lua owns behavior.
package lua

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/event"
	"github.com/Patient1012/openteam/internal/extension"
	"github.com/Patient1012/openteam/internal/harness"
	"github.com/Patient1012/openteam/internal/message"
	glua "github.com/yuin/gopher-lua"
)

var forwardedEventTypes = map[event.Type]bool{
	event.AgentStarted:     true,
	event.AgentStopped:     true,
	event.AgentError:       true,
	event.ProcessExited:    true,
	event.MessageStarted:   true,
	event.MessageUpdated:   true,
	event.MessageCompleted: true,
	event.ToolStarted:      true,
	event.ToolCompleted:    true,
}

// Factory creates harness instances from a Lua-registered factory function.
type Factory struct {
	registration extension.HarnessRegistration
}

// NewFactory adapts a Lua registration to the universal harness factory.
func NewFactory(registration extension.HarnessRegistration) *Factory {
	return &Factory{registration: registration}
}

// Create constructs one Lua harness instance from a config spec.
func (f *Factory) Create(spec harness.Spec) (harness.Harness, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	vm := f.registration.VM
	values, err := vm.CallBuilder(ctx, f.registration.Factory, func(state *glua.LState) []glua.LValue {
		return []glua.LValue{specToLua(state, spec)}
	})
	if err != nil {
		return nil, err
	}
	if len(values) == 0 {
		return nil, fmt.Errorf("harness %q: factory returned no instance", f.registration.Name)
	}
	instance, ok := values[0].(*glua.LTable)
	if !ok {
		return nil, fmt.Errorf("harness %q: factory must return a table", f.registration.Name)
	}
	name := f.registration.Name
	if value, err := callOptional(ctx, vm, instance, "name"); err != nil {
		return nil, err
	} else if len(value) > 0 {
		if text, ok := value[0].(glua.LString); ok && strings.TrimSpace(string(text)) != "" {
			name = string(text)
		}
	}
	caps := harness.Capabilities{}
	if value, err := callOptional(ctx, vm, instance, "capabilities"); err != nil {
		return nil, err
	} else if len(value) > 0 {
		table, ok := value[0].(*glua.LTable)
		if !ok {
			return nil, fmt.Errorf("harness %q: capabilities must return a table", name)
		}
		caps, err = parseCapabilities(table)
		if err != nil {
			return nil, fmt.Errorf("harness %q: %w", name, err)
		}
	}
	if caps.Sessions {
		for _, method := range []string{"list_sessions", "resume_session", "delete_session"} {
			exists, err := vm.HasMethod(ctx, instance, method)
			if err != nil {
				return nil, err
			}
			if !exists {
				return nil, fmt.Errorf("harness %q: sessions capability requires %s()", name, method)
			}
		}
	}
	return &Adapter{
		vm:       vm,
		instance: instance,
		name:     name,
		caps:     caps,
		events:   make(chan event.Event, 64),
		done:     make(chan struct{}),
	}, nil
}

// Adapter implements harness.Harness by calling a Lua table.
type Adapter struct {
	vm       *extension.VM
	instance *glua.LTable
	name     string
	caps     harness.Capabilities

	mu          sync.Mutex
	closed      bool
	sub         *event.Subscription
	forwardDone chan struct{}
	done        chan struct{}
	doneOnce    sync.Once
	events      chan event.Event
}

// Name returns the Lua-reported or registered harness name.
func (a *Adapter) Name() string {
	return a.name
}

// Capabilities returns the Lua-reported capabilities.
func (a *Adapter) Capabilities() harness.Capabilities {
	return a.caps
}

// ListSessions implements harness.SessionManager through list_sessions().
func (a *Adapter) ListSessions(ctx context.Context) ([]harness.SessionRef, error) {
	values, err := a.callRequired(ctx, "list_sessions", nil)
	if err != nil {
		return nil, err
	}
	return parseSessionList(values)
}

// ResumeSession implements harness.SessionManager through resume_session().
func (a *Adapter) ResumeSession(ctx context.Context, ref harness.SessionRef) error {
	_, err := a.callRequired(ctx, "resume_session", func(L *glua.LState) []glua.LValue {
		return []glua.LValue{sessionToLua(L, ref)}
	})
	return err
}

// DeleteSession implements harness.SessionManager through delete_session().
func (a *Adapter) DeleteSession(ctx context.Context, ref harness.SessionRef) error {
	_, err := a.callRequired(ctx, "delete_session", func(L *glua.LState) []glua.LValue {
		return []glua.LValue{sessionToLua(L, ref)}
	})
	return err
}

var _ harness.SessionManager = (*Adapter)(nil)

// Start invokes start(req) and begins forwarding this task's events.
func (a *Adapter) Start(ctx context.Context, req harness.StartRequest) (harness.SessionRef, error) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return harness.SessionRef{}, harness.ErrClosed
	}
	if a.vm.Bus() == nil {
		a.mu.Unlock()
		return harness.SessionRef{}, errors.New("lua harness: event bus is unavailable")
	}
	sub := a.vm.Bus().Subscribe(64)
	a.sub = sub
	a.forwardDone = make(chan struct{})
	a.mu.Unlock()
	go a.forward(sub, req.TaskID)

	values, err := a.callRequired(ctx, "start", func(L *glua.LState) []glua.LValue {
		return []glua.LValue{startRequestToLua(L, req)}
	})
	if err != nil {
		sub.Cancel()
		return harness.SessionRef{}, err
	}
	return parseSessionRef(values)
}

// Send invokes send(session, message).
func (a *Adapter) Send(ctx context.Context, session harness.SessionRef, msg message.Message) error {
	_, err := a.callRequired(ctx, "send", func(L *glua.LState) []glua.LValue {
		return []glua.LValue{sessionToLua(L, session), messageToLua(L, msg)}
	})
	return err
}

// Stop invokes stop(session).
func (a *Adapter) Stop(ctx context.Context, session harness.SessionRef) error {
	_, err := a.callRequired(ctx, "stop", func(L *glua.LState) []glua.LValue {
		return []glua.LValue{sessionToLua(L, session)}
	})
	return err
}

// Events returns the adapter-owned event channel.
func (a *Adapter) Events(context.Context) (<-chan event.Event, error) {
	return a.events, nil
}

// Close invokes close() and releases event forwarding resources.
func (a *Adapter) Close() error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil
	}
	a.closed = true
	sub := a.sub
	forwardDone := a.forwardDone
	a.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, callErr := callOptional(ctx, a.vm, a.instance, "close")

	if sub != nil {
		sub.Cancel()
	}
	a.doneOnce.Do(func() { close(a.done) })
	if forwardDone != nil {
		select {
		case <-forwardDone:
		case <-time.After(time.Second):
		}
	}
	close(a.events)
	return callErr
}

func (a *Adapter) forward(sub *event.Subscription, taskID core.ID) {
	defer func() {
		a.mu.Lock()
		done := a.forwardDone
		a.mu.Unlock()
		if done != nil {
			close(done)
		}
	}()
	for {
		select {
		case e := <-sub.C():
			if e.FromHarness || e.TaskID != taskID || !forwardedEventTypes[e.Type] {
				continue
			}
			select {
			case a.events <- e:
			case <-a.done:
				return
			}
		case <-sub.Done():
			return
		case <-a.done:
			sub.Cancel()
			return
		}
	}
}

func (a *Adapter) callRequired(ctx context.Context, method string, build func(*glua.LState) []glua.LValue) ([]glua.LValue, error) {
	a.mu.Lock()
	closed := a.closed
	a.mu.Unlock()
	if closed {
		return nil, harness.ErrClosed
	}
	return a.vm.CallFieldBuilder(ctx, a.instance, method, build)
}

func callOptional(ctx context.Context, vm *extension.VM, instance *glua.LTable, method string) ([]glua.LValue, error) {
	values, err := vm.CallFieldBuilder(ctx, instance, method, nil)
	if errors.Is(err, extension.ErrNoMethod) {
		return nil, nil
	}
	return values, err
}

func parseCapabilities(table *glua.LTable) (harness.Capabilities, error) {
	allowed := map[string]*bool{
		"sessions":       nil,
		"streaming":      nil,
		"tools":          nil,
		"interrupt":      nil,
		"managed_models": nil,
	}
	var unknown []string
	table.ForEach(func(key, _ glua.LValue) {
		name, ok := key.(glua.LString)
		if !ok {
			unknown = append(unknown, "<non-string key>")
			return
		}
		if _, ok := allowed[string(name)]; !ok {
			unknown = append(unknown, string(name))
		}
	})
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return harness.Capabilities{}, fmt.Errorf("unknown capability: %s", strings.Join(unknown, ", "))
	}
	parse := func(name string) (bool, error) {
		value := table.RawGetString(name)
		if value == glua.LNil {
			return false, nil
		}
		flag, ok := value.(glua.LBool)
		if !ok {
			return false, fmt.Errorf("capability %q must be a boolean", name)
		}
		return bool(flag), nil
	}
	caps := harness.Capabilities{}
	var err error
	if caps.Sessions, err = parse("sessions"); err != nil {
		return caps, err
	}
	if caps.Streaming, err = parse("streaming"); err != nil {
		return caps, err
	}
	if caps.Tools, err = parse("tools"); err != nil {
		return caps, err
	}
	if caps.Interrupt, err = parse("interrupt"); err != nil {
		return caps, err
	}
	if caps.ManagedModels, err = parse("managed_models"); err != nil {
		return caps, err
	}
	return caps, nil
}

func parseSessionRef(values []glua.LValue) (harness.SessionRef, error) {
	if len(values) == 0 || values[0] == glua.LNil {
		return harness.SessionRef{}, errors.New("lua harness: start() returned no session")
	}
	if text, ok := values[0].(glua.LString); ok {
		return harness.SessionRef{ID: string(text)}, nil
	}
	table, ok := values[0].(*glua.LTable)
	if !ok {
		return harness.SessionRef{}, errors.New("lua harness: start() must return a session id or table")
	}
	id, ok := table.RawGetString("id").(glua.LString)
	if !ok {
		return harness.SessionRef{}, errors.New("lua harness: session table requires an id string")
	}
	return harness.SessionRef{ID: string(id)}, nil
}

func parseSessionList(values []glua.LValue) ([]harness.SessionRef, error) {
	if len(values) == 0 || values[0] == glua.LNil {
		return nil, nil
	}
	list, ok := values[0].(*glua.LTable)
	if !ok {
		return nil, errors.New("lua harness: list_sessions() must return a table")
	}
	refs := make([]harness.SessionRef, 0, list.Len())
	for i := 1; i <= list.Len(); i++ {
		ref, err := parseSessionRef([]glua.LValue{list.RawGetInt(i)})
		if err != nil {
			return nil, err
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

func specToLua(L *glua.LState, spec harness.Spec) *glua.LTable {
	table := L.NewTable()
	table.RawSetString("command", glua.LString(spec.Command))
	table.RawSetString("args", stringTable(L, spec.Args))
	table.RawSetString("env", stringTable(L, spec.Env))
	table.RawSetString("dir", glua.LString(spec.Dir))
	options := L.NewTable()
	for key, value := range spec.Options {
		options.RawSetString(key, glua.LString(value))
	}
	table.RawSetString("options", options)
	settings := L.NewTable()
	for key, value := range spec.Settings {
		settings.RawSetString(key, valueToLua(L, value))
	}
	table.RawSetString("settings", settings)
	return table
}

func startRequestToLua(L *glua.LState, req harness.StartRequest) *glua.LTable {
	table := L.NewTable()
	table.RawSetString("agent_id", glua.LString(req.AgentID.String()))
	table.RawSetString("session_id", glua.LString(req.SessionID.String()))
	table.RawSetString("task_id", glua.LString(req.TaskID.String()))
	table.RawSetString("instructions", glua.LString(req.Instructions))
	config := L.NewTable()
	for key, value := range req.Config {
		config.RawSetString(key, glua.LString(value))
	}
	table.RawSetString("config", config)
	return table
}

func sessionToLua(L *glua.LState, session harness.SessionRef) *glua.LTable {
	table := L.NewTable()
	table.RawSetString("id", glua.LString(session.ID))
	return table
}

func messageToLua(L *glua.LState, msg message.Message) *glua.LTable {
	table := L.NewTable()
	table.RawSetString("id", glua.LString(msg.ID.String()))
	table.RawSetString("role", glua.LString(string(msg.Role)))
	table.RawSetString("text", glua.LString(msg.Text))
	table.RawSetString("created_at", glua.LString(msg.CreatedAt.UTC().Format(time.RFC3339Nano)))
	return table
}

func stringTable(L *glua.LState, values []string) *glua.LTable {
	table := L.NewTable()
	for i, value := range values {
		table.RawSetInt(i+1, glua.LString(value))
	}
	return table
}

func valueToLua(L *glua.LState, value any) glua.LValue {
	switch item := value.(type) {
	case nil:
		return glua.LNil
	case string:
		return glua.LString(item)
	case bool:
		return glua.LBool(item)
	case float64:
		return glua.LNumber(item)
	case []any:
		table := L.NewTable()
		for i, element := range item {
			table.RawSetInt(i+1, valueToLua(L, element))
		}
		return table
	case map[string]any:
		table := L.NewTable()
		for key, element := range item {
			table.RawSetString(key, valueToLua(L, element))
		}
		return table
	default:
		return glua.LNil
	}
}
