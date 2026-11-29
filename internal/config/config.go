// Package config loads OpenTeam configuration and extension declarations from
// a sandboxed Lua script. Lua is the only configuration language.
package config

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/harness"
)

// HarnessConfig describes one harness available to agents. Name is the key in
// Config.Harnesses; Type selects a registered Go or Lua harness factory.
type HarnessConfig struct {
	Type     string            `json:"type"`
	Command  string            `json:"command,omitempty"`
	Args     []string          `json:"args,omitempty"`
	Env      []string          `json:"env,omitempty"`
	Dir      string            `json:"dir,omitempty"`
	Options  map[string]string `json:"options,omitempty"`
	Settings map[string]any    `json:"settings,omitempty"`
}

// Spec converts the config entry into a protocol-independent harness spec.
func (h HarnessConfig) Spec() harness.Spec {
	return harness.Spec{
		Command:  h.Command,
		Args:     h.Args,
		Env:      h.Env,
		Dir:      h.Dir,
		Options:  h.Options,
		Settings: h.Settings,
	}
}

// ExtensionConfig declares a Lua extension to load before harness resolution.
type ExtensionConfig struct {
	Name    string         `json:"name"`
	Path    string         `json:"path"`
	Options map[string]any `json:"options,omitempty"`
}

// TeamDefinition groups configured agents for Lua workflows.
type TeamDefinition struct {
	ID           core.ID        `json:"id"`
	Name         string         `json:"name"`
	Members      []string       `json:"members,omitempty"`
	Instructions string         `json:"instructions,omitempty"`
	Config       map[string]any `json:"config,omitempty"`
}

// Config is the complete configuration produced by a Lua script.
type Config struct {
	DataDir        string                          `json:"data_dir,omitempty"`
	DatabasePath   string                          `json:"database_path,omitempty"`
	DefaultHarness string                          `json:"default_harness,omitempty"`
	MaxConcurrent  int                             `json:"max_concurrent,omitempty"`
	Settings       map[string]any                  `json:"settings,omitempty"`
	Harnesses      map[string]HarnessConfig        `json:"harnesses,omitempty"`
	Agents         map[string]core.AgentDefinition `json:"agents,omitempty"`
	Extensions     []ExtensionConfig               `json:"extensions,omitempty"`
	Teams          map[string]TeamDefinition       `json:"teams,omitempty"`
}

// Default returns a minimal configuration with local storage paths.
func Default() *Config {
	return &Config{
		DataDir:       ".openteam",
		DatabasePath:  ".openteam/openteam.db",
		MaxConcurrent: 1,
		Harnesses:     make(map[string]HarnessConfig),
		Agents:        make(map[string]core.AgentDefinition),
		Teams:         make(map[string]TeamDefinition),
	}
}

// Load reads a Lua configuration file. Other formats are rejected: Lua is the
// configuration and extension language. Missing values are filled with
// defaults; the map key of each agent is used as its name and as its ID.
func Load(path string) (*Config, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("config: path is required")
	}
	if !strings.EqualFold(filepath.Ext(path), ".lua") {
		return nil, fmt.Errorf("config: %q is not a Lua configuration file", path)
	}
	return LoadLua(path)
}

// normalize fills derived fields shared by all config sources.
func normalize(cfg *Config) {
	if cfg.Harnesses == nil {
		cfg.Harnesses = make(map[string]HarnessConfig)
	}
	if cfg.Agents == nil {
		cfg.Agents = make(map[string]core.AgentDefinition)
	}
	if cfg.Teams == nil {
		cfg.Teams = make(map[string]TeamDefinition)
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
	for name, team := range cfg.Teams {
		if team.Name == "" {
			team.Name = name
		}
		if team.ID.Empty() {
			team.ID = core.ID(name)
		}
		cfg.Teams[name] = team
	}
}

// Validate checks references between agents, harnesses, extensions, and teams.
func (c *Config) Validate() error {
	if c.DatabasePath == "" && c.DataDir == "" {
		return errors.New("config: database_path or data_dir is required")
	}
	if c.MaxConcurrent < 0 {
		return errors.New("config: max_concurrent cannot be negative")
	}
	seen := make(map[string]struct{}, len(c.Extensions))
	for _, ext := range c.Extensions {
		if strings.TrimSpace(ext.Name) == "" {
			return errors.New("config: extension name is required")
		}
		if strings.TrimSpace(ext.Path) == "" {
			return fmt.Errorf("config: extension %q has no path", ext.Name)
		}
		if _, exists := seen[ext.Name]; exists {
			return fmt.Errorf("config: extension %q defined twice", ext.Name)
		}
		seen[ext.Name] = struct{}{}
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
	for name, team := range c.Teams {
		for _, member := range team.Members {
			if _, ok := c.Agents[member]; !ok {
				return fmt.Errorf("config: team %q references unknown agent %q", name, member)
			}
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
