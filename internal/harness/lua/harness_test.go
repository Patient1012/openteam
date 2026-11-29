package lua_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Patient1012/openteam/internal/config"
	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/event"
	"github.com/Patient1012/openteam/internal/extension"
	"github.com/Patient1012/openteam/internal/harness"
	luaharness "github.com/Patient1012/openteam/internal/harness/lua"
	"github.com/Patient1012/openteam/internal/message"
)

const harnessInit = `
opent.register.harness("fixture", function(spec)
    local req
    return {
        capabilities = function()
            return {streaming = true, tools = true, interrupt = true, sessions = true}
        end,
        start = function(request)
            req = request
            return {id = "lua-session"}
        end,
        send = function(ref, msg)
            opent.event.publish({
                type = "message.started",
                task_id = req.task_id,
                agent_id = req.agent_id,
                session_id = req.session_id,
                payload = {message_id = msg.id, text = msg.text},
            })
            opent.event.publish({
                type = "message.updated",
                task_id = req.task_id,
                payload = {message_id = msg.id, text = "partial"},
            })
            opent.event.publish({
                type = "message.completed",
                task_id = req.task_id,
                payload = {message_id = msg.id, text = msg.text},
            })
        end,
        stop = function(ref) end,
        close = function() end,
        list_sessions = function() return {{id = "s1"}, "s2"} end,
        resume_session = function(ref) end,
        delete_session = function(ref) end,
    }
end)
`

func writeExtension(t *testing.T, init string) *extension.Manager {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "fixture")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	manifest := `
extension {
    name = "fixture",
    permissions = {events = {"message.*", "agent.*"}},
}
`
	for name, source := range map[string]string{"manifest.lua": manifest, "init.lua": init} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(source), 0o600); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
	}
	manager := extension.NewManager(event.NewBus())
	if err := manager.Load(context.Background(), []config.ExtensionConfig{{Name: "fixture", Path: dir}}); err != nil {
		t.Fatalf("load: %v", err)
	}
	t.Cleanup(func() { _ = manager.Close() })
	return manager
}

func factory(t *testing.T, manager *extension.Manager) *luaharness.Factory {
	t.Helper()
	regs := manager.HarnessRegistrations()
	if len(regs) != 1 {
		t.Fatalf("registrations: %+v", regs)
	}
	return luaharness.NewFactory(regs[0])
}

func TestFactoryCapabilitiesAndSessionManager(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	f := factory(t, writeExtension(t, harnessInit))
	h, err := f.Create(harness.Spec{})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	defer func() { _ = h.Close() }()
	caps := h.Capabilities()
	if !caps.Streaming || !caps.Tools || !caps.Interrupt || !caps.Sessions {
		t.Fatalf("capabilities: %+v", caps)
	}
	sessions, ok := h.(harness.SessionManager)
	if !ok {
		t.Fatal("harness does not implement SessionManager")
	}
	refs, err := sessions.ListSessions(ctx)
	if err != nil {
		t.Fatalf("list sessions: %v", err)
	}
	if len(refs) != 2 || refs[0].ID != "s1" || refs[1].ID != "s2" {
		t.Fatalf("sessions: %+v", refs)
	}
	if err := sessions.ResumeSession(ctx, refs[0]); err != nil {
		t.Fatalf("resume: %v", err)
	}
	if err := sessions.DeleteSession(ctx, refs[0]); err != nil {
		t.Fatalf("delete: %v", err)
	}
}

func TestFactoryRejectsUnsupportedCapabilities(t *testing.T) {
	cases := map[string]string{
		"missing session methods": `opent.register.harness("fixture", function()
            return {
                capabilities = function() return {sessions = true} end,
                start = function() return "s" end, send = function() end,
                stop = function() end, close = function() end,
            }
        end)`,
		"unknown capability": `opent.register.harness("fixture", function()
            return {
                capabilities = function() return {teleport = true} end,
                start = function() return "s" end, send = function() end,
                stop = function() end, close = function() end,
            }
        end)`,
	}
	for name, init := range cases {
		t.Run(name, func(t *testing.T) {
			f := factory(t, writeExtension(t, init))
			if _, err := f.Create(harness.Spec{}); err == nil {
				t.Fatal("expected factory error")
			}
		})
	}
}

func TestConcurrentInstancesUseSerializedVM(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	f := factory(t, writeExtension(t, harnessInit))

	const instances = 4
	var wg sync.WaitGroup
	errs := make(chan error, instances)
	for i := 0; i < instances; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			h, err := f.Create(harness.Spec{})
			if err != nil {
				errs <- err
				return
			}
			defer func() { _ = h.Close() }()
			taskID := core.ID("task_" + strconv.Itoa(i))
			ref, err := h.Start(ctx, harness.StartRequest{
				AgentID: "agent", SessionID: "session", TaskID: taskID,
			})
			if err != nil {
				errs <- err
				return
			}
			events, err := h.Events(ctx)
			if err != nil {
				errs <- err
				return
			}
			msg, err := message.New(message.RoleUser, "hello")
			if err != nil {
				errs <- err
				return
			}
			if err := h.Send(ctx, ref, msg); err != nil {
				errs <- err
				return
			}
			for {
				select {
				case e := <-events:
					if e.Type == event.MessageCompleted && e.TaskID == taskID {
						return
					}
				case <-ctx.Done():
					errs <- ctx.Err()
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("instance: %v", err)
	}
}

func TestFactoryErrorFromLua(t *testing.T) {
	init := `opent.register.harness("fixture", function()
        error("bad spec")
    end)`
	f := factory(t, writeExtension(t, init))
	_, err := f.Create(harness.Spec{})
	if err == nil || !strings.Contains(err.Error(), "bad spec") {
		t.Fatalf("expected Lua error, got %v", err)
	}
}
