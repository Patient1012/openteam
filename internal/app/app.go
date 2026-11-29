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

	"github.com/noah/openteam/internal/config"
	"github.com/noah/openteam/internal/coordinator"
	"github.com/noah/openteam/internal/core"
	"github.com/noah/openteam/internal/event"
	"github.com/noah/openteam/internal/harness"
	"github.com/noah/openteam/internal/harness/linejson"
	"github.com/noah/openteam/internal/harness/mock"
	"github.com/noah/openteam/internal/message"
	"github.com/noah/openteam/internal/store"
)

// App wires configuration, persistence, events, harnesses, and coordination.
type App struct {
	Config      *config.Config
	Bus         *event.Bus
	Store       store.Store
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

	registry := harness.NewRegistry()
	if err := registry.Register("linejson", func(spec harness.Spec) (harness.Harness, error) {
		return linejson.New("linejson", spec, capabilitiesFromOptions(spec.Options)), nil
	}); err != nil {
		_ = st.Close()
		return nil, err
	}
	if err := registry.Register("mock", func(harness.Spec) (harness.Harness, error) {
		return mock.New(), nil
	}); err != nil {
		_ = st.Close()
		return nil, err
	}

	bus := event.NewBus()
	coord := coordinator.New(&resolver{cfg: cfg, registry: registry}, st, bus)
	return &App{
		Config:      cfg,
		Bus:         bus,
		Store:       st,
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

// Close releases the bus and database. Callers should stop agents before this.
func (a *App) Close() error {
	a.Bus.Close()
	return a.Store.Close()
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
