package config

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/Patient1012/openteam/internal/core"
	corelua "github.com/Patient1012/openteam/internal/lua"
	glua "github.com/yuin/gopher-lua"
)

// luaLoadTimeout bounds untrusted (or accidental) config scripts.
const luaLoadTimeout = 2 * time.Second

// LoadLua reads a Lua configuration file and evaluates it in a sandbox. The
// only API available to the script is config{}, harness{}, and agent{}.
func LoadLua(path string) (*Config, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("config: path is required")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("config: read %q: %w", path, err)
	}
	return evaluateLua(data, path)
}

func evaluateLua(data []byte, name string) (*Config, error) {
	ctx, cancel := context.WithTimeout(context.Background(), luaLoadTimeout)
	defer cancel()
	state, err := corelua.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("config: create Lua sandbox: %w", err)
	}
	defer state.Close()

	builder := &luaBuilder{cfg: Default()}
	builder.register(state.L)
	if err := state.DoString(string(data)); err != nil {
		return nil, fmt.Errorf("config: evaluate Lua %q: %w", name, err)
	}
	normalize(builder.cfg)
	return builder.cfg, nil
}

// luaBuilder receives only validated values from the script's Go callbacks.
type luaBuilder struct {
	cfg *Config
}

func (b *luaBuilder) register(L *glua.LState) {
	L.SetGlobal("config", L.NewFunction(func(L *glua.LState) int {
		table, err := tableArg(L, 1, "config")
		if err != nil {
			return luaFail(L, err)
		}
		return luaResult(L, b.applyConfig(table))
	}))
	L.SetGlobal("harness", L.NewFunction(func(L *glua.LState) int {
		name, err := nameArg(L, 1, "harness")
		if err != nil {
			return luaFail(L, err)
		}
		table, err := tableArg(L, 2, "harness "+name)
		if err != nil {
			return luaFail(L, err)
		}
		return luaResult(L, b.applyHarness(name, table))
	}))
	L.SetGlobal("agent", L.NewFunction(func(L *glua.LState) int {
		name, err := nameArg(L, 1, "agent")
		if err != nil {
			return luaFail(L, err)
		}
		table, err := tableArg(L, 2, "agent "+name)
		if err != nil {
			return luaFail(L, err)
		}
		return luaResult(L, b.applyAgent(name, table))
	}))
}

func (b *luaBuilder) applyConfig(table *glua.LTable) error {
	if err := checkFields(table, "data_dir", "database_path", "default_harness", "max_concurrent"); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	var err error
	if hasField(table, "data_dir") {
		if b.cfg.DataDir, err = luaString(table, "data_dir"); err != nil {
			return err
		}
	}
	if hasField(table, "database_path") {
		if b.cfg.DatabasePath, err = luaString(table, "database_path"); err != nil {
			return err
		}
	}
	if hasField(table, "default_harness") {
		if b.cfg.DefaultHarness, err = luaString(table, "default_harness"); err != nil {
			return err
		}
	}
	if hasField(table, "max_concurrent") {
		if b.cfg.MaxConcurrent, err = luaNonNegativeInt(table, "max_concurrent"); err != nil {
			return err
		}
	}
	return nil
}

func (b *luaBuilder) applyHarness(name string, table *glua.LTable) error {
	if err := checkFields(table, "type", "command", "args", "env", "dir", "options"); err != nil {
		return fmt.Errorf("harness %q: %w", name, err)
	}
	if _, exists := b.cfg.Harnesses[name]; exists {
		return fmt.Errorf("harness %q defined twice", name)
	}
	entry := HarnessConfig{}
	var err error
	if entry.Type, err = luaString(table, "type"); err != nil {
		return err
	}
	if entry.Command, err = luaString(table, "command"); err != nil {
		return err
	}
	if entry.Args, err = luaStringList(table, "args"); err != nil {
		return err
	}
	if entry.Env, err = luaStringList(table, "env"); err != nil {
		return err
	}
	if entry.Dir, err = luaString(table, "dir"); err != nil {
		return err
	}
	if entry.Options, err = luaStringMap(table, "options"); err != nil {
		return err
	}
	b.cfg.Harnesses[name] = entry
	return nil
}

func (b *luaBuilder) applyAgent(name string, table *glua.LTable) error {
	if err := checkFields(table, "id", "harness", "instructions", "capabilities", "config"); err != nil {
		return fmt.Errorf("agent %q: %w", name, err)
	}
	if _, exists := b.cfg.Agents[name]; exists {
		return fmt.Errorf("agent %q defined twice", name)
	}
	def := core.AgentDefinition{Name: name, ID: core.ID(name)}
	var err error
	if id, err := luaString(table, "id"); err != nil {
		return err
	} else if id != "" {
		def.ID = core.ID(id)
	}
	if def.Harness, err = luaString(table, "harness"); err != nil {
		return err
	}
	if def.Instructions, err = luaString(table, "instructions"); err != nil {
		return err
	}
	if def.Capabilities, err = luaStringList(table, "capabilities"); err != nil {
		return err
	}
	if def.Config, err = luaStringMap(table, "config"); err != nil {
		return err
	}
	b.cfg.Agents[name] = def
	return nil
}

func luaResult(L *glua.LState, err error) int {
	if err != nil {
		L.RaiseError("%s", err.Error())
		return 0
	}
	L.Push(glua.LTrue)
	return 1
}

func luaFail(L *glua.LState, err error) int {
	L.RaiseError("%s", err.Error())
	return 0
}

func tableArg(L *glua.LState, index int, label string) (*glua.LTable, error) {
	value := L.Get(index)
	table, ok := value.(*glua.LTable)
	if !ok {
		return nil, fmt.Errorf("%s: expected a table", label)
	}
	return table, nil
}

func nameArg(L *glua.LState, index int, label string) (string, error) {
	value := L.Get(index)
	name, ok := value.(glua.LString)
	if !ok || strings.TrimSpace(string(name)) == "" {
		return "", fmt.Errorf("%s: expected a non-empty name", label)
	}
	return string(name), nil
}

func checkFields(table *glua.LTable, allowed ...string) error {
	valid := make(map[string]struct{}, len(allowed))
	for _, field := range allowed {
		valid[field] = struct{}{}
	}
	unknown := make(map[string]struct{})
	table.ForEach(func(key, _ glua.LValue) {
		text, ok := key.(glua.LString)
		if !ok {
			unknown["<non-string key>"] = struct{}{}
			return
		}
		if _, ok := valid[string(text)]; !ok {
			unknown[string(text)] = struct{}{}
		}
	})
	if len(unknown) == 0 {
		return nil
	}
	fields := make([]string, 0, len(unknown))
	for field := range unknown {
		fields = append(fields, field)
	}
	sort.Strings(fields)
	return fmt.Errorf("unknown field(s): %s", strings.Join(fields, ", "))
}

func hasField(table *glua.LTable, field string) bool {
	return table.RawGetString(field) != glua.LNil
}

func luaString(table *glua.LTable, field string) (string, error) {
	value := table.RawGetString(field)
	if value == glua.LNil {
		return "", nil
	}
	text, ok := value.(glua.LString)
	if !ok {
		return "", fmt.Errorf("field %q must be a string", field)
	}
	return string(text), nil
}

func luaNonNegativeInt(table *glua.LTable, field string) (int, error) {
	value := table.RawGetString(field)
	if value == glua.LNil {
		return 0, nil
	}
	number, ok := value.(glua.LNumber)
	if !ok {
		return 0, fmt.Errorf("field %q must be a number", field)
	}
	n := float64(number)
	if n < 0 || n != math.Trunc(n) || n > float64(math.MaxInt) {
		return 0, fmt.Errorf("field %q must be a non-negative integer", field)
	}
	return int(n), nil
}

func luaStringList(table *glua.LTable, field string) ([]string, error) {
	value := table.RawGetString(field)
	if value == glua.LNil {
		return nil, nil
	}
	list, ok := value.(*glua.LTable)
	if !ok {
		return nil, fmt.Errorf("field %q must be a list of strings", field)
	}
	badKey := false
	list.ForEach(func(key, _ glua.LValue) {
		if _, ok := key.(glua.LNumber); !ok {
			badKey = true
		}
	})
	if badKey {
		return nil, fmt.Errorf("field %q must be a list of strings", field)
	}
	result := make([]string, 0, list.Len())
	for i := 1; i <= list.Len(); i++ {
		item := list.RawGetInt(i)
		text, ok := item.(glua.LString)
		if !ok {
			return nil, fmt.Errorf("field %q contains a non-string value", field)
		}
		result = append(result, string(text))
	}
	return result, nil
}

func luaStringMap(table *glua.LTable, field string) (map[string]string, error) {
	value := table.RawGetString(field)
	if value == glua.LNil {
		return nil, nil
	}
	source, ok := value.(*glua.LTable)
	if !ok {
		return nil, fmt.Errorf("field %q must be a table of strings", field)
	}
	result := make(map[string]string, source.Len())
	var invalid error
	source.ForEach(func(key, item glua.LValue) {
		if invalid != nil {
			return
		}
		name, ok := key.(glua.LString)
		if !ok {
			invalid = fmt.Errorf("field %q has a non-string key", field)
			return
		}
		text, ok := item.(glua.LString)
		if !ok {
			invalid = fmt.Errorf("field %q value for %q must be a string", field, string(name))
			return
		}
		result[string(name)] = string(text)
	})
	if invalid != nil {
		return nil, invalid
	}
	return result, nil
}
