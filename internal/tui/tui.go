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

	minWidth  = 48
	minHeight = 12
)

// focusArea identifies which panel currently receives keyboard input.
type focusArea int

const (
	focusInput focusArea = iota
	focusAgents
	focusTasks
	focusConversation
)

// focusLabel returns a short label for the focus area, used in the status bar.
func (f focusArea) focusLabel() string {
	switch f {
	case focusInput:
		return "input"
	case focusAgents:
		return "agents"
	case focusTasks:
		return "tasks"
	case focusConversation:
		return "conversation"
	default:
		return "?"
	}
}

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

	sidebar *Sidebar
	help    *helpOverlay

	width  int
	height int

	agents        []string
	selectedAgent int
	agentStatus   map[string]agentStatus
	tasks         []core.Task
	selectedTask  int
	events        []event.Event
	conversations map[core.ID]*ConversationBuffer
	convID        core.ID // task ID whose conversation is displayed
	focus         focusArea
	input         *Textarea
	status        string
	quitting      bool
	submitting    bool // true while a submitted message is in flight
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

	m := &Model{
		app:           a,
		ctx:           ctx,
		cancel:        cancel,
		sub:           a.Bus.Subscribe(256),
		serve:         serve,
		width:         100,
		height:        30,
		agents:        agents,
		agentStatus:   make(map[string]agentStatus),
		conversations: make(map[core.ID]*ConversationBuffer),
		focus:         focusInput,
		input:         NewTextarea(),
		status:        "ready",
	}
	m.sidebar = newSidebar(m)
	m.help = newHelpOverlay()
	return m, nil
}

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.waitEvents(), m.waitServe(), m.reload(), m.scheduleRefresh())
}

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	// Help overlay: Esc always closes it when visible.
	if keyMsg, ok := msg.(tea.KeyPressMsg); ok {
		if keyMsg.Key().Code == tea.KeyEscape && m.help.visible {
			m.help.visible = false
			return m, nil
		}
	}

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
		// Route the event to the task-specific conversation buffer. Each
		// event is added exactly once: if the event's task is the currently
		// open conversation, that buffer already receives it via the
		// TaskID lookup below. Do not add it again via convID.
		if !msg.e.TaskID.Empty() {
			if _, ok := m.conversations[msg.e.TaskID]; !ok {
				m.conversations[msg.e.TaskID] = newConversationBuffer(msg.e.TaskID)
			}
			m.conversations[msg.e.TaskID].addEvent(msg.e)
		}
		var load tea.Cmd
		if !msg.e.TaskID.Empty() {
			load = m.loadTask(msg.e.TaskID)
		}
		return m, tea.Batch(load, m.waitEvents())

	case eventsClosedMsg:
		m.status = "event stream closed"
		return m, nil

	case taskMsg:
		m.submitting = false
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
	if m.help.visible {
		content := m.help.render(m.width)
		view := tea.NewView(content)
		view.AltScreen = true
		return view
	}

	var content string
	if m.width < minWidth || m.height < minHeight {
		content = "OpenTeam needs a larger terminal (>= 48x12).\n" +
			"Type a message and press enter: " + m.input.Text()
	} else {
		content = m.fullView()
	}
	view := tea.NewView(content)
	view.AltScreen = true
	return view
}

// fullView renders the complete workspace layout: header, split sidebar /
// conversation, input strip, and key hints.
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

	agentName := m.agents[m.selectedAgent]
	harnessName := m.app.Config.Agents[agentName].Harness
	header := titleStyle.Render("OpenTeam") + "  " +
		mutedStyle.Render(fmt.Sprintf("%d agents  ·  %d tasks  ·  %d events  ·  [%s · %s]",
			len(m.agents), len(m.tasks), len(m.events), agentName, harnessName))

	top := lipgloss.JoinHorizontal(lipgloss.Top,
		m.panel("Agents", m.sidebar.agentsView(leftWidth-4, topHeight-3), leftWidth, topHeight),
		m.panel("Conversation", m.conversationView(rightWidth-4, topHeight-3), rightWidth, topHeight))
	bottom := lipgloss.JoinHorizontal(lipgloss.Top,
		m.panel("Tasks", m.sidebar.tasksView(leftWidth-4, bottomHeight-3), leftWidth, bottomHeight),
		m.panel("Activity", m.eventsView(rightWidth-4, bottomHeight-3), rightWidth, bottomHeight))

	inputView := m.inputView()
	if m.quitting {
		inputView = mutedStyle.Render("shutting down…")
	}
	keys := fmt.Sprintf("Tab: %s · ↑↓: navigate · Enter: submit/open · ?: help · q: quit",
		m.focus.focusLabel())
	if m.status != "" {
		keys = m.status + "  ·  " + keys
	}
	if m.submitting {
		keys = mutedStyle.Render("● submitting…") + "  ·  " + keys
	}
	return lipgloss.JoinVertical(lipgloss.Left,
		header, top, bottom, inputStyle.Render(clip(inputView, m.width)), mutedStyle.Render(clip(keys, m.width)))
}

// conversationView renders the conversation buffer for the currently
// displayed task. If no task is selected, it shows a placeholder.
func (m *Model) conversationView(width, height int) string {
	if len(m.tasks) == 0 {
		return mutedStyle.Render("No tasks yet. Send a message to start a conversation.")
	}

	buf, ok := m.conversations[m.convID]
	if !ok || buf.numMessages() == 0 {
		// Show task detail as a fallback when there are no messages yet.
		if m.selectedTask >= 0 && m.selectedTask < len(m.tasks) {
			task := m.tasks[m.selectedTask]
			lines := []string{
				mutedStyle.Render("Task: " + string(task.ID)),
				mutedStyle.Render("State: " + string(task.State)),
				"",
				userStyle.Render("▶ user") + " " + mutedStyle.Render("now"),
				"    " + clip(task.Description, width-4),
				"",
				mutedStyle.Render("Send a message below to begin."),
			}
			return fit(strings.Join(lines, "\n"), width, height)
		}
		return mutedStyle.Render("Select a task to view its conversation.")
	}

	return buf.render(width, height)
}

// inputView renders the multiline composer strip. The first line shows the
// selected destination agent; wrapped/continuation lines are indented. A block
// cursor is rendered at the actual Textarea cursor position.
func (m *Model) inputView() string {
	lines := m.input.NumLines()
	agent := m.agents[m.selectedAgent]
	prefix := fmt.Sprintf("[%s] ▶ ", agent)
	prefixLen := len(prefix)

	out := make([]string, 0, lines)
	for i := 0; i < lines; i++ {
		line := m.input.LineAt(i)
		if i == 0 {
			line = prefix + line
		} else {
			line = strings.Repeat(" ", prefixLen) + line
		}
		out = append(out, line)
	}

	// Render the block cursor at the actual cursor position.
	cursorLine := m.input.CursorLine()
	cursorCol := m.input.CursorCol()
	if cursorLine >= 0 && cursorLine < len(out) {
		targetLine := out[cursorLine]
		// Account for the prefix on line 0.
		visualCol := cursorCol
		if cursorLine == 0 {
			visualCol += prefixLen
		}
		if visualCol >= 0 && visualCol <= len(targetLine) {
			out[cursorLine] = targetLine[:visualCol] + "▌" + targetLine[visualCol:]
		}
	}

	// Show submitting state.
	if m.submitting {
		out[len(out)-1] += "  submitting…"
	}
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

	// q quits from any panel except when composing a non-empty message.
	if key.Text == "q" && m.focus != focusInput {
		return m, m.shutdown()
	}

	// ? opens the help overlay from any panel except input (where it is
	// typed as a regular character).
	if key.Text == "?" && m.focus != focusInput {
		m.help.toggle()
		return m, nil
	}

	// Focus cycling works regardless of current focus.
	switch key.Code {
	case tea.KeyTab:
		if key.Mod&tea.ModShift != 0 {
			m.cycleFocus(-1)
		} else {
			m.cycleFocus(1)
		}
		return m, nil
	}

	// Context-sensitive handling per focus area.
	switch m.focus {
	case focusInput:
		return m.updateKeyInput(key)
	case focusAgents:
		return m.updateKeyAgents(key)
	case focusTasks:
		return m.updateKeyTasks(key)
	case focusConversation:
		return m.updateKeyConversation(key)
	}
	return m, nil
}

func (m *Model) cycleFocus(delta int) {
	areas := []focusArea{focusInput, focusAgents, focusTasks, focusConversation}
	idx := -1
	for i, a := range areas {
		if a == m.focus {
			idx = i
			break
		}
	}
	if idx < 0 {
		idx = 0
	}
	idx = (idx + delta + len(areas)) % len(areas)
	m.focus = areas[idx]
	m.status = "focus: " + m.focus.focusLabel()
}

func (m *Model) updateKeyInput(key tea.Key) (tea.Model, tea.Cmd) {
	switch key.Code {
	case tea.KeyEnter:
		return m.submit()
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
	case tea.KeyUp, tea.KeyDown:
		// In input focus, Up/Down move within the textarea lines if
		// multiline, otherwise cycle focus.
		if m.input.NumLines() > 1 {
			switch key.Code {
			case tea.KeyUp:
				m.input.CursorUp()
			case tea.KeyDown:
				m.input.CursorDown()
			}
			return m, nil
		}
		m.cycleFocus(1)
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

func (m *Model) updateKeyAgents(key tea.Key) (tea.Model, tea.Cmd) {
	switch key.Code {
	case tea.KeyEnter:
		if len(m.agents) > 0 {
			m.status = "agent: " + m.agents[m.selectedAgent]
			m.focus = focusInput
		}
		return m, nil
	case tea.KeyUp:
		if m.selectedAgent > 0 {
			m.selectedAgent--
		}
		return m, nil
	case tea.KeyDown:
		if m.selectedAgent < len(m.agents)-1 {
			m.selectedAgent++
		}
		return m, nil
	case tea.KeyEscape:
		m.focus = focusInput
		return m, nil
	}
	return m, nil
}

func (m *Model) updateKeyTasks(key tea.Key) (tea.Model, tea.Cmd) {
	switch key.Code {
	case tea.KeyEnter:
		if len(m.tasks) > 0 && m.selectedTask >= 0 && m.selectedTask < len(m.tasks) {
			m.openTaskConversation(m.tasks[m.selectedTask].ID)
			m.focus = focusConversation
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
	case tea.KeyEscape:
		m.focus = focusInput
		return m, nil
	}
	return m, nil
}

func (m *Model) updateKeyConversation(key tea.Key) (tea.Model, tea.Cmd) {
	buf, _ := m.conversations[m.convID]
	if buf == nil {
		m.focus = focusInput
		return m, nil
	}
	switch key.Code {
	case tea.KeyUp:
		buf.scroll(1)
		return m, nil
	case tea.KeyDown:
		buf.scroll(-1)
		return m, nil
	case tea.KeyPgUp:
		buf.scroll(10)
		return m, nil
	case tea.KeyPgDown:
		buf.scroll(-10)
		return m, nil
	case tea.KeyEscape:
		m.focus = focusInput
		return m, nil
	case tea.KeyEnter:
		m.focus = focusInput
		return m, nil
	}
	return m, nil
}

// openTaskConversation switches the conversation view to the given task,
// creating a buffer if needed. Persisted messages are loaded from the store
// and seeded into the buffer; the task description is shown as a system note
// only when there are no persisted messages.
func (m *Model) openTaskConversation(id core.ID) {
	if _, ok := m.conversations[id]; !ok {
		buf := newConversationBuffer(id)

		// Load persisted conversation history from the store.
		stored, err := m.app.Store.ListMessages(m.ctx, id)
		if err == nil {
			for _, msg := range stored {
				buf.addStoreMessage(msg)
			}
		}

		// If no messages were persisted yet, show the task description as a
		// system note so the conversation isn't blank. Look up the task by
		// ID rather than relying on the selected task index.
		if buf.numMessages() == 0 {
			var task *core.Task
			for i := range m.tasks {
				if m.tasks[i].ID == id {
					task = &m.tasks[i]
					break
				}
			}
			if task != nil {
				buf.messages = append(buf.messages, ConversationMessage{
					Role:   RoleSystem,
					Text:   fmt.Sprintf("task created: %s", task.Description),
					At:     task.CreatedAt,
					TaskID: id,
				})
			}
		}

		m.conversations[id] = buf
	}
	m.convID = id
	m.conversations[id].scrollToBottom()
}

// submit queues the composed message to the selected agent.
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
	m.submitting = true
	return m, func() tea.Msg {
		task, err := m.app.Submit(m.ctx, agent, text)
		if err != nil {
			m.submitting = false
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
	m.sidebar.refreshAgentStatus()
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
	style := panelStyle.Width(max(3, width)).Height(max(1, height-2))
	body := titleStyle.Render(title) + "\n" + fit(content, max(1, width-4), max(1, height-3))
	return style.Render(body)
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
