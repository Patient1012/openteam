package config_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/noah/openteam/internal/config"
	"github.com/noah/openteam/internal/core"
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
