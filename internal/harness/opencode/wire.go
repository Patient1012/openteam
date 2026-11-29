// Package opencode implements an ACP v1 client for the OpenCode harness. All
// JSON-RPC framing and ACP-to-internal translation stays inside this adapter.
package opencode

import (
	"encoding/json"
	"fmt"
	"io"
)

// ProtocolVersion is the ACP major version this adapter implements.
const ProtocolVersion = 1

// Message is one newline-delimited JSON-RPC message. ID is kept raw so an
// agent request can be answered with the exact same string or number ID.
type Message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *RPCError       `json:"error,omitempty"`
}

// RPCError is the error object of a JSON-RPC response.
type RPCError struct {
	Code    int             `json:"code"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (e *RPCError) Error() string {
	if e == nil {
		return "opencode: empty JSON-RPC error"
	}
	return fmt.Sprintf("opencode: ACP error %d: %s", e.Code, e.Message)
}

// Implementation identifies a client or agent during initialization.
type Implementation struct {
	Name    string `json:"name"`
	Title   string `json:"title,omitempty"`
	Version string `json:"version"`
}

// InitParams are the parameters of the initialize request. The client advertises
// no optional capabilities because the headless core has no UI, filesystem, or
// terminal to expose to an agent.
type InitParams struct {
	ProtocolVersion    int             `json:"protocolVersion"`
	ClientCapabilities json.RawMessage `json:"clientCapabilities"`
	ClientInfo         Implementation  `json:"clientInfo"`
}

// InitResult is the agent's response to initialize.
type InitResult struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities AgentCapabilities `json:"agentCapabilities"`
	AgentInfo         *Implementation   `json:"agentInfo,omitempty"`
	AuthMethods       []json.RawMessage `json:"authMethods,omitempty"`
}

// AgentCapabilities are the optional agent features reported at initialize.
// Session capabilities are kept raw so presence can be detected exactly.
type AgentCapabilities struct {
	LoadSession         bool                       `json:"loadSession,omitempty"`
	PromptCapabilities  map[string]bool            `json:"promptCapabilities,omitempty"`
	SessionCapabilities map[string]json.RawMessage `json:"sessionCapabilities,omitempty"`
}

// HasSessionCapability reports whether an optional session method was advertised.
func (c AgentCapabilities) HasSessionCapability(name string) bool {
	raw, ok := c.SessionCapabilities[name]
	return ok && len(raw) > 0 && string(raw) != "null"
}

// ContentAnnotations marks text as model-only context instead of user input.
type ContentAnnotations struct {
	Audience []string `json:"audience,omitempty"`
}

// ContentBlock is the ACP text content used by prompts and system prompts.
type ContentBlock struct {
	Type        string              `json:"type"`
	Text        string              `json:"text,omitempty"`
	Annotations *ContentAnnotations `json:"annotations,omitempty"`
}

// SystemPrompt is sent only when the agent advertises sessionCapabilities.systemPrompt.
type SystemPrompt struct {
	Content []ContentBlock `json:"content"`
	Mode    string         `json:"mode"`
}

// NewSessionParams are the parameters of session/new.
type NewSessionParams struct {
	CWD          string            `json:"cwd"`
	MCPServers   []json.RawMessage `json:"mcpServers"`
	SystemPrompt *SystemPrompt     `json:"systemPrompt,omitempty"`
}

// NewSessionResult is the result of session/new.
type NewSessionResult struct {
	SessionID string `json:"sessionId"`
}

// PromptParams are the parameters of session/prompt.
type PromptParams struct {
	SessionID string         `json:"sessionId"`
	Prompt    []ContentBlock `json:"prompt"`
}

// PromptResult is the result of session/prompt.
type PromptResult struct {
	StopReason string `json:"stopReason"`
}

// SetConfigOptionParams selects a model or mode on a new session.
type SetConfigOptionParams struct {
	SessionID string `json:"sessionId"`
	ConfigID  string `json:"configId"`
	Value     string `json:"value"`
}

// CancelParams are the parameters of the session/cancel notification.
type CancelParams struct {
	SessionID string `json:"sessionId"`
}

// CloseParams are the parameters of session/close.
type CloseParams struct {
	SessionID string `json:"sessionId"`
}

// PermissionOption is one choice offered by session/request_permission.
type PermissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

// PermissionParams are the parameters of session/request_permission.
type PermissionParams struct {
	SessionID string             `json:"sessionId"`
	Options   []PermissionOption `json:"options"`
	ToolCall  json.RawMessage    `json:"toolCall"`
}

// PermissionOutcome is the client's answer to session/request_permission.
type PermissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

// PermissionResult is the result of session/request_permission.
type PermissionResult struct {
	Outcome PermissionOutcome `json:"outcome"`
}

// SessionNotification is a session/update notification from the agent.
type SessionNotification struct {
	SessionID string        `json:"sessionId"`
	Update    SessionUpdate `json:"update"`
}

// SessionUpdate contains the fields used by this adapter. Other variants are
// intentionally ignored: they are observations, not protocol-critical data.
type SessionUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	MessageID     string          `json:"messageId,omitempty"`
	Content       json.RawMessage `json:"content,omitempty"`
	ToolCallID    string          `json:"toolCallId,omitempty"`
	Title         string          `json:"title,omitempty"`
	Status        string          `json:"status,omitempty"`
	Kind          string          `json:"kind,omitempty"`
}

// Write writes one JSON-RPC message followed by a newline.
func Write(w io.Writer, msg Message) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return fmt.Errorf("opencode: marshal message: %w", err)
	}
	if _, err := io.WriteString(w, string(data)+"\n"); err != nil {
		return fmt.Errorf("opencode: write message: %w", err)
	}
	return nil
}

// Decode parses one line of ACP JSON-RPC.
func Decode(line string) (Message, error) {
	var msg Message
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		return Message{}, fmt.Errorf("opencode: invalid message %q: %w", line, err)
	}
	return msg, nil
}

// MustParams marshals parameters, panicking only for programmer-provided types
// that cannot be represented as JSON.
func MustParams(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

// TextFromContent extracts plain text from either one content block or a list
// of content blocks. Unknown shapes contribute no text.
func TextFromContent(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var block ContentBlock
	if err := json.Unmarshal(raw, &block); err == nil && block.Type == "text" {
		return block.Text
	}
	var blocks []ContentBlock
	if err := json.Unmarshal(raw, &blocks); err == nil {
		text := ""
		for _, item := range blocks {
			if item.Type == "text" {
				text += item.Text
			}
		}
		return text
	}
	return ""
}
