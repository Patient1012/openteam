// Package tui provides an interactive Bubble Tea client for OpenTeam.
package tui

import (
	"strings"
)

// helpOverlay is a discoverable keyboard help overlay shown when the user
// presses `?`. It is drawn centered over the main UI.
type helpOverlay struct {
	visible bool
}

// newHelpOverlay creates a hidden help overlay.
func newHelpOverlay() *helpOverlay {
	return &helpOverlay{visible: false}
}

// toggle shows or hides the overlay.
func (h *helpOverlay) toggle() {
	h.visible = !h.visible
}

// render returns the overlay content as a string, or an empty string when
// hidden.
func (h *helpOverlay) render(width int) string {
	if !h.visible {
		return ""
	}

	rows := []struct {
		key  string
		desc string
	}{
		{"Tab / Shift+Tab", "cycle panel focus"},
		{"↑ / ↓", "navigate agents, tasks, or scroll conversation"},
		{"PgUp / PgDn", "scroll conversation page"},
		{"Enter", "submit message · select agent · open task"},
		{"Ctrl+Enter", "insert newline in message"},
		{"Ctrl+U", "clear message input"},
		{"Ctrl+R", "refresh task history"},
		{"Esc", "return focus to input"},
		{"?", "toggle this help overlay"},
		{"q / Ctrl+C", "quit and shut down"},
	}

	var lines []string
	lines = append(lines, titleStyle.Render("Keyboard shortcuts"))
	lines = append(lines, "")
	maxKey := 0
	for _, r := range rows {
		if len(r.key) > maxKey {
			maxKey = len(r.key)
		}
	}
	for _, r := range rows {
		pad := strings.Repeat(" ", maxKey-len(r.key)+2)
		lines = append(lines,
			helpKeyStyle.Render(r.key)+pad+helpDescStyle.Render(r.desc))
	}
	lines = append(lines, "")
	lines = append(lines, mutedStyle.Render("Press ? or Esc to close"))

	content := strings.Join(lines, "\n")
	boxWidth := 50
	if width < boxWidth {
		boxWidth = width - 4
	}
	return helpStyle.Width(boxWidth).Render(content)
}
