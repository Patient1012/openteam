// Package pi implements a client for Pi's RPC mode. All JSONL framing and
// Pi-to-internal translation stays inside this adapter.
package pi

import (
	"encoding/json"
	"fmt"
	"io"
)

// Message is one Pi RPC record. A response uses Type "response" and an ID;
// events use a descriptive type and no ID.
type Message struct {
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	Command string          `json:"command,omitempty"`
	Success *bool           `json:"success,omitempty"`
	Error   string          `json:"error,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`

	Message               json.RawMessage   `json:"message,omitempty"`
	Messages              []json.RawMessage `json:"messages,omitempty"`
	AssistantMessageEvent *AssistantEvent   `json:"assistantMessageEvent,omitempty"`
	ToolCallID            string            `json:"toolCallId,omitempty"`
	ToolName              string            `json:"toolName,omitempty"`
	Args                  json.RawMessage   `json:"args,omitempty"`
	Result                json.RawMessage   `json:"result,omitempty"`
	IsError               bool              `json:"isError,omitempty"`
	ErrorMessage          string            `json:"errorMessage,omitempty"`
	ExtensionPath         string            `json:"extensionPath,omitempty"`
	Event                 string            `json:"event,omitempty"`
	Provider              string            `json:"provider,omitempty"`
	ModelID               string            `json:"modelId,omitempty"`
}

// AssistantEvent is the streaming delta carried by message_update.
type AssistantEvent struct {
	Type     string          `json:"type"`
	Delta    string          `json:"delta,omitempty"`
	Content  json.RawMessage `json:"content,omitempty"`
	Partial  json.RawMessage `json:"partial,omitempty"`
	Reason   string          `json:"reason,omitempty"`
	ToolCall json.RawMessage `json:"toolCall,omitempty"`
}

// ContentBlock is a text, thinking, or tool-call block in an agent message.
type ContentBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	Thinking  string          `json:"thinking,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
}

// AgentMessage is the subset of assistant messages used for final results.
type AgentMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	StopReason string          `json:"stopReason,omitempty"`
}

// StateData is the subset of get_state used for the harness session ref.
type StateData struct {
	SessionID   string `json:"sessionId,omitempty"`
	SessionFile string `json:"sessionFile,omitempty"`
}

// NewSessionData is the data returned by new_session.
type NewSessionData struct {
	Cancelled bool `json:"cancelled,omitempty"`
}

// ToolResultData carries the output of a completed tool call.
type ToolResultData struct {
	Content json.RawMessage `json:"content,omitempty"`
}

// Write writes one JSONL record followed by LF.
func Write(w io.Writer, msg Message) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("pi: marshal message: %w", err)
	}
	if _, err := io.WriteString(w, string(data)+"\n"); err != nil {
		return fmt.Errorf("pi: write message: %w", err)
	}
	return nil
}

// Decode parses one Pi RPC record. Pi strips an optional CR from CRLF input;
// bufio.Scanner used by the process runner does the same on stdout.
func Decode(line string) (Message, error) {
	var msg Message
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		return Message{}, fmt.Errorf("pi: invalid record %q: %w", line, err)
	}
	return msg, nil
}

// MustData marshals command data, panicking only for programmer-provided types
// that cannot be represented as JSON.
func MustData(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

// TextFromContent extracts plain text from a string or a list of text blocks.
func TextFromContent(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		return text
	}
	var blocks []ContentBlock
	if err := json.Unmarshal(raw, &blocks); err == nil {
		result := ""
		for _, block := range blocks {
			if block.Type == "text" {
				result += block.Text
			}
		}
		return result
	}
	return ""
}
