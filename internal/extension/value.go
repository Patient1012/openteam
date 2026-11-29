package extension

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"strings"

	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/event"
	glua "github.com/yuin/gopher-lua"
)

// goToLua converts a documented Go value into a Lua value. Structs are not
// reflected: adapters build explicit tables so the Lua API stays stable.
func goToLua(L *glua.LState, value any) glua.LValue {
	switch item := value.(type) {
	case nil:
		return glua.LNil
	case bool:
		return glua.LBool(item)
	case string:
		return glua.LString(item)
	case core.ID:
		return glua.LString(item.String())
	case event.Type:
		return glua.LString(string(item))
	case int:
		return glua.LNumber(item)
	case int64:
		return glua.LNumber(item)
	case float64:
		return glua.LNumber(item)
	case []string:
		table := L.NewTable()
		for i, text := range item {
			table.RawSetInt(i+1, glua.LString(text))
		}
		return table
	case []any:
		table := L.NewTable()
		for i, element := range item {
			table.RawSetInt(i+1, goToLua(L, element))
		}
		return table
	case map[string]string:
		table := L.NewTable()
		for key, text := range item {
			table.RawSetString(key, glua.LString(text))
		}
		return table
	case map[string]any:
		table := L.NewTable()
		for key, element := range item {
			table.RawSetString(key, goToLua(L, element))
		}
		return table
	case event.MessagePayload:
		table := L.NewTable()
		table.RawSetString("message_id", glua.LString(item.MessageID.String()))
		table.RawSetString("text", glua.LString(item.Text))
		return table
	case event.ToolPayload:
		table := L.NewTable()
		table.RawSetString("name", glua.LString(item.Name))
		table.RawSetString("input", glua.LString(item.Input))
		table.RawSetString("output", glua.LString(item.Output))
		return table
	case event.ErrorPayload:
		table := L.NewTable()
		table.RawSetString("message", glua.LString(item.Message))
		return table
	default:
		// Fall back to reflection for numeric aliases and slices of basic types.
		reflected := reflect.ValueOf(value)
		switch reflected.Kind() {
		case reflect.String:
			return glua.LString(reflected.String())
		case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
			return glua.LNumber(reflected.Int())
		case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
			return glua.LNumber(reflected.Uint())
		case reflect.Float32, reflect.Float64:
			return glua.LNumber(reflected.Float())
		default:
			return glua.LNil
		}
	}
}

// luaToGo converts Lua values into plain Go values. Functions, userdata, and
// sparse tables are rejected so extension data stays auditable.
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
	invalid := false
	table.ForEach(func(key, _ glua.LValue) {
		if invalid {
			return
		}
		switch k := key.(type) {
		case glua.LString:
			stringKeys++
		case glua.LNumber:
			n := float64(k)
			if n < 1 || n != math.Trunc(n) || n > float64(math.MaxInt) {
				invalid = true
				return
			}
			numberKeys++
			if int(n) > maxIndex {
				maxIndex = int(n)
			}
		default:
			invalid = true
		}
	})
	if invalid {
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
			element, err := luaToGo(table.RawGetInt(i))
			if err != nil {
				return nil, err
			}
			list[i-1] = element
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
		element, err := luaToGo(value)
		if err != nil {
			convertErr = err
			return
		}
		result[string(name)] = element
	})
	if convertErr != nil {
		return nil, convertErr
	}
	return result, nil
}

func luaStringField(table *glua.LTable, field string) (string, error) {
	value := table.RawGetString(field)
	text, ok := value.(glua.LString)
	if !ok {
		return "", fmt.Errorf("field %q must be a string", field)
	}
	if strings.TrimSpace(string(text)) == "" {
		return "", fmt.Errorf("field %q must not be empty", field)
	}
	return string(text), nil
}

func luaFunctionField(table *glua.LTable, field string) (*glua.LFunction, error) {
	value := table.RawGetString(field)
	fn, ok := value.(*glua.LFunction)
	if !ok {
		return nil, fmt.Errorf("field %q must be a function", field)
	}
	return fn, nil
}

func stringIn(list []string, want string) bool {
	for _, item := range list {
		if item == want {
			return true
		}
	}
	return false
}

func eventToLua(L *glua.LState, e event.Event) *glua.LTable {
	table := L.NewTable()
	table.RawSetString("type", glua.LString(string(e.Type)))
	table.RawSetString("at", glua.LString(e.At.Format("2006-01-02T15:04:05Z07:00")))
	if !e.AgentID.Empty() {
		table.RawSetString("agent_id", glua.LString(e.AgentID.String()))
	}
	if !e.SessionID.Empty() {
		table.RawSetString("session_id", glua.LString(e.SessionID.String()))
	}
	if !e.TaskID.Empty() {
		table.RawSetString("task_id", glua.LString(e.TaskID.String()))
	}
	table.RawSetString("payload", goToLua(L, e.Payload))
	return table
}

func luaResult(L *glua.LState, err error) int {
	if err != nil {
		L.RaiseError("%s", err.Error())
		return 0
	}
	L.Push(glua.LTrue)
	return 1
}
