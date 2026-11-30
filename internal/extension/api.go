package extension

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/event"
	"github.com/Patient1012/openteam/internal/process"
	glua "github.com/yuin/gopher-lua"
)

func stderr() io.Writer {
	return os.Stderr
}

// installAPI exposes the documented OpenTeam API to a Lua extension. Raw OS,
// IO, package, and dynamic-loading facilities remain denied by the sandbox.
func (vm *VM) installAPI() {
	L := vm.L
	opent := L.NewTable()
	opent.RawSetString("api_version", glua.LString("1"))

	register := L.NewTable()
	register.RawSetString("harness", L.NewFunction(vm.apiRegisterHarness))
	register.RawSetString("tool", L.NewFunction(vm.apiRegisterTool))
	register.RawSetString("workflow", L.NewFunction(vm.apiRegisterWorkflow))
	opent.RawSetString("register", register)

	opent.RawSetString("require", L.NewFunction(vm.apiRequire))
	opent.RawSetString("json", vm.jsonAPI())
	opent.RawSetString("log", vm.logAPI())
	opent.RawSetString("time", vm.timeAPI())
	opent.RawSetString("fs", vm.fsAPI())
	opent.RawSetString("event", vm.eventAPI())
	processAPI := L.NewTable()
	processAPI.RawSetString("spawn", L.NewFunction(vm.apiProcessSpawn))
	opent.RawSetString("process", processAPI)
	L.SetGlobal("opent", opent)
}

func (vm *VM) apiRegisterHarness(L *glua.LState) int {
	name, err := luaArgString(L, 1, "harness name")
	if err != nil {
		L.RaiseError("%s", err.Error())
		return 0
	}
	fn, ok := L.Get(2).(*glua.LFunction)
	if !ok {
		L.RaiseError("register.harness: factory must be a function")
		return 0
	}
	err = vm.registerHarness(HarnessRegistration{
		Extension: vm.Name,
		Name:      name,
		VM:        vm,
		Factory:   fn,
	})
	return luaResult(L, err)
}

func (vm *VM) apiRegisterTool(L *glua.LState) int {
	name, err := luaArgString(L, 1, "tool name")
	if err != nil {
		L.RaiseError("%s", err.Error())
		return 0
	}
	definition, ok := L.Get(2).(*glua.LTable)
	if !ok {
		L.RaiseError("register.tool: definition must be a table")
		return 0
	}
	fn, err := luaFunctionField(definition, "invoke")
	if err != nil {
		L.RaiseError("%s", err.Error())
		return 0
	}
	description := ""
	if value := definition.RawGetString("description"); value != glua.LNil {
		text, ok := value.(glua.LString)
		if !ok {
			L.RaiseError("register.tool: description must be a string")
			return 0
		}
		description = string(text)
	}
	err = vm.registerTool(ToolRegistration{
		Extension:   vm.Name,
		Name:        name,
		Description: description,
		VM:          vm,
		Invoke:      fn,
	})
	return luaResult(L, err)
}

func (vm *VM) apiRegisterWorkflow(L *glua.LState) int {
	name, err := luaArgString(L, 1, "workflow name")
	if err != nil {
		L.RaiseError("%s", err.Error())
		return 0
	}
	fn, ok := L.Get(2).(*glua.LFunction)
	if !ok {
		L.RaiseError("register.workflow: entry point must be a function")
		return 0
	}
	err = vm.registerWorkflow(WorkflowRegistration{
		Extension: vm.Name,
		Name:      name,
		VM:        vm,
		Run:       fn,
	})
	return luaResult(L, err)
}

func (vm *VM) apiRequire(L *glua.LState) int {
	name, err := luaArgString(L, 1, "module name")
	if err != nil {
		L.RaiseError("%s", err.Error())
		return 0
	}
	if !stringIn(vm.permissions.Modules, name) {
		L.RaiseError("module %q is not permitted by extension %q", name, vm.Name)
		return 0
	}
	if cached, ok := vm.loaded[name]; ok {
		L.Push(cached)
		return 1
	}
	path, err := vm.allowedPath(name + ".lua")
	if err != nil {
		L.RaiseError("module %q: %s", name, err.Error())
		return 0
	}
	data, err := os.ReadFile(path)
	if err != nil {
		L.RaiseError("module %q: %s", name, err.Error())
		return 0
	}
	top := L.GetTop()
	if err := L.DoString(string(data)); err != nil {
		L.SetTop(top)
		L.RaiseError("module %q: %s", name, err.Error())
		return 0
	}
	value := L.Get(top + 1)
	L.SetTop(top)
	if value == glua.LNil {
		L.RaiseError("module %q returned no value", name)
		return 0
	}
	vm.loaded[name] = value
	L.Push(value)
	return 1
}

func (vm *VM) allowedPath(name string) (string, error) {
	roots := append([]string{vm.root}, vm.permissions.Paths...)
	var firstErr error
	for _, root := range roots {
		if resolved, err := safePath(root, name); err == nil {
			return resolved, nil
		} else if firstErr == nil {
			firstErr = err
		}
	}
	if firstErr == nil {
		firstErr = fmt.Errorf("path %q is not permitted", name)
	}
	return "", firstErr
}

func (vm *VM) jsonAPI() *glua.LTable {
	L := vm.L
	api := L.NewTable()
	api.RawSetString("encode", L.NewFunction(func(L *glua.LState) int {
		value, err := luaToGo(L.Get(1))
		if err != nil {
			L.RaiseError("json.encode: %s", err.Error())
			return 0
		}
		data, err := json.Marshal(value)
		if err != nil {
			L.RaiseError("json.encode: %s", err.Error())
			return 0
		}
		L.Push(glua.LString(data))
		return 1
	}))
	api.RawSetString("decode", L.NewFunction(func(L *glua.LState) int {
		text, err := luaArgString(L, 1, "json.decode")
		if err != nil {
			L.RaiseError("%s", err.Error())
			return 0
		}
		var value any
		if err := json.Unmarshal([]byte(text), &value); err != nil {
			L.RaiseError("json.decode: %s", err.Error())
			return 0
		}
		L.Push(goToLua(L, value))
		return 1
	}))
	return api
}

func (vm *VM) logAPI() *glua.LTable {
	L := vm.L
	api := L.NewTable()
	for _, level := range []string{"info", "warn", "error"} {
		selected := level
		api.RawSetString(selected, L.NewFunction(func(L *glua.LState) int {
			parts := make([]string, 0, L.GetTop())
			for i := 1; i <= L.GetTop(); i++ {
				parts = append(parts, fmt.Sprint(L.Get(i)))
			}
			_, _ = fmt.Fprintf(stderr(), "extension %s [%s]: %s\n", vm.Name, selected, strings.Join(parts, " "))
			return 0
		}))
	}
	return api
}

func (vm *VM) timeAPI() *glua.LTable {
	L := vm.L
	api := L.NewTable()
	api.RawSetString("now", L.NewFunction(func(L *glua.LState) int {
		L.Push(glua.LNumber(time.Now().UTC().UnixNano() / int64(time.Millisecond)))
		return 1
	}))
	api.RawSetString("uuid", L.NewFunction(func(L *glua.LState) int {
		L.Push(glua.LString(core.NewID("lua").String()))
		return 1
	}))
	return api
}

func (vm *VM) fsAPI() *glua.LTable {
	L := vm.L
	api := L.NewTable()
	api.RawSetString("read", L.NewFunction(func(L *glua.LState) int {
		name, err := luaArgString(L, 1, "fs.read")
		if err != nil {
			L.RaiseError("%s", err.Error())
			return 0
		}
		resolved, err := vm.allowedPath(name)
		if err != nil {
			L.RaiseError("fs.read: %s", err.Error())
			return 0
		}
		data, err := os.ReadFile(resolved)
		if err != nil {
			L.RaiseError("fs.read: %s", err.Error())
			return 0
		}
		L.Push(glua.LString(data))
		return 1
	}))
	return api
}

func (vm *VM) eventAPI() *glua.LTable {
	L := vm.L
	api := L.NewTable()
	api.RawSetString("publish", L.NewFunction(func(L *glua.LState) int {
		table, ok := L.Get(1).(*glua.LTable)
		if !ok {
			L.RaiseError("event.publish: expected a table")
			return 0
		}
		e, err := parseEvent(table)
		if err != nil {
			L.RaiseError("event.publish: %s", err.Error())
			return 0
		}
		if !vm.eventAllowed(string(e.Type)) {
			L.RaiseError("event type %q is not permitted by extension %q", e.Type, vm.Name)
			return 0
		}
		if err := vm.Publish(e); err != nil {
			L.RaiseError("event.publish: %s", err.Error())
			return 0
		}
		L.Push(glua.LTrue)
		return 1
	}))
	api.RawSetString("subscribe", L.NewFunction(func(L *glua.LState) int {
		pattern, err := luaArgString(L, 1, "event.subscribe")
		if err != nil {
			L.RaiseError("%s", err.Error())
			return 0
		}
		if !vm.eventAllowed(pattern) {
			L.RaiseError("event pattern %q is not permitted by extension %q", pattern, vm.Name)
			return 0
		}
		fn, ok := L.Get(2).(*glua.LFunction)
		if !ok {
			L.RaiseError("event.subscribe: handler must be a function")
			return 0
		}
		if vm.bus == nil {
			L.RaiseError("event.subscribe: event bus is unavailable")
			return 0
		}
		sub := vm.bus.Subscribe(32)
		vm.trackSubscription(sub)
		go func() {
			for {
				select {
				case e := <-sub.C():
					matched, err := path.Match(pattern, string(e.Type))
					if err != nil || !matched {
						continue
					}
					_ = vm.Enqueue(func() {
						vm.L.SetContext(vm.ctx)
						top := vm.L.GetTop()
						vm.L.Push(fn)
						vm.L.Push(eventToLua(vm.L, e))
						if callErr := vm.L.PCall(1, 0, nil); callErr != nil {
							_, _ = fmt.Fprintf(stderr(), "extension %s event handler: %v\n", vm.Name, callErr)
						}
						vm.L.SetTop(top)
					})
				case <-sub.Done():
					return
				case <-vm.done:
					sub.Cancel()
					return
				}
			}
		}()
		stop := L.NewFunction(func(L *glua.LState) int {
			sub.Cancel()
			return 0
		})
		L.Push(stop)
		return 1
	}))
	return api
}

func (vm *VM) eventAllowed(name string) bool {
	for _, pattern := range vm.permissions.Events {
		if pattern == name {
			return true
		}
		if matched, err := path.Match(pattern, name); err == nil && matched {
			return true
		}
	}
	return false
}

var publishableEvents = map[string]event.Type{
	"agent.started":     event.AgentStarted,
	"agent.stopped":     event.AgentStopped,
	"message.started":   event.MessageStarted,
	"message.updated":   event.MessageUpdated,
	"message.completed": event.MessageCompleted,
	"tool.started":      event.ToolStarted,
	"tool.completed":    event.ToolCompleted,
	"agent.error":       event.AgentError,
	"process.exited":    event.ProcessExited,
}

func parseEvent(table *glua.LTable) (event.Event, error) {
	name, err := luaStringField(table, "type")
	if err != nil {
		return event.Event{}, err
	}
	typ, ok := publishableEvents[name]
	if !ok {
		return event.Event{}, fmt.Errorf("event type %q cannot be published by an extension", name)
	}
	e := event.New(typ)
	taskID, err := luaStringField(table, "task_id")
	if err != nil {
		return event.Event{}, err
	}
	e.TaskID = core.ID(taskID)
	if agentID, err := optionalStringField(table, "agent_id"); err != nil {
		return event.Event{}, err
	} else {
		e.AgentID = core.ID(agentID)
	}
	if sessionID, err := optionalStringField(table, "session_id"); err != nil {
		return event.Event{}, err
	} else {
		e.SessionID = core.ID(sessionID)
	}
	payload := table.RawGetString("payload")
	converted, err := luaToGo(payload)
	if err != nil {
		return event.Event{}, fmt.Errorf("payload: %w", err)
	}
	fields, _ := converted.(map[string]any)
	switch typ {
	case event.MessageStarted, event.MessageUpdated, event.MessageCompleted:
		e.Payload = event.MessagePayload{
			MessageID: core.ID(stringField(fields, "message_id")),
			Text:      stringField(fields, "text"),
		}
	case event.ToolStarted, event.ToolCompleted:
		e.Payload = event.ToolPayload{
			Name:   stringField(fields, "name"),
			Input:  stringField(fields, "input"),
			Output: stringField(fields, "output"),
		}
	case event.AgentError, event.ProcessExited:
		e.Payload = event.ErrorPayload{Message: stringField(fields, "message")}
	}
	return e, nil
}

func stringField(fields map[string]any, name string) string {
	value, ok := fields[name]
	if !ok {
		return ""
	}
	text, ok := value.(string)
	if !ok {
		return ""
	}
	return text
}

func optionalStringField(table *glua.LTable, field string) (string, error) {
	value := table.RawGetString(field)
	if value == glua.LNil {
		return "", nil
	}
	text, ok := value.(glua.LString)
	if !ok {
		return "", fmt.Errorf("field %q must be a string", field)
	}
	return string(text), nil
}

func (vm *VM) apiProcessSpawn(L *glua.LState) int {
	options, ok := L.Get(1).(*glua.LTable)
	if !ok {
		L.RaiseError("process.spawn: options must be a table")
		return 0
	}
	command, err := luaStringField(options, "command")
	if err != nil {
		L.RaiseError("%s", err.Error())
		return 0
	}
	if !stringIn(vm.permissions.Commands, command) {
		L.RaiseError("command %q is not permitted by extension %q", command, vm.Name)
		return 0
	}
	args, err := luaStringSliceField(options, "args")
	if err != nil {
		L.RaiseError("%s", err.Error())
		return 0
	}
	env, err := luaStringSliceField(options, "env")
	if err != nil {
		L.RaiseError("%s", err.Error())
		return 0
	}
	dir := ""
	if value := options.RawGetString("dir"); value != glua.LNil {
		text, ok := value.(glua.LString)
		if !ok {
			L.RaiseError("process.spawn: dir must be a string")
			return 0
		}
		dir, err = vm.allowedPath(string(text))
		if err != nil {
			L.RaiseError("process.spawn: dir: %s", err.Error())
			return 0
		}
	}
	var onStdout *glua.LFunction
	if value := options.RawGetString("on_stdout"); value != glua.LNil {
		fn, ok := value.(*glua.LFunction)
		if !ok {
			L.RaiseError("process.spawn: on_stdout must be a function")
			return 0
		}
		onStdout = fn
	}
	child, err := process.Start(process.Config{
		Command: command,
		Args:    args,
		Env:     env,
		Dir:     dir,
		Stderr:  io.Discard,
	})
	if err != nil {
		L.RaiseError("process.spawn: %s", err.Error())
		return 0
	}
	vm.trackProcess(child)
	if onStdout != nil {
		lines := child.Lines(vm.ctx)
		go func() {
			for line := range lines {
				if line.Err != nil {
					_, _ = fmt.Fprintf(stderr(), "extension %s process: %v\n", vm.Name, line.Err)
					continue
				}
				text := line.Text
				_ = vm.Enqueue(func() {
					vm.L.SetContext(vm.ctx)
					top := vm.L.GetTop()
					vm.L.Push(onStdout)
					vm.L.Push(glua.LString(text))
					if callErr := vm.L.PCall(1, 0, nil); callErr != nil {
						_, _ = fmt.Fprintf(stderr(), "extension %s stdout handler: %v\n", vm.Name, callErr)
					}
					vm.L.SetTop(top)
				})
			}
		}()
	}
	L.Push(processHandle(L, child))
	return 1
}

func processHandle(L *glua.LState, child *process.Process) *glua.LTable {
	methods := L.NewTable()
	methods.RawSetString("write", L.NewFunction(func(L *glua.LState) int {
		index := 1
		if _, ok := L.Get(1).(*glua.LTable); ok {
			index = 2 // called with colon syntax; the handle is argument one
		}
		line, err := luaArgString(L, index, "process.write")
		if err != nil {
			L.RaiseError("%s", err.Error())
			return 0
		}
		return luaResult(L, child.WriteLine(line))
	}))
	// close and cancel return immediately; waiting for a child belongs off the
	// extension VM dispatcher so one harness cannot stall its neighbours.
	methods.RawSetString("close", L.NewFunction(func(L *glua.LState) int {
		go func() { _ = child.Stop(time.Second) }()
		L.Push(glua.LTrue)
		return 1
	}))
	methods.RawSetString("cancel", L.NewFunction(func(L *glua.LState) int {
		go func() { _ = child.Kill() }()
		L.Push(glua.LTrue)
		return 1
	}))
	methods.RawSetString("pid", L.NewFunction(func(L *glua.LState) int {
		L.Push(glua.LNumber(child.PID()))
		return 1
	}))
	handle := L.NewTable()
	meta := L.NewTable()
	meta.RawSetString("__index", methods)
	L.SetMetatable(handle, meta)
	return handle
}

func luaStringSliceField(table *glua.LTable, field string) ([]string, error) {
	value := table.RawGetString(field)
	if value == glua.LNil {
		return nil, nil
	}
	list, ok := value.(*glua.LTable)
	if !ok {
		return nil, fmt.Errorf("field %q must be a list of strings", field)
	}
	result := make([]string, 0, list.Len())
	for i := 1; i <= list.Len(); i++ {
		text, ok := list.RawGetInt(i).(glua.LString)
		if !ok {
			return nil, fmt.Errorf("field %q contains a non-string value", field)
		}
		result = append(result, string(text))
	}
	return result, nil
}

func luaArgString(L *glua.LState, index int, label string) (string, error) {
	text, ok := L.Get(index).(glua.LString)
	if !ok || strings.TrimSpace(string(text)) == "" {
		return "", fmt.Errorf("%s: expected a non-empty string", label)
	}
	return string(text), nil
}
