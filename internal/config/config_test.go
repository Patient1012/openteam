package config_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Patient1012/openteam/internal/config"
	"github.com/Patient1012/openteam/internal/core"
)

func TestLoadAndValidate(t *testing.T) {
	path := filepath.Join(t.TempDir(), "openteam.json")
	content := `{
  "default_harness": "mock",
  "harnesses": {"mock": {"type": "linejson", "command": "mockharness"}},
  "agents": {"assistant": {"instructions": "be helpful"}}
}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write config: %v", err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	def := cfg.Agents["assistant"]
	if def.Name != "assistant" || def.Harness != "mock" || def.ID != "assistant" {
		t.Fatalf("definition not normalised: %+v", def)
	}
	if cfg.Harnesses["mock"].Spec().Command != "mockharness" {
		t.Fatal("harness spec not converted")
	}
	if cfg.DBPath() != ".openteam/openteam.db" {
		t.Fatalf("unexpected default DB path %q", cfg.DBPath())
	}
}

func TestLoadLuaConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "openteam.lua")
	script := `
config {
    data_dir = ".openteam",
    database_path = ".openteam/openteam.db",
    default_harness = "mock",
    max_concurrent = 2,
}
harness("mock", {
    type = "linejson",
    command = "mockharness",
    args = {"--quiet", "--verbosity=2"},
    env = {"KEY=value"},
    dir = "/tmp",
    options = {sessions = "false", tools = "true"},
})
agent("assistant", {
    instructions = "be helpful",
    capabilities = {"tools"},
    config = {model = "test-model"},
})
`
	if err := os.WriteFile(path, []byte(script), 0o600); err != nil {
		t.Fatalf("write lua config: %v", err)
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("validate: %v", err)
	}
	if cfg.MaxConcurrent != 2 || cfg.DBPath() != ".openteam/openteam.db" {
		t.Fatalf("top-level config not applied: %+v", cfg)
	}
	h := cfg.Harnesses["mock"]
	if h.Type != "linejson" || h.Command != "mockharness" || h.Dir != "/tmp" {
		t.Fatalf("harness config not applied: %+v", h)
	}
	if !reflect.DeepEqual(h.Args, []string{"--quiet", "--verbosity=2"}) ||
		!reflect.DeepEqual(h.Env, []string{"KEY=value"}) ||
		h.Options["sessions"] != "false" {
		t.Fatalf("harness lists/options not applied: %+v", h)
	}
	def := cfg.Agents["assistant"]
	if def.Name != "assistant" || def.ID != "assistant" || def.Harness != "mock" ||
		def.Instructions != "be helpful" || def.Config["model"] != "test-model" ||
		!reflect.DeepEqual(def.Capabilities, []string{"tools"}) {
		t.Fatalf("agent definition not applied: %+v", def)
	}
}

func TestLoadLuaEquivalentToJSON(t *testing.T) {
	dir := t.TempDir()
	jsonPath := filepath.Join(dir, "openteam.json")
	luaPath := filepath.Join(dir, "openteam.lua")
	jsonConfig := `{
  "data_dir": "data",
  "default_harness": "mock",
  "max_concurrent": 3,
  "harnesses": {"mock": {"type": "linejson", "command": "mockharness", "options": {"sessions": "false"}}},
  "agents": {"assistant": {"instructions": "hi", "capabilities": ["tools"], "config": {"model": "m"}}}
}`
	luaConfig := `
config {data_dir = "data", default_harness = "mock", max_concurrent = 3}
harness("mock", {type = "linejson", command = "mockharness", options = {sessions = "false"}})
agent("assistant", {instructions = "hi", capabilities = {"tools"}, config = {model = "m"}})
`
	if err := os.WriteFile(jsonPath, []byte(jsonConfig), 0o600); err != nil {
		t.Fatalf("write json: %v", err)
	}
	if err := os.WriteFile(luaPath, []byte(luaConfig), 0o600); err != nil {
		t.Fatalf("write lua: %v", err)
	}
	fromJSON, err := config.Load(jsonPath)
	if err != nil {
		t.Fatalf("load json: %v", err)
	}
	fromLua, err := config.Load(luaPath)
	if err != nil {
		t.Fatalf("load lua: %v", err)
	}
	if !reflect.DeepEqual(fromJSON, fromLua) {
		t.Fatalf("Lua and JSON configs differ:\nJSON: %+v\nLua:  %+v", fromJSON, fromLua)
	}
}

func TestLoadLuaRejectsInvalidScripts(t *testing.T) {
	cases := map[string]struct {
		script string
		want   string
	}{
		"unknown field": {
			script: `config {nope = 1}`,
			want:   "unknown field(s): nope",
		},
		"wrong type": {
			script: `config {max_concurrent = "two"}`,
			want:   `field "max_concurrent" must be a number`,
		},
		"negative concurrency": {
			script: `config {max_concurrent = -1}`,
			want:   `field "max_concurrent" must be a non-negative integer`,
		},
		"bad agent config value": {
			script: `agent("a", {config = {model = 42}})`,
			want:   `field "config" value for "model" must be a string`,
		},
		"duplicate harness": {
			script: `harness("mock", {type = "linejson"}) harness("mock", {type = "mock"})`,
			want:   `harness "mock" defined twice`,
		},
		"forbidden os": {
			script: `os.execute("true")`,
			want:   "forbidden in Lua sandbox: os",
		},
		"forbidden require": {
			script: `require("os")`,
			want:   "forbidden in Lua sandbox: require",
		},
	}
	for name, test := range cases {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "bad.lua")
			if err := os.WriteFile(path, []byte(test.script), 0o600); err != nil {
				t.Fatalf("write: %v", err)
			}
			_, err := config.Load(path)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected error containing %q, got %v", test.want, err)
			}
		})
	}
}

func TestInvalidConfig(t *testing.T) {
	if _, err := config.Load(""); err == nil {
		t.Fatal("empty path should fail")
	}
	if _, err := config.Load(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatal("missing file should fail")
	}
	path := filepath.Join(t.TempDir(), "bad.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := config.Load(path); err == nil {
		t.Fatal("invalid JSON should fail")
	}

	cfg := config.Default()
	cfg.Agents["broken"] = core.AgentDefinition{Name: "broken", Harness: "missing"}
	cfg.Harnesses["mock"] = config.HarnessConfig{Type: "linejson"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("unknown harness reference should fail")
	}
}
