package extension

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/Patient1012/openteam/internal/event"
	corelua "github.com/Patient1012/openteam/internal/lua"
	"github.com/Patient1012/openteam/internal/process"
	glua "github.com/yuin/gopher-lua"
)

var (
	// ErrVMClosed indicates use of an extension VM after shutdown.
	ErrVMClosed = errors.New("extension: VM is closed")
	// ErrNoMethod indicates that a Lua table has no such method.
	ErrNoMethod = errors.New("extension: method is not defined")
)

// HarnessRegistration records a Lua factory registered with the Go core.
type HarnessRegistration struct {
	Extension string
	Name      string
	VM        *VM
	Factory   *glua.LFunction
}

// ToolRegistration records a Lua tool implementation.
type ToolRegistration struct {
	Extension   string
	Name        string
	Description string
	VM          *VM
	Invoke      *glua.LFunction
}

// WorkflowRegistration records a Lua workflow entry point.
type WorkflowRegistration struct {
	Extension string
	Name      string
	VM        *VM
	Run       *glua.LFunction
}

type callResult struct {
	values []glua.LValue
	err    error
}

// VM is one long-lived sandboxed Lua interpreter owned by an extension. All
// access to the underlying LState is serialized through vm.jobs.
type VM struct {
	Name   string
	L      *glua.LState
	state  *corelua.State
	bus    *event.Bus
	ctx    context.Context
	cancel context.CancelFunc

	jobs    chan func()
	done    chan struct{}
	stopped chan struct{}
	once    sync.Once

	mu            sync.RWMutex
	harnesses     map[string]HarnessRegistration
	tools         map[string]ToolRegistration
	workflows     map[string]WorkflowRegistration
	loaded        map[string]glua.LValue
	subscriptions []*event.Subscription
	processes     []*process.Process

	root        string
	permissions Permissions
}

// NewVM creates and starts an extension VM.
func NewVM(ctx context.Context, name, root string, permissions Permissions, bus *event.Bus) (*VM, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	vmCtx, cancel := context.WithCancel(ctx)
	state, err := corelua.New(vmCtx)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("extension %q: create Lua VM: %w", name, err)
	}
	vm := &VM{
		Name:        name,
		L:           state.L,
		state:       state,
		bus:         bus,
		ctx:         vmCtx,
		cancel:      cancel,
		jobs:        make(chan func()),
		done:        make(chan struct{}),
		stopped:     make(chan struct{}),
		harnesses:   make(map[string]HarnessRegistration),
		tools:       make(map[string]ToolRegistration),
		workflows:   make(map[string]WorkflowRegistration),
		loaded:      make(map[string]glua.LValue),
		root:        root,
		permissions: permissions,
	}
	vm.installAPI()
	go vm.run()
	return vm, nil
}

// Call invokes a Lua value on the VM's dispatcher goroutine.
func (vm *VM) Call(ctx context.Context, fn glua.LValue, args ...glua.LValue) ([]glua.LValue, error) {
	return vm.CallBuilder(ctx, fn, func(*glua.LState) []glua.LValue { return args })
}

// CallBuilder is Call with arguments constructed on the dispatcher goroutine.
// Lua tables must never be built from a different goroutine.
func (vm *VM) CallBuilder(ctx context.Context, fn glua.LValue, build func(*glua.LState) []glua.LValue) ([]glua.LValue, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	result := make(chan callResult, 1)
	job := func() {
		var args []glua.LValue
		if build != nil {
			args = build(vm.L)
		}
		values, err := vm.call(ctx, fn, args...)
		result <- callResult{values: values, err: err}
	}
	select {
	case vm.jobs <- job:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-vm.done:
		return nil, ErrVMClosed
	}
	select {
	case reply := <-result:
		return reply.values, reply.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-vm.done:
		return nil, ErrVMClosed
	}
}

// CallField invokes a method on a Lua table on the VM's dispatcher goroutine.
// Looking up the field on the dispatcher keeps all LState access serialized.
func (vm *VM) CallField(ctx context.Context, table *glua.LTable, name string, args ...glua.LValue) ([]glua.LValue, error) {
	return vm.CallFieldBuilder(ctx, table, name, func(*glua.LState) []glua.LValue { return args })
}

// CallFieldBuilder is CallField with arguments constructed on the dispatcher.
func (vm *VM) CallFieldBuilder(ctx context.Context, table *glua.LTable, name string, build func(*glua.LState) []glua.LValue) ([]glua.LValue, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	result := make(chan callResult, 1)
	job := func() {
		fn := table.RawGetString(name)
		if fn == glua.LNil {
			result <- callResult{err: fmt.Errorf("%w: %s", ErrNoMethod, name)}
			return
		}
		var args []glua.LValue
		if build != nil {
			args = build(vm.L)
		}
		values, err := vm.call(ctx, fn, args...)
		result <- callResult{values: values, err: err}
	}
	select {
	case vm.jobs <- job:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-vm.done:
		return nil, ErrVMClosed
	}
	select {
	case reply := <-result:
		return reply.values, reply.err
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-vm.done:
		return nil, ErrVMClosed
	}
}

// HasMethod reports whether a Lua table defines a method. The lookup runs on
// the VM dispatcher so it cannot race with other Lua work.
func (vm *VM) HasMethod(ctx context.Context, table *glua.LTable, name string) (bool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	result := make(chan bool, 1)
	job := func() { result <- table.RawGetString(name) != glua.LNil }
	select {
	case vm.jobs <- job:
	case <-ctx.Done():
		return false, ctx.Err()
	case <-vm.done:
		return false, ErrVMClosed
	}
	select {
	case exists := <-result:
		return exists, nil
	case <-ctx.Done():
		return false, ctx.Err()
	case <-vm.done:
		return false, ErrVMClosed
	}
}

// DoString executes a source chunk on the VM's dispatcher goroutine.
func (vm *VM) DoString(ctx context.Context, source string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	result := make(chan error, 1)
	job := func() {
		vm.L.SetContext(ctx)
		top := vm.L.GetTop()
		err := vm.L.DoString(source)
		vm.L.SetTop(top)
		result <- err
	}
	select {
	case vm.jobs <- job:
	case <-ctx.Done():
		return ctx.Err()
	case <-vm.done:
		return ErrVMClosed
	}
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-vm.done:
		return ErrVMClosed
	}
}

// Enqueue schedules work on the VM dispatcher without waiting for completion.
func (vm *VM) Enqueue(job func()) error {
	select {
	case vm.jobs <- job:
		return nil
	case <-vm.done:
		return ErrVMClosed
	}
}

// Publish delivers an extension event to the core bus.
func (vm *VM) Publish(e event.Event) error {
	if vm.bus == nil {
		return nil
	}
	e.OnBus = true
	return vm.bus.Publish(vm.ctx, e)
}

// Bus returns the core event bus shared with the app.
func (vm *VM) Bus() *event.Bus {
	return vm.bus
}

func (vm *VM) run() {
	defer close(vm.stopped)
	for {
		select {
		case <-vm.done:
			return
		case job := <-vm.jobs:
			vm.safeRun(job)
		}
	}
}

func (vm *VM) safeRun(job func()) {
	defer func() {
		if recovered := recover(); recovered != nil {
			_, _ = fmt.Fprintf(stderr(), "extension %q: Lua panic: %v\n", vm.Name, recovered)
		}
	}()
	job()
}

func (vm *VM) call(ctx context.Context, fn glua.LValue, args ...glua.LValue) (values []glua.LValue, err error) {
	vm.L.SetContext(ctx)
	top := vm.L.GetTop()
	defer func() {
		vm.L.SetTop(top)
		if recovered := recover(); recovered != nil {
			values = nil
			err = fmt.Errorf("extension %q: %v", vm.Name, recovered)
		}
	}()
	vm.L.Push(fn)
	for _, arg := range args {
		vm.L.Push(arg)
	}
	if callErr := vm.L.PCall(len(args), glua.MultRet, nil); callErr != nil {
		return nil, fmt.Errorf("extension %q: %w", vm.Name, callErr)
	}
	count := vm.L.GetTop() - top
	values = make([]glua.LValue, count)
	for i := 0; i < count; i++ {
		values[i] = vm.L.Get(top + 1 + i)
	}
	return values, nil
}

// Close stops processes, cancels subscriptions, and releases the interpreter.
func (vm *VM) Close() error {
	var errs []error
	vm.once.Do(func() {
		close(vm.done)
		vm.cancel()
		<-vm.stopped

		vm.mu.Lock()
		subs := vm.subscriptions
		processes := vm.processes
		vm.subscriptions = nil
		vm.processes = nil
		vm.mu.Unlock()

		for _, sub := range subs {
			sub.Cancel()
		}
		for _, child := range processes {
			if err := child.Stop(time.Second); err != nil {
				errs = append(errs, err)
			}
		}
		vm.state.Close()
	})
	return errors.Join(errs...)
}

func (vm *VM) trackSubscription(sub *event.Subscription) {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	vm.subscriptions = append(vm.subscriptions, sub)
}

func (vm *VM) trackProcess(child *process.Process) {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	vm.processes = append(vm.processes, child)
}

func (vm *VM) registerHarness(reg HarnessRegistration) error {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	if _, exists := vm.harnesses[reg.Name]; exists {
		return fmt.Errorf("extension %q: harness %q registered twice", vm.Name, reg.Name)
	}
	vm.harnesses[reg.Name] = reg
	return nil
}

func (vm *VM) registerTool(reg ToolRegistration) error {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	if _, exists := vm.tools[reg.Name]; exists {
		return fmt.Errorf("extension %q: tool %q registered twice", vm.Name, reg.Name)
	}
	vm.tools[reg.Name] = reg
	return nil
}

func (vm *VM) registerWorkflow(reg WorkflowRegistration) error {
	vm.mu.Lock()
	defer vm.mu.Unlock()
	if _, exists := vm.workflows[reg.Name]; exists {
		return fmt.Errorf("extension %q: workflow %q registered twice", vm.Name, reg.Name)
	}
	vm.workflows[reg.Name] = reg
	return nil
}

func (vm *VM) harnessRegistrations() []HarnessRegistration {
	vm.mu.RLock()
	defer vm.mu.RUnlock()
	result := make([]HarnessRegistration, 0, len(vm.harnesses))
	for _, reg := range vm.harnesses {
		result = append(result, reg)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result
}

func (vm *VM) toolRegistration(name string) (ToolRegistration, bool) {
	vm.mu.RLock()
	defer vm.mu.RUnlock()
	reg, ok := vm.tools[name]
	return reg, ok
}

func (vm *VM) workflowRegistration(name string) (WorkflowRegistration, bool) {
	vm.mu.RLock()
	defer vm.mu.RUnlock()
	reg, ok := vm.workflows[name]
	return reg, ok
}
