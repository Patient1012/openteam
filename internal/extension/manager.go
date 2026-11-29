package extension

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"

	"github.com/Patient1012/openteam/internal/config"
	"github.com/Patient1012/openteam/internal/event"
	glua "github.com/yuin/gopher-lua"
)

// Extension is one loaded Lua extension and its interpreter.
type Extension struct {
	Name     string
	Dir      string
	Manifest *Manifest
	VM       *VM
}

type candidate struct {
	config   config.ExtensionConfig
	dir      string
	manifest *Manifest
}

// Manager loads and owns Lua extensions. It is created before the harness
// registry is resolved so Lua factories are available to the app.
type Manager struct {
	bus  *event.Bus
	mu   sync.RWMutex
	load []*Extension
	byID map[string]*Extension
}

// NewManager creates an empty extension manager.
func NewManager(bus *event.Bus) *Manager {
	return &Manager{bus: bus, byID: make(map[string]*Extension)}
}

// Load discovers, validates, and initializes extensions in dependency order.
func (m *Manager) Load(ctx context.Context, configs []config.ExtensionConfig) error {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	if len(m.load) > 0 {
		m.mu.Unlock()
		return errors.New("extension: manager already loaded")
	}
	m.mu.Unlock()
	if len(configs) == 0 {
		return nil
	}

	candidates := make([]candidate, 0, len(configs))
	byName := make(map[string]candidate, len(configs))
	for _, cfg := range configs {
		dir, err := filepathAbs(cfg.Path)
		if err != nil {
			return fmt.Errorf("extension %q: resolve path: %w", cfg.Name, err)
		}
		manifest, err := loadManifest(ctx, dir)
		if err != nil {
			return err
		}
		if manifest.Name != cfg.Name {
			return fmt.Errorf("extension %q: manifest declares name %q", cfg.Name, manifest.Name)
		}
		if _, exists := byName[cfg.Name]; exists {
			return fmt.Errorf("extension %q defined twice", cfg.Name)
		}
		item := candidate{config: cfg, dir: dir, manifest: manifest}
		candidates = append(candidates, item)
		byName[cfg.Name] = item
	}

	ordered, err := orderCandidates(candidates, byName)
	if err != nil {
		return err
	}

	loaded := make([]*Extension, 0, len(ordered))
	failed := func() {
		for i := len(loaded) - 1; i >= 0; i-- {
			_ = loaded[i].VM.Close()
		}
	}
	for _, item := range ordered {
		// The VM outlives the load call; its own Close cancels the context.
		vm, err := NewVM(context.Background(), item.manifest.Name, item.dir, item.manifest.Permissions, m.bus)
		if err != nil {
			failed()
			return err
		}
		entryPath, err := safePath(item.dir, item.manifest.Entry)
		if err != nil {
			_ = vm.Close()
			failed()
			return fmt.Errorf("extension %q: entry: %w", item.manifest.Name, err)
		}
		source, err := os.ReadFile(entryPath)
		if err != nil {
			_ = vm.Close()
			failed()
			return fmt.Errorf("extension %q: read entry: %w", item.manifest.Name, err)
		}
		if err := vm.DoString(ctx, string(source)); err != nil {
			_ = vm.Close()
			failed()
			return fmt.Errorf("extension %q: initialize: %w", item.manifest.Name, err)
		}
		loaded = append(loaded, &Extension{
			Name:     item.manifest.Name,
			Dir:      item.dir,
			Manifest: item.manifest,
			VM:       vm,
		})
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	for _, ext := range loaded {
		m.load = append(m.load, ext)
		m.byID[ext.Name] = ext
	}
	return nil
}

func orderCandidates(candidates []candidate, byName map[string]candidate) ([]candidate, error) {
	const (
		visiting = 1
		visited  = 2
	)
	state := make(map[string]int, len(candidates))
	ordered := make([]candidate, 0, len(candidates))
	var visit func(string) error
	visit = func(name string) error {
		switch state[name] {
		case visiting:
			return fmt.Errorf("extension dependency cycle at %q", name)
		case visited:
			return nil
		}
		item, ok := byName[name]
		if !ok {
			return fmt.Errorf("unknown extension %q", name)
		}
		state[name] = visiting
		for _, dep := range item.manifest.Requires {
			if _, ok := byName[dep]; !ok {
				return fmt.Errorf("extension %q requires unknown extension %q", name, dep)
			}
			if err := visit(dep); err != nil {
				return err
			}
		}
		state[name] = visited
		ordered = append(ordered, item)
		return nil
	}
	for _, item := range candidates {
		if err := visit(item.manifest.Name); err != nil {
			return nil, err
		}
	}
	return ordered, nil
}

func filepathAbs(path string) (string, error) {
	if path == "" {
		return "", errors.New("empty path")
	}
	return filepath.Abs(path)
}

// HarnessRegistrations returns every Lua harness factory in load order.
func (m *Manager) HarnessRegistrations() []HarnessRegistration {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var result []HarnessRegistration
	for _, ext := range m.load {
		result = append(result, ext.VM.harnessRegistrations()...)
	}
	sort.SliceStable(result, func(i, j int) bool {
		if result[i].Extension == result[j].Extension {
			return result[i].Name < result[j].Name
		}
		return result[i].Extension < result[j].Extension
	})
	return result
}

// InvokeTool calls a Lua tool registered by an extension.
func (m *Manager) InvokeTool(ctx context.Context, name string, input any) (any, error) {
	m.mu.RLock()
	extensions := append([]*Extension(nil), m.load...)
	m.mu.RUnlock()
	for _, ext := range extensions {
		reg, ok := ext.VM.toolRegistration(name)
		if !ok {
			continue
		}
		values, err := ext.VM.Call(ctx, reg.Invoke, goToLua(ext.VM.L, input))
		if err != nil {
			return nil, err
		}
		if len(values) == 0 || values[0] == glua.LNil {
			return nil, nil
		}
		return luaToGo(values[0])
	}
	return nil, fmt.Errorf("extension: unknown tool %q", name)
}

// RunWorkflow calls a Lua workflow registered by an extension.
func (m *Manager) RunWorkflow(ctx context.Context, name string, input any) (any, error) {
	m.mu.RLock()
	extensions := append([]*Extension(nil), m.load...)
	m.mu.RUnlock()
	for _, ext := range extensions {
		reg, ok := ext.VM.workflowRegistration(name)
		if !ok {
			continue
		}
		values, err := ext.VM.Call(ctx, reg.Run, goToLua(ext.VM.L, input))
		if err != nil {
			return nil, err
		}
		if len(values) == 0 || values[0] == glua.LNil {
			return nil, nil
		}
		return luaToGo(values[0])
	}
	return nil, fmt.Errorf("extension: unknown workflow %q", name)
}

// Close shuts down extension VMs in reverse load order.
func (m *Manager) Close() error {
	m.mu.Lock()
	extensions := m.load
	m.load = nil
	m.byID = make(map[string]*Extension)
	m.mu.Unlock()
	var errs []error
	for i := len(extensions) - 1; i >= 0; i-- {
		if err := extensions[i].VM.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
