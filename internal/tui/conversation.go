// Package tui provides an interactive Bubble Tea client for OpenTeam.
package tui

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Patient1012/openteam/internal/core"
	"github.com/Patient1012/openteam/internal/event"
	"github.com/Patient1012/openteam/internal/store"
)

// MessageRole identifies who produced a conversation message.
type MessageRole string

const (
	RoleUser   MessageRole = "user"
	RoleAgent  MessageRole = "agent"
	RoleTool   MessageRole = "tool"
	RoleError  MessageRole = "error"
	RoleSystem MessageRole = "system"
)

// ConversationMessage is one rendered message in a task conversation.
type ConversationMessage struct {
	Role      MessageRole
	Text      string
	At        time.Time
	TaskID    core.ID
	ToolName  string
	ToolInput string
	ToolOutput string
	Streaming bool
}

// ConversationBuffer holds the reconstructed conversation for one task.
// Events are translated into messages and appended; the buffer owns its own
// scroll offset.
type ConversationBuffer struct {
	taskID  core.ID
	messages []ConversationMessage
	offset  int // lines scrolled up from the bottom (0 = at bottom)
}

// newConversationBuffer creates an empty buffer for the given task.
func newConversationBuffer(taskID core.ID) *ConversationBuffer {
	return &ConversationBuffer{
		taskID:  taskID,
		messages: nil,
		offset:   0,
	}
}

// addEvent translates one core event into zero or more conversation messages.
// Only events matching the buffer's taskID are stored.
func (c *ConversationBuffer) addEvent(e event.Event) {
	if e.TaskID != c.taskID {
		return
	}
	switch e.Type {
	case event.MessageStarted:
		payload, _ := e.Payload.(event.MessagePayload)
		c.messages = append(c.messages, ConversationMessage{
			Role:   RoleUser,
			Text:   payload.Text,
			At:     e.At,
			TaskID: e.TaskID,
		})
	case event.MessageUpdated:
		payload, _ := e.Payload.(event.MessagePayload)
		// Streaming: update the last agent message in place if it is still
		// streaming, otherwise append a new streaming agent message.
		if len(c.messages) > 0 {
			last := &c.messages[len(c.messages)-1]
			if last.Role == RoleAgent && last.Streaming {
				last.Text = payload.Text
				last.At = e.At
				return
			}
		}
		c.messages = append(c.messages, ConversationMessage{
			Role:      RoleAgent,
			Text:      payload.Text,
			At:        e.At,
			TaskID:    e.TaskID,
			Streaming: true,
		})
	case event.MessageCompleted:
		payload, _ := e.Payload.(event.MessagePayload)
		// Finalize any streaming agent message.
		if len(c.messages) > 0 {
			last := &c.messages[len(c.messages)-1]
			if last.Role == RoleAgent && last.Streaming {
				last.Text = payload.Text
				last.Streaming = false
				last.At = e.At
				return
			}
		}
		c.messages = append(c.messages, ConversationMessage{
			Role:   RoleAgent,
			Text:   payload.Text,
			At:     e.At,
			TaskID: e.TaskID,
		})
	case event.ToolStarted:
		payload, _ := e.Payload.(event.ToolPayload)
		c.messages = append(c.messages, ConversationMessage{
			Role:     RoleTool,
			Text:     payload.Input,
			At:       e.At,
			TaskID:   e.TaskID,
			ToolName: payload.Name,
			ToolInput: payload.Input,
		})
	case event.ToolCompleted:
		payload, _ := e.Payload.(event.ToolPayload)
		// Attach the result to the last matching tool call if possible.
		for i := len(c.messages) - 1; i >= 0; i-- {
			if c.messages[i].Role == RoleTool &&
				c.messages[i].ToolName == payload.Name &&
				c.messages[i].ToolOutput == "" {
				c.messages[i].ToolOutput = payload.Output
				c.messages[i].Text = payload.Output
				return
			}
		}
		c.messages = append(c.messages, ConversationMessage{
			Role:     RoleTool,
			Text:     payload.Output,
			At:       e.At,
			TaskID:   e.TaskID,
			ToolName: payload.Name,
			ToolOutput: payload.Output,
		})
	case event.AgentError:
		payload, _ := e.Payload.(event.ErrorPayload)
		c.messages = append(c.messages, ConversationMessage{
			Role:   RoleError,
			Text:   payload.Message,
			At:     e.At,
			TaskID: e.TaskID,
		})
	case event.TaskFailed:
		payload, _ := e.Payload.(event.ErrorPayload)
		c.messages = append(c.messages, ConversationMessage{
			Role:   RoleError,
			Text:   fmt.Sprintf("task failed: %s", payload.Message),
			At:     e.At,
			TaskID: e.TaskID,
		})
	case event.TaskCompleted:
		c.messages = append(c.messages, ConversationMessage{
			Role:   RoleSystem,
			Text:   "task completed",
			At:     e.At,
			TaskID: e.TaskID,
		})
	}
}

// addStoreMessage appends a persisted store.Message to the buffer without
// event-specific logic (streaming detection, tool matching, etc.). Used when
// restoring conversation history from the store.
func (c *ConversationBuffer) addStoreMessage(msg store.Message) {
	c.messages = append(c.messages, ConversationMessage{
		Role:      MessageRole(msg.Role),
		Text:      msg.Text,
		At:        msg.CreatedAt,
		TaskID:    msg.TaskID,
		ToolName:  msg.ToolName,
		ToolInput: msg.ToolInput,
		ToolOutput: msg.ToolOutput,
		Streaming: msg.Streaming,
	})
}

// numMessages returns the total message count.
func (c *ConversationBuffer) numMessages() int {
	return len(c.messages)
}

// lastMessage returns the most recent message, or nil if empty.
func (c *ConversationBuffer) lastMessage() *ConversationMessage {
	if len(c.messages) == 0 {
		return nil
	}
	return &c.messages[len(c.messages)-1]
}

// scroll moves the view up (positive) or down (negative) by delta lines.
func (c *ConversationBuffer) scroll(delta int) {
	c.offset += delta
	if c.offset < 0 {
		c.offset = 0
	}
}

// scrollToBottom jumps to the most recent messages.
func (c *ConversationBuffer) scrollToBottom() {
	c.offset = 0
}

// maxOffset returns the maximum scroll offset possible given a viewport
// height. Callers use this to clamp the offset.
func (c *ConversationBuffer) maxOffset(width, height int) int {
	total := 0
	for _, msg := range c.messages {
		total += c.messageLineCount(msg, width)
	}
	// one blank separator per message
	total += len(c.messages)
	if total <= height {
		return 0
	}
	return total - height
}

// messageLineCount returns the number of screen lines one message occupies.
func (c *ConversationBuffer) messageLineCount(msg ConversationMessage, width int) int {
	count := 1 // header
	body := msg.Text
	if msg.Streaming {
		body += "…"
	}
	wrapWidth := width - 4
	if wrapWidth < 1 {
		wrapWidth = 1
	}
	for _, paragraph := range strings.Split(body, "\n") {
		if paragraph == "" {
			count++
			continue
		}
		runes := []rune(paragraph)
		for len(runes) > 0 {
			count++
			if len(runes) > wrapWidth {
				runes = runes[wrapWidth:]
			} else {
				runes = nil
			}
		}
	}
	count++ // separator blank line
	return count
}

// render returns the conversation buffer as screen lines (oldest first),
// respecting the scroll offset and viewport height.
func (c *ConversationBuffer) render(width, height int) string {
	if len(c.messages) == 0 {
		return mutedStyle.Render("No messages yet. Select a task or send a message.")
	}

	// Build all rendered lines (oldest first).
	allLines := c.renderAll(width)

	totalLines := len(allLines)
	if totalLines == 0 {
		return ""
	}

	// Clamp offset.
	maxOff := totalLines - height
	if maxOff < 0 {
		maxOff = 0
	}
	if c.offset > maxOff {
		c.offset = maxOff
	}

	start := totalLines - height - c.offset
	if start < 0 {
		start = 0
	}
	end := start + height
	if end > totalLines {
		end = totalLines
	}

	lines := allLines[start:end]
	return strings.Join(lines, "\n")
}

// renderAll converts every message into one or more screen lines (oldest
// first), respecting the width for wrapping/truncation.
func (c *ConversationBuffer) renderAll(width int) []string {
	var lines []string
	for _, msg := range c.messages {
		lines = append(lines, c.renderMessage(msg, width)...)
	}
	return lines
}

func (c *ConversationBuffer) renderMessage(msg ConversationMessage, width int) []string {
	var lines []string
	prefix := c.rolePrefix(msg)
	header := prefix + " " + msg.At.Format("15:04:05")
	if msg.Role == RoleTool && msg.ToolName != "" {
		header += " [" + msg.ToolName + "]"
	}
	body := msg.Text
	if msg.Streaming {
		body += "…"
	}

	lines = append(lines, clip(header, width))

	for _, paragraph := range strings.Split(body, "\n") {
		if paragraph == "" {
			lines = append(lines, "")
			continue
		}
		wrapWidth := width - 4
		if wrapWidth < 1 {
			wrapWidth = 1
		}
		wrapped := wrap(paragraph, wrapWidth)
		for _, w := range wrapped {
			lines = append(lines, "    "+clip(w, width-4))
		}
	}
	lines = append(lines, "") // separator blank line
	return lines
}

func (c *ConversationBuffer) rolePrefix(msg ConversationMessage) string {
	switch msg.Role {
	case RoleUser:
		return userStyle.Render("▶ user")
	case RoleAgent:
		if msg.Streaming {
			return agentStyle.Render("● agent")
		}
		return agentStyle.Render("✓ agent")
	case RoleTool:
		return toolStyle.Render("⌘ tool")
	case RoleError:
		return errorStyle.Render("✗ error")
	case RoleSystem:
		return mutedStyle.Render("— system")
	default:
		return mutedStyle.Render("?")
	}
}

// wrap splits s into lines no longer than maxLen runes.
func wrap(s string, maxLen int) []string {
	if maxLen <= 0 {
		return []string{s}
	}
	runes := []rune(s)
	if len(runes) <= maxLen {
		return []string{s}
	}
	var lines []string
	for len(runes) > maxLen {
		lines = append(lines, string(runes[:maxLen]))
		runes = runes[maxLen:]
	}
	lines = append(lines, string(runes))
	return lines
}

// sortByTime returns messages sorted oldest-first by timestamp.
func sortByTime(messages []ConversationMessage) []ConversationMessage {
	out := make([]ConversationMessage, len(messages))
	copy(out, messages)
	sort.Slice(out, func(i, j int) bool {
		return out[i].At.Before(out[j].At)
	})
	return out
}
