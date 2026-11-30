package acphost

import (
	"encoding/json"
	"fmt"
	"io"
)

// This file contains the ACP wire shapes needed by the mock agent. It is test
// infrastructure only; product ACP framing lives in the Lua harness extension.

const protocolVersion = 1

type message struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type implementation struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type agentCapabilities struct {
	LoadSession         bool                       `json:"loadSession,omitempty"`
	SessionCapabilities map[string]json.RawMessage `json:"sessionCapabilities,omitempty"`
}

type initResult struct {
	ProtocolVersion   int               `json:"protocolVersion"`
	AgentCapabilities agentCapabilities `json:"agentCapabilities"`
	AgentInfo         *implementation   `json:"agentInfo,omitempty"`
}

type contentBlock struct {
	Type        string       `json:"type"`
	Text        string       `json:"text,omitempty"`
	Annotations *annotations `json:"annotations,omitempty"`
}

type annotations struct {
	Audience []string `json:"audience,omitempty"`
}

type systemPrompt struct {
	Content []contentBlock `json:"content"`
	Mode    string         `json:"mode"`
}

type newSessionParams struct {
	CWD          string        `json:"cwd"`
	SystemPrompt *systemPrompt `json:"systemPrompt,omitempty"`
}

type newSessionResult struct {
	SessionID string `json:"sessionId"`
}

type setConfigOptionParams struct {
	ConfigID string `json:"configId"`
	Value    string `json:"value"`
}

type sessionPromptParams struct {
	SessionID string         `json:"sessionId"`
	Prompt    []contentBlock `json:"prompt"`
}

type sessionUpdate struct {
	SessionUpdate string          `json:"sessionUpdate"`
	MessageID     string          `json:"messageId,omitempty"`
	Content       json.RawMessage `json:"content,omitempty"`
	ToolCallID    string          `json:"toolCallId,omitempty"`
	Title         string          `json:"title,omitempty"`
	Status        string          `json:"status,omitempty"`
	Kind          string          `json:"kind,omitempty"`
}

type sessionNotification struct {
	SessionID string        `json:"sessionId"`
	Update    sessionUpdate `json:"update"`
}

type permissionOption struct {
	OptionID string `json:"optionId"`
	Name     string `json:"name"`
	Kind     string `json:"kind"`
}

type permissionParams struct {
	Options []permissionOption `json:"options"`
}

type permissionOutcome struct {
	Outcome  string `json:"outcome"`
	OptionID string `json:"optionId,omitempty"`
}

type permissionResult struct {
	Outcome permissionOutcome `json:"outcome"`
}

func decode(line string) (message, error) {
	var msg message
	if err := json.Unmarshal([]byte(line), &msg); err != nil {
		return message{}, fmt.Errorf("mockacp: invalid message %q: %w", line, err)
	}
	return msg, nil
}

func params(value any) json.RawMessage {
	data, err := json.Marshal(value)
	if err != nil {
		panic(err)
	}
	return data
}

func textFromContent(raw json.RawMessage) string {
	var block contentBlock
	if err := json.Unmarshal(raw, &block); err == nil && block.Type == "text" {
		return block.Text
	}
	var blocks []contentBlock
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

func write(w io.Writer, msg message) error {
	data, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	_, err = io.WriteString(w, string(data)+"\n")
	return err
}
