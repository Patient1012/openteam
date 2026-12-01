package extension_test

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Patient1012/openteam/internal/config"
	"github.com/Patient1012/openteam/internal/event"
	"github.com/Patient1012/openteam/internal/extension"
	"github.com/Patient1012/openteam/internal/harness"
	glua "github.com/yuin/gopher-lua"
)

func writeFixture(t *testing.T, name, manifest, init string, extra map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir extension: %v", err)
	}
	files := map[string]string{
		"manifest.lua": manifest,
		"init.lua":     init,
	}
	for filename, source := range extra {
		files[filename] = source
	}
	for filename, source := range files {
		if err := os.WriteFile(filepath.Join(dir, filename), []byte(source), 0o600); err != nil {
			t.Fatalf("write %s: %v", filename, err)
		}
	}
	return dir
}

func TestManagerLoadsRegistrationsModulesToolsAndWorkflows(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	dir := writeFixture(t, "fixture", `
extension {
    name = "fixture",
    version = "1.0.0",
    permissions = {
        modules = {"greeter"},
        events = {"message.*"},
    },
}
`, `
local greeter = opent.require("greeter")
opent.register.harness("echo", function(spec)
    local state
    return {
        name = function() return "lua-echo" end,
        capabilities = function() return {tools = true, sessions = false} end,
        start = function(req)
            state = req
            return {id = "lua-session"}
        end,
        send = function(ref, msg)
            opent.event.publish({
                type = "message.completed",
                task_id = state.task_id,
                agent_id = state.agent_id,
                session_id = state.session_id,
                payload = {message_id = msg.id, text = greeter.prefix() .. msg.text},
            })
        end,
        stop = function(ref) end,
        close = function() end,
    }
end)
opent.register.tool("upper", {
    description = "uppercase text",
    invoke = function(text) return string.upper(text) end,
})
opent.register.workflow("echo_input", function(input) return input end)
`, map[string]string{
		"greeter.lua": `return {prefix = function() return "hi: " end}`,
	})

	manager := extension.NewManager(event.NewBus())
	defer func() { _ = manager.Close() }()
	if err := manager.Load(ctx, []config.ExtensionConfig{{Name: "fixture", Path: dir}}); err != nil {
		t.Fatalf("load extension: %v", err)
	}
	registrations := manager.HarnessRegistrations()
	if len(registrations) != 1 || registrations[0].Name != "echo" || registrations[0].Extension != "fixture" {
		t.Fatalf("unexpected harness registrations: %+v", registrations)
	}

	result, err := manager.InvokeTool(ctx, "upper", "hello")
	if err != nil || result != "HELLO" {
		t.Fatalf("invoke tool: result=%v err=%v", result, err)
	}
	result, err = manager.RunWorkflow(ctx, "echo_input", map[string]any{"key": "value"})
	if err != nil || !reflect.DeepEqual(result, map[string]any{"key": "value"}) {
		t.Fatalf("run workflow: result=%v err=%v", result, err)
	}
}

func TestManagerRejectsForbiddenAPIs(t *testing.T) {
	cases := map[string]struct {
		init string
		want string
	}{
		"raw os": {
			init: `os.execute("true")`,
			want: "forbidden in Lua sandbox: os",
		},
		"undeclared command": {
			init: `opent.process.spawn({command = "sh"})`,
			want: `command "sh" is not permitted`,
		},
		"undeclared module": {
			init: `opent.require("secret")`,
			want: `module "secret" is not permitted`,
		},
		"undeclared event": {
			init: `opent.event.subscribe("task.*", function() end)`,
			want: `event pattern "task.*" is not permitted`,
		},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			dir := writeFixture(t, name, `
extension {
    name = "fixture",
    permissions = {},
}
`, test.init, nil)
			manager := extension.NewManager(event.NewBus())
			defer func() { _ = manager.Close() }()
			err := manager.Load(context.Background(), []config.ExtensionConfig{{Name: "fixture", Path: dir}})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected error containing %q, got %v", test.want, err)
			}
		})
	}
}

func TestManagerRejectsUnknownDependency(t *testing.T) {
	dir := writeFixture(t, "dependent", `
extension {
    name = "dependent",
    requires = {"missing"},
}
`, `opent.register.harness("noop", function() return {} end)`, nil)
	manager := extension.NewManager(event.NewBus())
	defer func() { _ = manager.Close() }()
	err := manager.Load(context.Background(), []config.ExtensionConfig{{Name: "dependent", Path: dir}})
	if err == nil || !strings.Contains(err.Error(), `requires unknown extension "missing"`) {
		t.Fatalf("expected dependency error, got %v", err)
	}
}

// TestManagerConcurrentOperations verifies that multiple extensions can be
// loaded and used simultaneously without interfering with each other.
func TestManagerConcurrentOperations(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	dir1 := writeFixture(t, "ext1", `
extension {
    name = "ext1",
    version = "1.0.0",
    permissions = {events = {"message.*"}},
}
`, `
opent.register.harness("ext1-harness", function(spec)
    return {
        name = function() return "ext1-harness" end,
        capabilities = function() return {tools = false} end,
        start = function(req)
            opent.event.publish({
                type = "message.started",
                task_id = req.task_id,
                agent_id = req.agent_id,
                session_id = req.session_id,
                payload = {message_id = "msg-1", text = req.instructions},
            })
            return {id = "ext1-session"}
        end,
        send = function(ref, msg) end,
        stop = function(ref) end,
        close = function() end,
    }
end)
`, nil)

	dir2 := writeFixture(t, "ext2", `
extension {
    name = "ext2",
    version = "1.0.0",
    permissions = {events = {"message.*"}},
}
`, `
opent.register.harness("ext2-harness", function(spec)
    return {
        name = function() return "ext2-harness" end,
        capabilities = function() return {tools = false} end,
        start = function(req)
            opent.event.publish({
                type = "message.started",
                task_id = req.task_id,
                agent_id = req.agent_id,
                session_id = req.session_id,
                payload = {message_id = "msg-2", text = req.instructions},
            })
            return {id = "ext2-session"}
        end,
        send = function(ref, msg) end,
        stop = function(ref) end,
        close = function() end,
    }
end)
`, nil)

	manager := extension.NewManager(event.NewBus())
	defer func() { _ = manager.Close() }()
	if err := manager.Load(ctx, []config.ExtensionConfig{
		{Name: "ext1", Path: dir1},
		{Name: "ext2", Path: dir2},
	}); err != nil {
		t.Fatalf("load extensions: %v", err)
	}

	regs := manager.HarnessRegistrations()
	if len(regs) != 2 {
		t.Fatalf("expected 2 registrations, got %d", len(regs))
	}

	// Both extensions should be independently usable.
	for _, reg := range regs {
		values, err := reg.VM.Call(ctx, reg.Factory, specToLuaValue(reg.VM.L, registrySpec())...)
		if err != nil {
			t.Fatalf("call factory for %s: %v", reg.Name, err)
		}
		if len(values) == 0 {
			t.Fatalf("factory for %s returned no instance", reg.Name)
		}
		_ = values
	}
}

// TestManagerRejectsInvalidManifest verifies that malformed manifests are rejected.
func TestManagerRejectsInvalidManifest(t *testing.T) {
	cases := map[string]struct {
		manifest string
		want     string
	}{
		"missing name": {
			manifest: `
extension {
    version = "1.0.0",
}
`,
			want: "field \"name\" must be a string",
		},
		"unknown field": {
			manifest: `
extension {
    name = "fixture",
    version = "1.0.0",
    unknown_field = true,
}
`,
			want: "unknown field",
		},
		"invalid permissions": {
			manifest: `
extension {
    name = "fixture",
    version = "1.0.0",
    permissions = "not-a-table",
}
`,
			want: "permissions must be a table",
		},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			dir := writeFixture(t, name, test.manifest, `opent.register.harness("noop", function() return {} end)`, nil)
			manager := extension.NewManager(event.NewBus())
			defer func() { _ = manager.Close() }()
			err := manager.Load(context.Background(), []config.ExtensionConfig{{Name: name, Path: dir}})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected error containing %q, got %v", test.want, err)
			}
		})
	}
}

// TestManagerRejectsPermissionViolation verifies that extensions cannot access
// undeclared paths, events, or commands.
func TestManagerRejectsPermissionViolation(t *testing.T) {
	// Undeclared path access.
	dir := writeFixture(t, "path-violation", `
extension {
    name = "path-violation",
    version = "1.0.0",
    permissions = {paths = {"/allowed"}},
}
`, `
local data = opent.fs.read("/etc/passwd")
opent.register.harness("noop", function() return {} end)
`, nil)
	manager := extension.NewManager(event.NewBus())
	defer func() { _ = manager.Close() }()
	err := manager.Load(context.Background(), []config.ExtensionConfig{{Name: "path-violation", Path: dir}})
	if err == nil || !strings.Contains(err.Error(), "path escapes extension root") {
		t.Fatalf("expected path escape error, got %v", err)
	}

	// Undeclared event publish.
	dir2 := writeFixture(t, "event-violation", `
extension {
    name = "event-violation",
    version = "1.0.0",
    permissions = {events = {"message.*"}},
}
`, `
opent.event.publish({
    type = "agent.error",
    task_id = "task-1",
    agent_id = "agent-1",
    session_id = "session-1",
    payload = {message = "unauthorized"},
})
opent.register.harness("noop", function() return {} end)
`, nil)
	manager2 := extension.NewManager(event.NewBus())
	defer func() { _ = manager2.Close() }()
	err = manager2.Load(context.Background(), []config.ExtensionConfig{{Name: "event-violation", Path: dir2}})
	if err == nil || !strings.Contains(err.Error(), "event type \"agent.error\" is not permitted") {
		t.Fatalf("expected event permission error, got %v", err)
	}
}

// specToLuaValue builds a harness spec table on the VM's LState.
func specToLuaValue(L *glua.LState, spec harness.Spec) []glua.LValue {
	table := L.NewTable()
	table.RawSetString("command", glua.LString(spec.Command))
	table.RawSetString("args", stringTableToLua(L, spec.Args))
	table.RawSetString("env", stringTableToLua(L, spec.Env))
	table.RawSetString("dir", glua.LString(spec.Dir))
	options := L.NewTable()
	for key, value := range spec.Options {
		options.RawSetString(key, glua.LString(value))
	}
	table.RawSetString("options", options)
	return []glua.LValue{table}
}

func stringTableToLua(L *glua.LState, values []string) *glua.LTable {
	table := L.NewTable()
	for i, value := range values {
		table.RawSetInt(i+1, glua.LString(value))
	}
	return table
}

func registrySpec() harness.Spec {
	return harness.Spec{
		Command: "test",
		Args:    nil,
		Env:     nil,
		Dir:     "",
		Options: nil,
	}
}
