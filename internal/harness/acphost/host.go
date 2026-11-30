// Package acphost implements a small ACP agent for tests and demos. It is test
// infrastructure, not a product harness.
package acphost

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"time"
)

// Main runs the ACP protocol loop until stdin closes.
func Main() {
	reader := bufio.NewReader(os.Stdin)
	agent := newHost()
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		msg, err := decode(line)
		if err != nil {
			fmt.Fprintln(os.Stderr, "mockacp:", err)
			continue
		}
		switch {
		case msg.Method == "" || !hasID(msg):
			continue
		case msg.Method == "initialize":
			agent.initialize(msg)
		case msg.Method == "session/new":
			agent.newSession(msg)
		case msg.Method == "session/set_config_option":
			agent.setConfigOption(msg)
		case msg.Method == "session/prompt":
			agent.prompt(reader, msg)
		case msg.Method == "session/close":
			writeResult(msg.ID, params(struct{}{}))
			return
		default:
			writeError(msg.ID, -32601, "unknown method "+msg.Method)
		}
	}
}

type host struct {
	sessionID    string
	cwd          string
	system       string
	model        string
	cancelled    bool
	badVersion   bool
	badStop      bool
	noPermission bool
	slow         bool
}

func newHost() *host {
	return &host{
		sessionID:    "ses_mock",
		badVersion:   os.Getenv("OPENTEAM_ACP_BAD_VERSION") == "1",
		badStop:      os.Getenv("OPENTEAM_ACP_BAD_STOP") == "1",
		noPermission: os.Getenv("OPENTEAM_ACP_NO_PERMISSION") == "1",
		slow:         os.Getenv("OPENTEAM_ACP_SLOW") == "1",
	}
}

func (h *host) initialize(msg message) {
	version := protocolVersion
	if h.badVersion {
		version++
	}
	capabilities := agentCapabilities{
		LoadSession: true,
		SessionCapabilities: map[string]json.RawMessage{
			"close":        json.RawMessage("{}"),
			"list":         json.RawMessage("{}"),
			"resume":       json.RawMessage("{}"),
			"delete":       json.RawMessage("{}"),
			"systemPrompt": json.RawMessage("{}"),
		},
	}
	writeResult(msg.ID, params(initResult{
		ProtocolVersion:   version,
		AgentCapabilities: capabilities,
		AgentInfo:         &implementation{Name: "mockacp", Version: "dev"},
	}))
}

func (h *host) newSession(msg message) {
	var sessionParams newSessionParams
	if err := json.Unmarshal(msg.Params, &sessionParams); err != nil {
		writeError(msg.ID, -32602, err.Error())
		return
	}
	h.cwd = sessionParams.CWD
	if sessionParams.SystemPrompt != nil {
		h.system = textFromContent(params(sessionParams.SystemPrompt.Content))
	}
	writeResult(msg.ID, params(newSessionResult{SessionID: h.sessionID}))
}

func (h *host) setConfigOption(msg message) {
	var configParams setConfigOptionParams
	if err := json.Unmarshal(msg.Params, &configParams); err != nil {
		writeError(msg.ID, -32602, err.Error())
		return
	}
	h.model = configParams.Value
	writeResult(msg.ID, params(map[string]any{"configOptions": []any{}}))
}

func (h *host) prompt(reader *bufio.Reader, msg message) {
	var promptParams sessionPromptParams
	if err := json.Unmarshal(msg.Params, &promptParams); err != nil {
		writeError(msg.ID, -32602, err.Error())
		return
	}
	text := ""
	for _, block := range promptParams.Prompt {
		if block.Type != "text" {
			continue
		}
		assistantOnly := false
		if block.Annotations != nil {
			for _, audience := range block.Annotations.Audience {
				if audience == "assistant" {
					assistantOnly = true
				}
			}
		}
		if !assistantOnly {
			text += block.Text
		}
	}
	response := "echo: " + text
	if h.slow {
		time.Sleep(2 * time.Second)
	}

	notify(sessionUpdate{
		SessionUpdate: "tool_call",
		ToolCallID:    "call_1",
		Title:         "mock tool",
		Kind:          "other",
		Status:        "pending",
	})

	if !h.noPermission {
		permissionID := json.RawMessage(`"perm_1"`)
		request := message{
			JSONRPC: "2.0",
			ID:      permissionID,
			Method:  "session/request_permission",
			Params: params(permissionParams{
				Options: []permissionOption{
					{OptionID: "once", Name: "Allow once", Kind: "allow_once"},
					{OptionID: "always", Name: "Allow always", Kind: "allow_always"},
					{OptionID: "reject", Name: "Reject", Kind: "reject_once"},
				},
			}),
		}
		if err := write(os.Stdout, request); err != nil {
			return
		}
		selected := h.awaitPermission(reader, permissionID)
		if selected != "once" && selected != "always" {
			// A cancelled or rejected permission request cannot run the tool.
			response = "denied: " + text
		}
	}
	notify(sessionUpdate{
		SessionUpdate: "agent_message_chunk",
		MessageID:     "msg_1",
		Content:       params(contentBlock{Type: "text", Text: response}),
	})

	notify(sessionUpdate{
		SessionUpdate: "tool_call_update",
		ToolCallID:    "call_1",
		Title:         "mock tool",
		Status:        "completed",
		Content: params([]any{
			map[string]any{"type": "content", "content": contentBlock{Type: "text", Text: "done"}},
		}),
	})

	stopReason := "end_turn"
	if h.badStop || h.cancelled {
		stopReason = "refusal"
	}
	writeResult(msg.ID, params(map[string]any{"stopReason": stopReason}))
}

func (h *host) awaitPermission(reader *bufio.Reader, id json.RawMessage) string {
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return ""
		}
		msg, err := decode(line)
		if err != nil {
			continue
		}
		if msg.Method == "session/cancel" {
			h.cancelled = true
			continue
		}
		if string(msg.ID) != string(id) {
			continue
		}
		if msg.Error != nil {
			return ""
		}
		var result permissionResult
		if err := json.Unmarshal(msg.Result, &result); err != nil {
			return ""
		}
		return result.Outcome.OptionID
	}
}

func notify(item sessionUpdate) {
	notice := sessionNotification{SessionID: "ses_mock", Update: item}
	_ = write(os.Stdout, message{
		JSONRPC: "2.0",
		Method:  "session/update",
		Params:  params(notice),
	})
}

func hasID(msg message) bool {
	return len(msg.ID) > 0 && string(msg.ID) != "null"
}

func writeResult(id json.RawMessage, result json.RawMessage) {
	_ = write(os.Stdout, message{JSONRPC: "2.0", ID: id, Result: result})
}

func writeError(id json.RawMessage, code int, messageText string) {
	_ = write(os.Stdout, message{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &rpcError{Code: code, Message: messageText},
	})
}
