// Package tui provides an interactive Bubble Tea client for OpenTeam.
package tui

import (
	"fmt"
	"strings"

	"github.com/Patient1012/openteam/internal/core"
)

// agentStatus tracks whether an agent has active (pending/assigned) tasks.
type agentStatus struct {
	running   bool
	lastState core.TaskState
}

// Sidebar renders the left-hand panel containing the agents list and the
// tasks list.
type Sidebar struct {
	model *Model
}

// newSidebar builds a sidebar for the given model.
func newSidebar(m *Model) *Sidebar {
	return &Sidebar{model: m}
}

// refreshAgentStatus derives per-agent status from the current task list.
// An agent is considered "running" if any of its tasks are pending or
// assigned. The instance→definition lookup is done through the store.
func (s *Sidebar) refreshAgentStatus() {
	m := s.model
	m.agentStatus = make(map[string]agentStatus)
	for _, task := range m.tasks {
		inst, err := m.app.Store.GetAgentInstance(m.ctx, task.AgentID)
		if err != nil {
			continue
		}
		def, err := m.app.Store.GetAgentDefinition(m.ctx, inst.DefinitionID)
		if err != nil {
			continue
		}
		status := m.agentStatus[def.Name]
		switch task.State {
		case core.TaskPending, core.TaskAssigned:
			status.running = true
		}
		if task.State != core.TaskPending {
			status.lastState = task.State
		}
		m.agentStatus[def.Name] = status
	}
}

// agentsView renders the agents list with harness and status info.
func (s *Sidebar) agentsView(width, height int) string {
	m := s.model
	if len(m.agents) == 0 {
		return mutedStyle.Render("no agents configured")
	}

	lines := make([]string, 0, len(m.agents))
	for i, name := range m.agents {
		def := m.app.Config.Agents[name]
		status := m.agentStatus[name]

		var dot string
		switch {
		case status.running:
			dot = activeStyle.Render("●")
		case status.lastState == core.TaskFailed:
			dot = errorStyle.Render("●")
		case status.lastState == core.TaskCompleted:
			dot = successStyle.Render("●")
		default:
			dot = mutedStyle.Render("○")
		}

		marker := "  "
		if i == m.selectedAgent && m.focus == focusAgents {
			marker = "> "
		} else if i == m.selectedAgent {
			marker = "● "
		}

		line := fmt.Sprintf("%s%s %s  %s", marker, dot, name,
			mutedStyle.Render(def.Harness))
		if i == m.selectedAgent && m.focus == focusAgents {
			line = selectedRowStyle.Render(line)
		} else if i == m.selectedAgent {
			line = activeStyle.Render(line)
		}
		lines = append(lines, clip(line, width))
	}
	return fit(strings.Join(lines, "\n"), width, height)
}

// tasksView renders the recent tasks list with state indicators.
func (s *Sidebar) tasksView(width, height int) string {
	m := s.model
	if len(m.tasks) == 0 {
		return mutedStyle.Render("no tasks yet — send a message below")
	}

	lines := make([]string, 0, len(m.tasks))
	for i, task := range m.tasks {
		marker := "  "
		if i == m.selectedTask && m.focus == focusTasks {
			marker = "> "
		} else if i == m.selectedTask {
			marker = "● "
		}

		line := fmt.Sprintf("%s%s %s", marker, stateMark(task.State),
			clip(task.Description, width-10))
		if i == m.selectedTask && m.focus == focusTasks {
			line = selectedRowStyle.Render(line)
		} else if i == m.selectedTask {
			line = activeStyle.Render(line)
		}
		lines = append(lines, clip(line, width))
	}
	return fit(strings.Join(lines, "\n"), width, height)
}

// selectedTaskName returns the name of the agent that owns the selected task,
// or "" if unknown.
func (s *Sidebar) selectedTaskName() string {
	m := s.model
	if len(m.tasks) == 0 || m.selectedTask < 0 || m.selectedTask >= len(m.tasks) {
		return ""
	}
	task := m.tasks[m.selectedTask]
	inst, err := m.app.Store.GetAgentInstance(m.ctx, task.AgentID)
	if err != nil {
		return ""
	}
	def, err := m.app.Store.GetAgentDefinition(m.ctx, inst.DefinitionID)
	if err != nil {
		return ""
	}
	return def.Name
}
