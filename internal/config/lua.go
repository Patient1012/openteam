package config

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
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
// script defines global config, harnesses, agents, teams, and extensions.
func LoadLua(path string) (*Config, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("config: path is required")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("config: resolve %q: %w", path, err)
	}
	data, err := os.ReadFile(abs)
	if err != nil {
		return nil, fmt.Errorf("config: read %q: %w", path, err)
	}
	return evaluateLua(data, path, filepath.Dir(abs))
}

func evaluateLua(data []byte, name, baseDir string) (*Config, error) {
	ctx, cancel := context.WithTimeout(context.Background(), luaLoadTimeout)
	defer cancel()
	state, err := corelua.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("config: create Lua sandbox: %w", err)
	}
	defer state.Close()

	builder := &luaBuilder{cfg: Default(), baseDir: baseDir}
	builder.register(state.L)
	if err := state.DoString(string(data)); err != nil {
		return nil, fmt.Errorf("config: evaluate Lua %q: %w", name, err)
	}
	normalize(builder.cfg)
	return builder.cfg, nil
}

// luaBuilder receives only validated values from the script's Go callbacks.
type luaBuilder struct {
	cfg     *Config
	baseDir string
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
	L.SetGlobal("extension", L.NewFunction(func(L *glua.LState) int {
		name, err := nameArg(L, 1, "extension")
		if err != nil {
			return luaFail(L, err)
		}
		table, err := tableArg(L, 2, "extension "+name)
		if err != nil {
			return luaFail(L, err)
		}
		return luaResult(L, b.applyExtension(name, table))
	}))
	L.SetGlobal("team", L.NewFunction(func(L *glua.LState) int {
		name, err := nameArg(L, 1, "team")
		if err != nil {
			return luaFail(L, err)
		}
		table, err := tableArg(L, 2, "team "+name)
		if err != nil {
			return luaFail(L, err)
		}
		return luaResult(L, b.applyTeam(name, table))
	}))
}

func (b *luaBuilder) applyConfig(table *glua.LTable) error {
	if err := checkFields(table, "data_dir", "database_path", "default_harness", "max_concurrent", "settings"); err != nil {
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
	if hasField(table, "settings") {
		if b.cfg.Settings, err = luaAnyMap(table, "settings"); err != nil {
			return err
		}
	}
	return nil
}

func (b *luaBuilder) applyHarness(name string, table *glua.LTable) error {
	if err := checkFields(table, "type", "command", "args", "env", "dir", "options", "settings"); err != nil {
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
	if entry.Settings, err = luaAnyMap(table, "settings"); err != nil {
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

func (b *luaBuilder) applyExtension(name string, table *glua.LTable) error {
	if err := checkFields(table, "path", "options"); err != nil {
		return fmt.Errorf("extension %q: %w", name, err)
	}
	path, err := luaString(table, "path")
	if err != nil {
		return err
	}
	if strings.TrimSpace(path) == "" {
		path = name
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(b.baseDir, path)
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return fmt.Errorf("extension %q: resolve path: %w", name, err)
	}
	options, err := luaAnyMap(table, "options")
	if err != nil {
		return err
	}
	b.cfg.Extensions = append(b.cfg.Extensions, ExtensionConfig{
		Name:    name,
		Path:    abs,
		Options: options,
	})
	return nil
}

func (b *luaBuilder) applyTeam(name string, table *glua.LTable) error {
	if err := checkFields(table, "id", "members", "instructions", "config"); err != nil {
		return fmt.Errorf("team %q: %w", name, err)
	}
	if _, exists := b.cfg.Teams[name]; exists {
		return fmt.Errorf("team %q defined twice", name)
	}
	team := TeamDefinition{Name: name, ID: core.ID(name)}
	var err error
	if id, err := luaString(table, "id"); err != nil {
		return err
	} else if id != "" {
		team.ID = core.ID(id)
	}
	if team.Members, err = luaStringList(table, "members"); err != nil {
		return err
	}
	if team.Instructions, err = luaString(table, "instructions"); err != nil {
		return err
	}
	if team.Config, err = luaAnyMap(table, "config"); err != nil {
		return err
	}
	b.cfg.Teams[name] = team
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

func luaAnyMap(table *glua.LTable, field string) (map[string]any, error) {
	value := table.RawGetString(field)
	if value == glua.LNil {
		return nil, nil
	}
	converted, err := luaToGo(value)
	if err != nil {
		return nil, fmt.Errorf("field %q: %w", field, err)
	}
	result, ok := converted.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("field %q must be a table with string keys", field)
	}
	return result, nil
}

func luaToGo(value glua.LValue) (any, error) {
	if value == glua.LNil {
		return nil, nil
	}
	switch item := value.(type) {
	case glua.LBool:
		return bool(item), nil
	case glua.LString:
		return string(item), nil
	case glua.LNumber:
		return float64(item), nil
	case *glua.LTable:
		return luaTableToGo(item)
	default:
		return nil, fmt.Errorf("unsupported Lua value %T", value)
	}
}

func luaTableToGo(table *glua.LTable) (any, error) {
	stringKeys := 0
	numberKeys := 0
	maxIndex := 0
	invalidKey := false
	table.ForEach(func(key, _ glua.LValue) {
		if invalidKey {
			return
		}
		switch k := key.(type) {
		case glua.LString:
			stringKeys++
		case glua.LNumber:
			n := float64(k)
			if n < 1 || n != math.Trunc(n) || n > float64(math.MaxInt) {
				invalidKey = true
				return
			}
			numberKeys++
			if int(n) > maxIndex {
				maxIndex = int(n)
			}
		default:
			invalidKey = true
		}
	})
	if invalidKey {
		return nil, errors.New("table contains an unsupported key")
	}
	if stringKeys > 0 && numberKeys > 0 {
		return nil, errors.New("table mixes list and map keys")
	}
	if numberKeys > 0 {
		if maxIndex != numberKeys {
			return nil, errors.New("list table has a gap")
		}
		list := make([]any, maxIndex)
		for i := 1; i <= maxIndex; i++ {
			item, err := luaToGo(table.RawGetInt(i))
			if err != nil {
				return nil, err
			}
			list[i-1] = item
		}
		return list, nil
	}
	result := make(map[string]any, table.Len())
	var convertErr error
	table.ForEach(func(key, value glua.LValue) {
		if convertErr != nil {
			return
		}
		name, ok := key.(glua.LString)
		if !ok {
			convertErr = errors.New("table has a non-string key")
			return
		}
		item, err := luaToGo(value)
		if err != nil {
			convertErr = err
			return
		}
		result[string(name)] = item
	})
	if convertErr != nil {
		return nil, convertErr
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
