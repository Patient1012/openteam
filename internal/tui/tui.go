// Package tui provides an interactive Bubble Tea client for OpenTeam. The model
// never calls blocking core APIs from its update loop: submissions, refreshes,
// and shutdown run as commands and return typed messages.
package tui

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/Patient1012/openteam/internal/app"
	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/event"
)

const (
	maxEvents = 200
	maxTasks  = 100
)

// Asynchronous results delivered to Update.
type eventMsg struct{ e event.Event }
type eventsClosedMsg struct{}
type taskMsg struct {
	task core.Task
	err  error
}
type tasksMsg struct {
	tasks []core.Task
	err   error
}
type serveMsg struct{ err error }
type shutdownMsg struct{ err error }
type refreshTickMsg time.Time

// Model is the complete interactive state of the client.
type Model struct {
	app    *app.App
	ctx    context.Context
	cancel context.CancelFunc
	sub    *event.Subscription
	serve  <-chan error

	width  int
	height int

	agents        []string
	selectedAgent int
	tasks         []core.Task
	selectedTask  int
	events        []event.Event
	input         *Textarea
	status        string
	quitting      bool
}

// New builds a TUI model around an already configured App. It subscribes to
// the event bus before starting the worker pool so no early event is lost.
// The caller retains ownership of the App and should call Close after the
// Bubble Tea program exits.
func New(a *app.App) (*Model, error) {
	if a == nil {
		return nil, errors.New("tui: app is required")
	}
	ctx, cancel := context.WithCancel(context.Background())
	agents := make([]string, 0, len(a.Config.Agents))
	for name := range a.Config.Agents {
		agents = append(agents, name)
	}
	sort.Strings(agents)

	serve := make(chan error, 1)
	go func() {
		serve <- a.Serve(ctx)
		close(serve)
	}()

	return &Model{
		app:    a,
		ctx:    ctx,
		cancel: cancel,
		sub:    a.Bus.Subscribe(256),
		serve:  serve,
		width:  100,
		height: 30,
		agents:   agents,
		input:    NewTextarea(),
		status:   "ready",
	}, nil
}

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.waitEvents(), m.waitServe(), m.reload(), m.scheduleRefresh())
}

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil

	case tea.KeyPressMsg:
		return m.updateKey(msg)

	case tea.PasteMsg:
		m.input.InsertString(msg.Content)
		return m, nil

	case eventMsg:
		m.appendEvent(msg.e)
		var load tea.Cmd
		if !msg.e.TaskID.Empty() {
			load = m.loadTask(msg.e.TaskID)
		}
		return m, tea.Batch(load, m.waitEvents())

	case eventsClosedMsg:
		m.status = "event stream closed"
		return m, nil

	case taskMsg:
		if msg.err != nil {
			m.status = "refresh: " + msg.err.Error()
			return m, nil
		}
		m.upsertTask(msg.task)
		return m, nil

	case tasksMsg:
		if msg.err != nil {
			m.status = "refresh: " + msg.err.Error()
			return m, nil
		}
		m.mergeTasks(msg.tasks)
		return m, nil

	case serveMsg:
		if msg.err != nil && !errors.Is(msg.err, context.Canceled) && !m.quitting {
			m.status = "worker pool stopped: " + msg.err.Error()
		}
		return m, nil

	case refreshTickMsg:
		if m.quitting {
			return m, nil
		}
		return m, tea.Batch(m.reload(), m.scheduleRefresh())

	case shutdownMsg:
		m.quitting = true
		if msg.err != nil {
			m.status = "shutdown: " + msg.err.Error()
		} else {
			m.status = "shut down"
		}
		return m, tea.Quit
	}
	return m, nil
}

// View implements tea.Model.
func (m *Model) View() tea.View {
	var content string
	if m.width < 48 || m.height < 12 {
		content = "Terminal is too small for OpenTeam (>= 48x12).\n" +
			"Type a message and press enter: " + m.input.Text()
	} else {
		content = m.fullView()
	}
	view := tea.NewView(content)
	view.AltScreen = true
	return view
}

func (m *Model) fullView() string {

	leftWidth := m.width / 3
	if leftWidth < 24 {
		leftWidth = 24
	}
	if leftWidth > m.width-32 {
		leftWidth = m.width - 32
	}
	rightWidth := m.width - leftWidth - 1

	bodyHeight := m.height - 5
	topHeight := bodyHeight / 3
	if topHeight < 4 {
		topHeight = 4
	}
	bottomHeight := bodyHeight - topHeight - 1
	if bottomHeight < 4 {
		bottomHeight = 4
	}

	header := titleStyle.Render("OpenTeam") + mutedStyle.Render(
		fmt.Sprintf("  %d agents  ·  %d tasks  ·  %d events", len(m.agents), len(m.tasks), len(m.events)))
	top := lipgloss.JoinHorizontal(lipgloss.Top,
		m.panel("Agents", m.agentsView(leftWidth-4, topHeight-3), leftWidth, topHeight),
		m.panel("Task detail", m.detailView(rightWidth-4, topHeight-3), rightWidth, topHeight))
	bottom := lipgloss.JoinHorizontal(lipgloss.Top,
		m.panel("Tasks", m.tasksView(leftWidth-4, bottomHeight-3), leftWidth, bottomHeight),
		m.panel("Events", m.eventsView(rightWidth-4, bottomHeight-3), rightWidth, bottomHeight))

	inputView := m.inputView()
	if m.quitting {
		inputView = mutedStyle.Render("shutting down…")
	}
	keys := "enter submit · tab agent · ↑↓ task · ctrl+r refresh · ctrl+u clear · q quit"
	if m.status != "" {
		keys = m.status + "  ·  " + keys
	}
	return lipgloss.JoinVertical(lipgloss.Left,
		header, top, bottom, inputStyle.Render(clip(inputView, m.width)), mutedStyle.Render(clip(keys, m.width)))
}

// inputView renders the multiline composer strip. The first line shows the
// selected destination agent; wrapped/continuation lines are indented. A block
// cursor marks the end of the last line.
func (m *Model) inputView() string {
	lines := m.input.NumLines()
	agent := m.agents[m.selectedAgent]
	prefix := fmt.Sprintf("[%s] ▶ ", agent)
	out := make([]string, 0, lines)
	for i := 0; i < lines; i++ {
		line := m.input.LineAt(i)
		if i == 0 {
			line = prefix + line
		} else {
			line = strings.Repeat(" ", len(prefix)) + line
		}
		out = append(out, line)
	}
	out[len(out)-1] += "▌"
	return strings.Join(out, "\n")
}

func (m *Model) updateKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.Keystroke() {
	case "ctrl+c":
		return m, m.shutdown()
	case "ctrl+u":
		m.input.Clear()
		m.status = "input cleared"
		return m, nil
	case "ctrl+r":
		return m, m.reload()
	case "ctrl+enter":
		m.input.Enter()
		return m, nil
	}

	key := msg.Key()
	switch key.Code {
	case tea.KeyEnter:
		return m.submit()
	case tea.KeyTab:
		if len(m.agents) > 0 {
			m.selectedAgent = (m.selectedAgent + 1) % len(m.agents)
			m.status = "agent: " + m.agents[m.selectedAgent]
		}
		return m, nil
	case tea.KeyUp:
		m.moveTask(-1)
		return m, nil
	case tea.KeyDown:
		m.moveTask(1)
		return m, nil
	case tea.KeyPgUp:
		m.moveTask(-5)
		return m, nil
	case tea.KeyPgDown:
		m.moveTask(5)
		return m, nil
	case tea.KeyBackspace:
		m.input.Backspace()
		return m, nil
	case tea.KeyDelete:
		m.input.Delete()
		return m, nil
	case tea.KeyEscape:
		m.input.Clear()
		return m, nil
	case tea.KeyLeft:
		m.input.CursorLeft()
		return m, nil
	case tea.KeyRight:
		m.input.CursorRight()
		return m, nil
	case tea.KeyHome:
		m.input.col = 0
		return m, nil
	case tea.KeyEnd:
		m.input.col = len([]rune(m.input.currentLine()))
		return m, nil
	}

	if key.Text != "" && key.Mod&^(tea.ModShift|tea.ModCapsLock) == 0 {
		if key.Text == "q" && m.input.Text() == "" {
			return m, m.shutdown()
		}
		m.input.InsertString(key.Text)
	}
	return m, nil
}

func (m *Model) submit() (tea.Model, tea.Cmd) {
	text := strings.TrimSpace(m.input.Text())
	if text == "" {
		m.status = "type a message first"
		return m, nil
	}
	if len(m.agents) == 0 {
		m.status = "no agents configured"
		return m, nil
	}
	agent := m.agents[m.selectedAgent]
	m.input.Clear()
	m.status = "queued for " + agent
	return m, func() tea.Msg {
		task, err := m.app.Submit(m.ctx, agent, text)
		if err != nil {
			return taskMsg{err: err}
		}
		// Submit returns the in-memory task that workers may already be
		// mutating. Read a fresh copy from the store instead.
		stored, err := m.app.Store.GetTask(m.ctx, task.ID)
		return taskMsg{task: derefTask(stored), err: err}
	}
}

func derefTask(task *core.Task) core.Task {
	if task == nil {
		return core.Task{}
	}
	return *task
}

func (m *Model) shutdown() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		err := m.app.Shutdown(ctx)
		m.cancel()
		select {
		case <-m.serve:
		case <-ctx.Done():
			err = errors.Join(err, ctx.Err())
		}
		return shutdownMsg{err: err}
	}
}

func (m *Model) waitEvents() tea.Cmd {
	return func() tea.Msg {
		select {
		case e, ok := <-m.sub.C():
			if !ok {
				return eventsClosedMsg{}
			}
			return eventMsg{e: e}
		case <-m.sub.Done():
			return eventsClosedMsg{}
		}
	}
}

func (m *Model) waitServe() tea.Cmd {
	return func() tea.Msg {
		select {
		case err, ok := <-m.serve:
			if !ok {
				return nil
			}
			return serveMsg{err: err}
		case <-m.ctx.Done():
			return nil
		}
	}
}

func (m *Model) reload() tea.Cmd {
	return func() tea.Msg {
		tasks, err := m.app.Store.ListAllTasks(m.ctx)
		return tasksMsg{tasks: tasks, err: err}
	}
}

func (m *Model) loadTask(id core.ID) tea.Cmd {
	return func() tea.Msg {
		task, err := m.app.Store.GetTask(m.ctx, id)
		return taskMsg{task: derefTask(task), err: err}
	}
}

func (m *Model) scheduleRefresh() tea.Cmd {
	return tea.Tick(2*time.Second, func(t time.Time) tea.Msg { return refreshTickMsg(t) })
}

func (m *Model) appendEvent(e event.Event) {
	m.events = append(m.events, e)
	if len(m.events) > maxEvents {
		m.events = m.events[len(m.events)-maxEvents:]
	}
}

func (m *Model) upsertTask(task core.Task) {
	if task.ID.Empty() {
		return
	}
	m.mergeTasks([]core.Task{task})
}

func (m *Model) mergeTasks(incoming []core.Task) {
	selected := m.selectedTaskID()
	byID := make(map[core.ID]core.Task, len(m.tasks)+len(incoming))
	for _, task := range m.tasks {
		byID[task.ID] = task
	}
	for _, task := range incoming {
		if task.ID.Empty() {
			continue
		}
		byID[task.ID] = task
	}
	m.tasks = make([]core.Task, 0, len(byID))
	for _, task := range byID {
		m.tasks = append(m.tasks, task)
	}
	sort.Slice(m.tasks, func(i, j int) bool {
		if m.tasks[i].CreatedAt.Equal(m.tasks[j].CreatedAt) {
			return m.tasks[i].ID > m.tasks[j].ID
		}
		return m.tasks[i].CreatedAt.After(m.tasks[j].CreatedAt)
	})
	if len(m.tasks) > maxTasks {
		m.tasks = m.tasks[:maxTasks]
	}
	m.selectedTask = indexOfTask(m.tasks, selected)
	if m.selectedTask < 0 {
		m.selectedTask = 0
	}
}

func (m *Model) selectedTaskID() core.ID {
	if len(m.tasks) == 0 || m.selectedTask < 0 || m.selectedTask >= len(m.tasks) {
		return ""
	}
	return m.tasks[m.selectedTask].ID
}

func indexOfTask(tasks []core.Task, id core.ID) int {
	for i, task := range tasks {
		if task.ID == id {
			return i
		}
	}
	return -1
}

func (m *Model) moveTask(delta int) {
	if len(m.tasks) == 0 {
		return
	}
	m.selectedTask += delta
	if m.selectedTask < 0 {
		m.selectedTask = 0
	}
	if m.selectedTask >= len(m.tasks) {
		m.selectedTask = len(m.tasks) - 1
	}
}

func (m *Model) panel(title, content string, width, height int) string {
	// Lipgloss Width is the total panel width including padding and border;
	// Height is the content height and excludes the two border rows.
	style := panelStyle.Width(max(3, width)).Height(max(1, height-2))
	body := titleStyle.Render(title) + "\n" + fit(content, max(1, width-4), max(1, height-3))
	return style.Render(body)
}

func (m *Model) agentsView(width, height int) string {
	if len(m.agents) == 0 {
		return mutedStyle.Render("no agents configured")
	}
	lines := make([]string, 0, len(m.agents))
	for i, name := range m.agents {
		marker := "  "
		if i == m.selectedAgent {
			marker = "> "
		}
		line := marker + name + "  " + mutedStyle.Render(m.app.Config.Agents[name].Harness)
		if i == m.selectedAgent {
			line = activeStyle.Render(line)
		}
		lines = append(lines, clip(line, width))
	}
	return fit(strings.Join(lines, "\n"), width, height)
}

func (m *Model) tasksView(width, height int) string {
	if len(m.tasks) == 0 {
		return mutedStyle.Render("no tasks yet — type a message below")
	}
	lines := make([]string, 0, len(m.tasks))
	for i, task := range m.tasks {
		marker := "  "
		if i == m.selectedTask {
			marker = "> "
		}
		line := fmt.Sprintf("%s%s %s", marker, stateMark(task.State), clip(task.Description, width-20))
		if i == m.selectedTask {
			line = activeStyle.Render(line)
		}
		lines = append(lines, clip(line, width))
	}
	return fit(strings.Join(lines, "\n"), width, height)
}

func stateMark(state core.TaskState) string {
	switch state {
	case core.TaskCompleted:
		return successStyle.Render("[ok]")
	case core.TaskFailed:
		return errorStyle.Render("[!!]")
	case core.TaskAssigned:
		return activeStyle.Render("[>>]")
	default:
		return mutedStyle.Render("[..]")
	}
}

func (m *Model) detailView(width, height int) string {
	if len(m.tasks) == 0 || m.selectedTask < 0 || m.selectedTask >= len(m.tasks) {
		return mutedStyle.Render("Select a task to inspect its result.")
	}
	task := m.tasks[m.selectedTask]
	lines := []string{
		clip("id: "+string(task.ID), width),
		clip("state: "+string(task.State), width),
		clip("agent instance: "+string(task.AgentID), width),
		clip("message: "+task.Description, width),
	}
	if task.Error != "" {
		lines = append(lines, errorStyle.Render(clip("error: "+task.Error, width)))
	}
	if task.Result != "" {
		lines = append(lines, mutedStyle.Render(clip("result: "+task.Result, width)))
	}
	return fit(strings.Join(lines, "\n"), width, height)
}

func (m *Model) eventsView(width, height int) string {
	if len(m.events) == 0 {
		return mutedStyle.Render("Waiting for events…")
	}
	start := len(m.events) - height
	if start < 0 {
		start = 0
	}
	lines := make([]string, 0, height)
	for _, e := range m.events[start:] {
		line := fmt.Sprintf("%s %-20s", e.At.Format("15:04:05"), string(e.Type))
		if !e.TaskID.Empty() {
			line += " " + clip(string(e.TaskID), 14)
		}
		if summary := eventSummary(e); summary != "" {
			line += " " + summary
		}
		lines = append(lines, clip(line, width))
	}
	return fit(strings.Join(lines, "\n"), width, height)
}

func eventSummary(e event.Event) string {
	switch payload := e.Payload.(type) {
	case event.MessagePayload:
		return payload.Text
	case event.ErrorPayload:
		return payload.Message
	case event.ToolPayload:
		if payload.Name != "" {
			return payload.Name
		}
		return payload.Output
	default:
		if e.Payload == nil {
			return ""
		}
		return fmt.Sprint(e.Payload)
	}
}

func clip(s string, width int) string {
	if width <= 0 {
		return ""
	}
	s = strings.ReplaceAll(s, "\n", " ")
	if ansi.StringWidth(s) <= width {
		return s
	}
	if width == 1 {
		return "…"
	}
	// ANSI-aware truncation keeps style sequences intact and respects wide
	// glyphs, which matters for styled task and event rows.
	return ansi.Truncate(s, width, "…")
}

func fit(s string, width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for i, line := range lines {
		lines[i] = clip(line, width)
	}
	return strings.Join(lines, "\n")
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}
