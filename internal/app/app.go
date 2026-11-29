// Package app is the composition root of the Go core. Clients such as the CLI
// (and later a TUI or API) use App and subscribe to its event bus.
package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Patient1012/openteam/internal/config"
	"github.com/Patient1012/openteam/internal/coordinator"
	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/event"
	"github.com/Patient1012/openteam/internal/extension"
	"github.com/Patient1012/openteam/internal/harness"
	"github.com/Patient1012/openteam/internal/harness/linejson"
	"github.com/Patient1012/openteam/internal/harness/lua"
	"github.com/Patient1012/openteam/internal/harness/mock"
	"github.com/Patient1012/openteam/internal/harness/opencode"
	"github.com/Patient1012/openteam/internal/harness/pi"
	"github.com/Patient1012/openteam/internal/message"
	"github.com/Patient1012/openteam/internal/store"
)

// App wires configuration, persistence, events, harnesses, and coordination.
type App struct {
	Config      *config.Config
	Bus         *event.Bus
	Store       store.Store
	Extensions  *extension.Manager
	Coordinator *coordinator.Coordinator
}

// New builds an App from validated configuration.
func New(cfg *config.Config) (*App, error) {
	if cfg == nil {
		return nil, errors.New("app: config is required")
	}
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("app: invalid config: %w", err)
	}
	dbPath := cfg.DBPath()
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		return nil, fmt.Errorf("app: create data directory: %w", err)
	}
	st, err := store.OpenSQLite(dbPath)
	if err != nil {
		return nil, err
	}

	bus := event.NewBus()
	fail := func(err error) (*App, error) {
		_ = st.Close()
		bus.Close()
		return nil, err
	}

	registry := harness.NewRegistry()
	if err := registry.Register("linejson", func(spec harness.Spec) (harness.Harness, error) {
		return linejson.New("linejson", spec, capabilitiesFromOptions(spec.Options)), nil
	}); err != nil {
		return fail(err)
	}
	if err := registry.Register("mock", func(harness.Spec) (harness.Harness, error) {
		return mock.New(), nil
	}); err != nil {
		return fail(err)
	}
	if err := registry.Register("opencode", func(spec harness.Spec) (harness.Harness, error) {
		h, err := opencode.New("opencode", spec, opencode.CapabilitiesFromOptions(spec.Options))
		if err != nil {
			return nil, err
		}
		return h, nil
	}); err != nil {
		return fail(err)
	}
	if err := registry.Register("pi", func(spec harness.Spec) (harness.Harness, error) {
		h, err := pi.New("pi", spec, pi.CapabilitiesFromOptions(spec.Options))
		if err != nil {
			return nil, err
		}
		return h, nil
	}); err != nil {
		return fail(err)
	}

	extensions := extension.NewManager(bus)
	loadCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := extensions.Load(loadCtx, cfg.Extensions); err != nil {
		_ = extensions.Close()
		return fail(fmt.Errorf("app: load extensions: %w", err))
	}
	for _, registration := range extensions.HarnessRegistrations() {
		if err := registry.Register(registration.Name, lua.NewFactory(registration)); err != nil {
			_ = extensions.Close()
			return fail(fmt.Errorf("app: register Lua harness %q: %w", registration.Name, err))
		}
	}

	lookup := &resolver{cfg: cfg, registry: registry}
	coord := coordinator.New(lookup, st, bus,
		coordinator.WithMaxConcurrent(cfg.MaxConcurrent),
		coordinator.WithDefinitions(lookup))
	return &App{
		Config:      cfg,
		Bus:         bus,
		Store:       st,
		Extensions:  extensions,
		Coordinator: coord,
	}, nil
}

// Definition returns a configured agent definition by name.
func (a *App) Definition(name string) (core.AgentDefinition, error) {
	def, ok := a.Config.Agents[name]
	if !ok {
		return core.AgentDefinition{}, fmt.Errorf("app: unknown agent %q", name)
	}
	return def, nil
}

// Run sends one user message to a configured agent and returns its task.
func (a *App) Run(ctx context.Context, agentName, text string) (*core.Task, error) {
	def, err := a.Definition(agentName)
	if err != nil {
		return nil, err
	}
	msg, err := message.New(message.RoleUser, text)
	if err != nil {
		return nil, err
	}
	return a.Coordinator.Execute(ctx, coordinator.Request{Definition: def, Message: msg})
}

// Submit queues a task for the asynchronous worker pool.
func (a *App) Submit(ctx context.Context, agentName, text string) (*core.Task, error) {
	def, err := a.Definition(agentName)
	if err != nil {
		return nil, err
	}
	msg, err := message.New(message.RoleUser, text)
	if err != nil {
		return nil, err
	}
	return a.Coordinator.Submit(ctx, coordinator.Request{Definition: def, Message: msg})
}

// Delegate queues a child task linked to an existing parent task.
func (a *App) Delegate(ctx context.Context, parentID core.ID, agentName, text string) (*core.Task, error) {
	def, err := a.Definition(agentName)
	if err != nil {
		return nil, err
	}
	msg, err := message.New(message.RoleUser, text)
	if err != nil {
		return nil, err
	}
	return a.Coordinator.Delegate(ctx, parentID, coordinator.Request{Definition: def, Message: msg})
}

// Status returns the persisted state of a task.
func (a *App) Status(ctx context.Context, id core.ID) (*core.Task, error) {
	return a.Coordinator.Status(ctx, id)
}

// Serve starts the async worker pool and blocks until Shutdown or context
// cancellation. It is separate from Run, which executes a single task inline.
func (a *App) Serve(ctx context.Context) error {
	return a.Coordinator.Run(ctx)
}

// Shutdown stops the worker pool and cancels in-flight tasks.
func (a *App) Shutdown(ctx context.Context) error {
	return a.Coordinator.Shutdown(ctx)
}

// Close shuts down coordination, extensions, the bus, and the database.
func (a *App) Close() error {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = a.Coordinator.Shutdown(shutdownCtx)
	var errs []error
	if a.Extensions != nil {
		if err := a.Extensions.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	a.Bus.Close()
	if err := a.Store.Close(); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// resolver creates a fresh harness instance per task in Phase 1. Caching can be
// added later once adapters support multiple concurrent sessions.
type resolver struct {
	cfg      *config.Config
	registry *harness.Registry
}

func (r *resolver) HarnessFor(_ context.Context, name string) (harness.Harness, error) {
	entry, ok := r.cfg.Harnesses[name]
	if !ok {
		return nil, fmt.Errorf("app: unknown harness config %q", name)
	}
	return r.registry.Create(entry.Type, entry.Spec())
}

// DefinitionFor supports recovery of persisted tasks after a restart.
func (r *resolver) DefinitionFor(_ context.Context, id core.ID) (core.AgentDefinition, error) {
	if def, ok := r.cfg.Agents[string(id)]; ok {
		return def, nil
	}
	for _, def := range r.cfg.Agents {
		if def.ID == id {
			return def, nil
		}
	}
	return core.AgentDefinition{}, fmt.Errorf("app: unknown agent definition %q", id)
}

func capabilitiesFromOptions(options map[string]string) harness.Capabilities {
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
		Sessions:      boolOption("sessions", false),
		Tools:         boolOption("tools", true),
		Interrupt:     boolOption("interrupt", false),
		ManagedModels: boolOption("managed_models", true),
	}
}
