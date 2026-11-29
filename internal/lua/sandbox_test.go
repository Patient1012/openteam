package lua_test

import (
	"context"
	"strings"
	"testing"
	"time"

	corelua "github.com/Patient1012/openteam/internal/lua"
)

func TestSandboxAllowsSafeLibraries(t *testing.T) {
	state, err := corelua.New(context.Background())
	if err != nil {
		t.Fatalf("new state: %v", err)
	}
	defer state.Close()

	err = state.DoString(`
        local values = {3, 1, 2}
        table.sort(values)
        assert(table.concat(values, ",") == "1,2,3")
        assert(math.floor(3.7) == 3)
        assert(string.upper("ok") == "OK")
        print("this output is intentionally discarded")
    `)
	if err != nil {
		t.Fatalf("safe script failed: %v", err)
	}
}

func TestSandboxDeniesForbiddenAPIs(t *testing.T) {
	cases := map[string]string{
		"os":         `os.execute("true")`,
		"io":         `io.open("/etc/passwd")`,
		"package":    `package.loadlib("x", "y")`,
		"debug":      `debug.getinfo(1)`,
		"require":    `require("os")`,
		"module":     `module("x")`,
		"load":       `load("return 1")()`,
		"loadstring": `loadstring("return 1")()`,
		"loadfile":   `loadfile("/etc/passwd")`,
		"dofile":     `dofile("/etc/passwd")`,
	}
	for name, script := range cases {
		t.Run(name, func(t *testing.T) {
			state, err := corelua.New(context.Background())
			if err != nil {
				t.Fatalf("new state: %v", err)
			}
			defer state.Close()
			err = state.DoString(script)
			if err == nil || !strings.Contains(err.Error(), "forbidden in Lua sandbox: "+name) {
				t.Fatalf("expected denial for %q, got %v", name, err)
			}
		})
	}
}

func TestSandboxStopsInfiniteLoop(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	state, err := corelua.New(ctx)
	if err != nil {
		t.Fatalf("new state: %v", err)
	}
	defer state.Close()

	start := time.Now()
	err = state.DoString(`while true do end`)
	if err == nil {
		t.Fatal("infinite loop was not stopped")
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("sandbox took too long to stop: %v", time.Since(start))
	}
}

func TestSandboxStatesAreIsolated(t *testing.T) {
	first, err := corelua.New(context.Background())
	if err != nil {
		t.Fatalf("new first state: %v", err)
	}
	defer first.Close()
	second, err := corelua.New(context.Background())
	if err != nil {
		t.Fatalf("new second state: %v", err)
	}
	defer second.Close()

	if err := first.DoString(`shared = "first"`); err != nil {
		t.Fatalf("set global: %v", err)
	}
	if err := second.DoString(`assert(shared == nil)`); err != nil {
		t.Fatalf("second state saw first state's globals: %v", err)
	}
}
