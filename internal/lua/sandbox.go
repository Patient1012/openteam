// Package lua provides a bounded embedded Lua interpreter with an explicit
// allow-list. It knows nothing about OpenTeam configuration; callers register
// their own Go functions on the underlying state.
package lua

import (
	"context"

	glua "github.com/yuin/gopher-lua"
)

// State is one sandboxed Lua interpreter.
type State struct {
	L *glua.LState
}

// New creates a state bound to ctx. Only safe standard libraries are opened;
// OS, file, package, debug, and dynamic-loading facilities are denied with
// explicit errors, and print has no side effects.
func New(ctx context.Context) (*State, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	state := glua.NewState(glua.Options{
		SkipOpenLibs:  true,
		CallStackSize: 128,
		RegistrySize:  256,
	})
	state.SetContext(ctx)
	glua.OpenBase(state)
	glua.OpenString(state)
	glua.OpenTable(state)
	glua.OpenMath(state)
	restrict(state)
	return &State{L: state}, nil
}

// Close releases the interpreter. It is safe to call more than once.
func (s *State) Close() {
	s.L.Close()
}

// DoString executes a Lua source string in the sandbox.
func (s *State) DoString(source string) error {
	return s.L.DoString(source)
}

func restrict(L *glua.LState) {
	for _, name := range []string{"os", "io", "package", "debug"} {
		denyTable(L, name)
	}
	for _, name := range []string{
		"require", "module", "load", "loadstring", "loadfile", "dofile",
		"collectgarbage", "newproxy", "_printregs",
	} {
		denyFunction(L, name)
	}
	L.SetGlobal("print", L.NewFunction(func(*glua.LState) int { return 0 }))
}

func denyTable(L *glua.LState, name string) {
	table := L.NewTable()
	meta := L.NewTable()
	L.SetField(meta, "__index", L.NewFunction(func(L *glua.LState) int {
		L.RaiseError("forbidden in Lua sandbox: %s", name)
		return 0
	}))
	L.SetMetatable(table, meta)
	L.SetGlobal(name, table)
}

func denyFunction(L *glua.LState, name string) {
	L.SetGlobal(name, L.NewFunction(func(L *glua.LState) int {
		L.RaiseError("forbidden in Lua sandbox: %s", name)
		return 0
	}))
}
