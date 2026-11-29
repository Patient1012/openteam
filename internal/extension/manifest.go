package extension

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	corelua "github.com/Patient1012/openteam/internal/lua"
	glua "github.com/yuin/gopher-lua"
)

// Permissions describes the capabilities an extension declares. Everything
// not listed is denied.
type Permissions struct {
	Modules  []string
	Commands []string
	Paths    []string
	Events   []string
	Network  bool
}

// Manifest is the validated extension declaration.
type Manifest struct {
	Name        string
	Version     string
	Requires    []string
	Entry       string
	Permissions Permissions
}

// loadManifest evaluates manifest.lua with only the extension declaration
// callback available.
func loadManifest(ctx context.Context, dir string) (*Manifest, error) {
	path, err := safePath(dir, "manifest.lua")
	if err != nil {
		return nil, fmt.Errorf("extension manifest: %w", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("extension manifest: read %q: %w", path, err)
	}
	state, err := corelua.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("extension manifest: create Lua sandbox: %w", err)
	}
	defer state.Close()

	var manifest *Manifest
	state.L.SetGlobal("extension", state.L.NewFunction(func(L *glua.LState) int {
		value := L.Get(1)
		table, ok := value.(*glua.LTable)
		if !ok {
			L.RaiseError("extension: expected a table")
			return 0
		}
		parsed, err := parseManifest(table)
		if err != nil {
			L.RaiseError("%s", err.Error())
			return 0
		}
		manifest = parsed
		L.Push(glua.LTrue)
		return 1
	}))
	if err := state.DoString(string(data)); err != nil {
		return nil, fmt.Errorf("extension manifest %q: %w", dir, err)
	}
	if manifest == nil {
		return nil, fmt.Errorf("extension manifest %q: extension declaration is required", dir)
	}
	if manifest.Entry == "" {
		manifest.Entry = "init.lua"
	}
	if _, err := safePath(dir, manifest.Entry); err != nil {
		return nil, fmt.Errorf("extension manifest: entry %q: %w", manifest.Entry, err)
	}
	for i, allowed := range manifest.Permissions.Paths {
		abs, err := filepath.Abs(allowed)
		if err != nil {
			return nil, fmt.Errorf("extension manifest: resolve path %q: %w", allowed, err)
		}
		manifest.Permissions.Paths[i] = abs
	}
	return manifest, nil
}

func parseManifest(table *glua.LTable) (*Manifest, error) {
	if err := checkManifestFields(table, "name", "version", "requires", "entry", "permissions"); err != nil {
		return nil, err
	}
	manifest := &Manifest{}
	name, err := luaStringField(table, "name")
	if err != nil {
		return nil, err
	}
	manifest.Name = name
	if manifest.Name == "" {
		return nil, errors.New("extension: name is required")
	}
	if value := table.RawGetString("version"); value != glua.LNil {
		text, ok := value.(glua.LString)
		if !ok {
			return nil, errors.New("extension: version must be a string")
		}
		manifest.Version = string(text)
	}
	if value := table.RawGetString("entry"); value != glua.LNil {
		text, ok := value.(glua.LString)
		if !ok {
			return nil, errors.New("extension: entry must be a string")
		}
		manifest.Entry = string(text)
	}
	if value := table.RawGetString("requires"); value != glua.LNil {
		list, ok := value.(*glua.LTable)
		if !ok {
			return nil, errors.New("extension: requires must be a list of strings")
		}
		for i := 1; i <= list.Len(); i++ {
			text, ok := list.RawGetInt(i).(glua.LString)
			if !ok {
				return nil, errors.New("extension: requires contains a non-string value")
			}
			manifest.Requires = append(manifest.Requires, string(text))
		}
	}
	if value := table.RawGetString("permissions"); value != glua.LNil {
		perms, ok := value.(*glua.LTable)
		if !ok {
			return nil, errors.New("extension: permissions must be a table")
		}
		if err := checkManifestFields(perms, "modules", "commands", "paths", "events", "network"); err != nil {
			return nil, fmt.Errorf("extension: permissions: %w", err)
		}
		var err error
		if manifest.Permissions.Modules, err = manifestStringList(perms, "modules"); err != nil {
			return nil, err
		}
		if manifest.Permissions.Commands, err = manifestStringList(perms, "commands"); err != nil {
			return nil, err
		}
		if manifest.Permissions.Paths, err = manifestStringList(perms, "paths"); err != nil {
			return nil, err
		}
		if manifest.Permissions.Events, err = manifestStringList(perms, "events"); err != nil {
			return nil, err
		}
		if value := perms.RawGetString("network"); value != glua.LNil {
			enabled, ok := value.(glua.LBool)
			if !ok {
				return nil, errors.New("extension: permissions.network must be a boolean")
			}
			manifest.Permissions.Network = bool(enabled)
		}
	}
	return manifest, nil
}

func manifestStringList(table *glua.LTable, field string) ([]string, error) {
	value := table.RawGetString(field)
	if value == glua.LNil {
		return nil, nil
	}
	list, ok := value.(*glua.LTable)
	if !ok {
		return nil, fmt.Errorf("extension: %s must be a list of strings", field)
	}
	result := make([]string, 0, list.Len())
	for i := 1; i <= list.Len(); i++ {
		text, ok := list.RawGetInt(i).(glua.LString)
		if !ok {
			return nil, fmt.Errorf("extension: %s contains a non-string value", field)
		}
		result = append(result, string(text))
	}
	return result, nil
}

func checkManifestFields(table *glua.LTable, allowed ...string) error {
	valid := make(map[string]struct{}, len(allowed))
	for _, field := range allowed {
		valid[field] = struct{}{}
	}
	var unknown []string
	table.ForEach(func(key, _ glua.LValue) {
		name, ok := key.(glua.LString)
		if !ok {
			unknown = append(unknown, "<non-string key>")
			return
		}
		if _, ok := valid[string(name)]; !ok {
			unknown = append(unknown, string(name))
		}
	})
	if len(unknown) == 0 {
		return nil
	}
	return fmt.Errorf("unknown field(s): %s", strings.Join(unknown, ", "))
}

// safePath confines a path to a root and rejects symlinks.
func safePath(root, name string) (string, error) {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	path := name
	if !filepath.IsAbs(path) {
		path = filepath.Join(rootAbs, path)
	}
	path = filepath.Clean(path)
	if path != rootAbs && !strings.HasPrefix(path, rootAbs+string(os.PathSeparator)) {
		return "", errors.New("path escapes extension root")
	}
	info, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("symlinks are not allowed")
	}
	return path, nil
}
