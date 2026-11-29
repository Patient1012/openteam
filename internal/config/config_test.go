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

func TestLoadLuaConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "openteam.lua")
	script := `
config {
    data_dir = ".openteam",
    database_path = ".openteam/openteam.db",
    default_harness = "mock",
    max_concurrent = 2,
    settings = {retries = 3, tags = {"a", "b"}},
}
harness("mock", {
    type = "linejson",
    command = "mockharness",
    args = {"--quiet", "--verbosity=2"},
    env = {"KEY=value"},
    dir = "/tmp",
    options = {sessions = "false", tools = "true"},
    settings = {mode = "fixture", limits = {tokens = 10}},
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
	if !reflect.DeepEqual(cfg.Settings["tags"], []any{"a", "b"}) {
		t.Fatalf("global settings not applied: %+v", cfg.Settings)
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
	if h.Spec().Settings["mode"] != "fixture" {
		t.Fatalf("harness settings not in spec: %+v", h.Spec())
	}
	def := cfg.Agents["assistant"]
	if def.Name != "assistant" || def.ID != "assistant" || def.Harness != "mock" ||
		def.Instructions != "be helpful" || def.Config["model"] != "test-model" ||
		!reflect.DeepEqual(def.Capabilities, []string{"tools"}) {
		t.Fatalf("agent definition not applied: %+v", def)
	}
}

func TestLoadLuaExtensionsAndTeams(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "openteam.lua")
	script := `
config {default_harness = "mock"}
harness("mock", {type = "mock"})
agent("assistant", {instructions = "hi"})
agent("reviewer", {instructions = "review"})
extension("custom", {path = "extensions/custom", options = {verbose = true}})
team("pair", {
    id = "team_pair",
    members = {"assistant", "reviewer"},
    instructions = "work together",
    config = {strategy = "round_robin"},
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
	if len(cfg.Extensions) != 1 {
		t.Fatalf("unexpected extensions: %+v", cfg.Extensions)
	}
	wantPath, err := filepath.Abs(filepath.Join(dir, "extensions/custom"))
	if err != nil {
		t.Fatalf("abs path: %v", err)
	}
	if cfg.Extensions[0].Name != "custom" || cfg.Extensions[0].Path != wantPath ||
		cfg.Extensions[0].Options["verbose"] != true {
		t.Fatalf("extension not resolved: %+v", cfg.Extensions[0])
	}
	team := cfg.Teams["pair"]
	if team.ID != core.ID("team_pair") || team.Name != "pair" ||
		!reflect.DeepEqual(team.Members, []string{"assistant", "reviewer"}) ||
		team.Config["strategy"] != "round_robin" {
		t.Fatalf("team not applied: %+v", team)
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

func TestLoadRejectsJSON(t *testing.T) {
	path := filepath.Join(t.TempDir(), "openteam.json")
	if err := os.WriteFile(path, []byte(`{"default_harness":"mock"}`), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := config.Load(path); err == nil || !strings.Contains(err.Error(), "not a Lua configuration file") {
		t.Fatalf("expected Lua-only error, got %v", err)
	}
}

func TestInvalidConfig(t *testing.T) {
	if _, err := config.Load(""); err == nil {
		t.Fatal("empty path should fail")
	}
	if _, err := config.Load(filepath.Join(t.TempDir(), "missing.lua")); err == nil {
		t.Fatal("missing file should fail")
	}

	cfg := config.Default()
	cfg.Agents["broken"] = core.AgentDefinition{Name: "broken", Harness: "missing"}
	cfg.Harnesses["mock"] = config.HarnessConfig{Type: "linejson"}
	if err := cfg.Validate(); err == nil {
		t.Fatal("unknown harness reference should fail")
	}

	cfg = config.Default()
	cfg.Extensions = []config.ExtensionConfig{{Name: "custom"}}
	if err := cfg.Validate(); err == nil {
		t.Fatal("extension without path should fail")
	}

	cfg = config.Default()
	cfg.Harnesses["mock"] = config.HarnessConfig{Type: "mock"}
	cfg.Agents["assistant"] = core.AgentDefinition{Name: "assistant", Harness: "mock"}
	cfg.Teams["pair"] = config.TeamDefinition{Name: "pair", Members: []string{"missing"}}
	if err := cfg.Validate(); err == nil {
		t.Fatal("team with unknown member should fail")
	}
}
