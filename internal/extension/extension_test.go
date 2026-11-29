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
