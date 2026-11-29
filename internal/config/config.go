// Package config loads declarative configuration from JSON or a sandboxed Lua
// DSL. Both formats share the same validation and normalization.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/harness"
)

// HarnessConfig describes one harness available to agents. Name is the key in
// Config.Harnesses; Type selects a registered factory such as "linejson",
// "opencode", or "pi". A Lua harness(...) block is the declarative plugin entry point
// for any registered type.
type HarnessConfig struct {
	Type    string            `json:"type"`
	Command string            `json:"command,omitempty"`
	Args    []string          `json:"args,omitempty"`
	Env     []string          `json:"env,omitempty"`
	Dir     string            `json:"dir,omitempty"`
	Options map[string]string `json:"options,omitempty"`
}

// Spec converts the config entry into a protocol-independent harness spec.
func (h HarnessConfig) Spec() harness.Spec {
	return harness.Spec{
		Command: h.Command,
		Args:    h.Args,
		Env:     h.Env,
		Dir:     h.Dir,
		Options: h.Options,
	}
}

// Config is the complete declarative configuration.
type Config struct {
	DataDir        string                          `json:"data_dir,omitempty"`
	DatabasePath   string                          `json:"database_path,omitempty"`
	DefaultHarness string                          `json:"default_harness,omitempty"`
	MaxConcurrent  int                             `json:"max_concurrent,omitempty"`
	Harnesses      map[string]HarnessConfig        `json:"harnesses,omitempty"`
	Agents         map[string]core.AgentDefinition `json:"agents,omitempty"`
}

// Default returns a minimal configuration with local storage paths.
func Default() *Config {
	return &Config{
		DataDir:       ".openteam",
		DatabasePath:  ".openteam/openteam.db",
		MaxConcurrent: 1,
		Harnesses:     make(map[string]HarnessConfig),
		Agents:        make(map[string]core.AgentDefinition),
	}
}

// Load reads a config file. A .lua extension selects the Lua DSL; every other
// path is parsed as JSON. Missing values are filled with defaults; the map key
// of each agent is used as its name and as its ID when needed.
func Load(path string) (*Config, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("config: path is required")
	}
	if strings.EqualFold(filepath.Ext(path), ".lua") {
		return LoadLua(path)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: read %q: %w", path, err)
	}
	cfg := Default()
	if err := json.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("config: parse %q: %w", path, err)
	}
	normalize(cfg)
	return cfg, nil
}

// normalize fills derived fields shared by JSON and Lua loading.
func normalize(cfg *Config) {
	if cfg.Harnesses == nil {
		cfg.Harnesses = make(map[string]HarnessConfig)
	}
	if cfg.Agents == nil {
		cfg.Agents = make(map[string]core.AgentDefinition)
	}
	for name, def := range cfg.Agents {
		if def.Name == "" {
			def.Name = name
		}
		if def.ID.Empty() {
			def.ID = core.ID(name)
		}
		if def.Harness == "" {
			def.Harness = cfg.DefaultHarness
		}
		if def.CreatedAt.IsZero() {
			def.CreatedAt = def.CreatedAt.UTC()
		}
		cfg.Agents[name] = def
	}
}

// Validate checks references between agents and harnesses.
func (c *Config) Validate() error {
	if c.DatabasePath == "" && c.DataDir == "" {
		return errors.New("config: database_path or data_dir is required")
	}
	if c.MaxConcurrent < 0 {
		return errors.New("config: max_concurrent cannot be negative")
	}
	for name, entry := range c.Harnesses {
		if strings.TrimSpace(entry.Type) == "" {
			return fmt.Errorf("config: harness %q has no type", name)
		}
	}
	for name, def := range c.Agents {
		if err := def.Validate(); err != nil {
			return fmt.Errorf("config: agent %q: %w", name, err)
		}
		if _, ok := c.Harnesses[def.Harness]; !ok {
			return fmt.Errorf("config: agent %q references unknown harness %q", name, def.Harness)
		}
	}
	return nil
}

// DBPath returns the configured database path or a path inside DataDir.
func (c *Config) DBPath() string {
	if c.DatabasePath != "" {
		return c.DatabasePath
	}
	return c.DataDir + "/openteam.db"
}
