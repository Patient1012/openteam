// Package tui provides an interactive Bubble Tea client for OpenTeam.
package tui

import (
	"charm.land/lipgloss/v2"
)

// Shared theme for the OpenTeam TUI. Colors are chosen from the 256-color
// palette so the interface renders consistently on most terminals.
//
// Palette roles:
//
//	205 - magenta   : titles / brand
//	238 - gray      : panel borders
//	245 - light gray: muted / secondary text
//	86  - green     : active / selected
//	203 - red       : errors
//	42  - green     : success / completed
//	240 - darker gray: input / subtle borders
//	241 - gray      : conversation message separators
//	247 - very light gray: message timestamps / metadata
var (
	titleStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("205"))

	panelStyle = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("238"))

	mutedStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))
	activeStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("86"))
	errorStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	successStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	inputStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("86"))

	inputBorderStyle = lipgloss.NewStyle().
		Border(lipgloss.NormalBorder(), false, false, true, false).
		BorderForeground(lipgloss.Color("240"))

	helpStyle = lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(lipgloss.Color("238")).
		Padding(1, 2)

	helpKeyStyle = lipgloss.NewStyle().
		Bold(true).
		Foreground(lipgloss.Color("86"))

	helpDescStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))

	// Conversation message styles.
	userStyle   = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("86"))
	agentStyle  = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("205"))
	toolStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("245")).Italic(true)
	errorBlock  = lipgloss.NewStyle().Foreground(lipgloss.Color("203")).Bold(true)

	// State indicator styles.
	stateDoneStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("42"))
	stateRunningStyle = lipgloss.NewStyle().Bold(true).Foreground(lipgloss.Color("205"))
	stateFailStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("203"))
	statePendingStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("245"))

	// Selected row highlight.
	selectedRowStyle = lipgloss.NewStyle().Background(lipgloss.Color("238")).Bold(true)
)
