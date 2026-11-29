// Package acphost implements a small ACP agent for tests and demos. It is test
// infrastructure, not a product harness.
package acphost

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"

	"github.com/Patient1012/openteam/internal/harness/opencode"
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
		msg, err := opencode.Decode(line)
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
			writeResult(msg.ID, json.RawMessage("{}"))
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
}

func newHost() *host {
	return &host{
		sessionID:    "ses_mock",
		badVersion:   os.Getenv("OPENTEAM_ACP_BAD_VERSION") == "1",
		badStop:      os.Getenv("OPENTEAM_ACP_BAD_STOP") == "1",
		noPermission: os.Getenv("OPENTEAM_ACP_NO_PERMISSION") == "1",
	}
}

func (h *host) initialize(msg opencode.Message) {
	version := opencode.ProtocolVersion
	if h.badVersion {
		version++
	}
	capabilities := opencode.AgentCapabilities{
		LoadSession: true,
		SessionCapabilities: map[string]json.RawMessage{
			"close":        json.RawMessage("{}"),
			"list":         json.RawMessage("{}"),
			"resume":       json.RawMessage("{}"),
			"delete":       json.RawMessage("{}"),
			"systemPrompt": json.RawMessage("{}"),
		},
	}
	writeResult(msg.ID, opencode.MustParams(opencode.InitResult{
		ProtocolVersion:   version,
		AgentCapabilities: capabilities,
		AgentInfo:         &opencode.Implementation{Name: "mockacp", Version: "dev"},
	}))
}

func (h *host) newSession(msg opencode.Message) {
	var params opencode.NewSessionParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		writeError(msg.ID, -32602, err.Error())
		return
	}
	h.cwd = params.CWD
	if params.SystemPrompt != nil {
		h.system = opencode.TextFromContent(opencode.MustParams(params.SystemPrompt.Content))
	}
	writeResult(msg.ID, opencode.MustParams(opencode.NewSessionResult{SessionID: h.sessionID}))
}

func (h *host) setConfigOption(msg opencode.Message) {
	var params opencode.SetConfigOptionParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		writeError(msg.ID, -32602, err.Error())
		return
	}
	h.model = params.Value
	writeResult(msg.ID, opencode.MustParams(struct {
		ConfigOptions []json.RawMessage `json:"configOptions"`
	}{ConfigOptions: []json.RawMessage{}}))
}

func (h *host) prompt(reader *bufio.Reader, msg opencode.Message) {
	var params opencode.PromptParams
	if err := json.Unmarshal(msg.Params, &params); err != nil {
		writeError(msg.ID, -32602, err.Error())
		return
	}
	text := ""
	for _, block := range params.Prompt {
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

	notify(opencode.SessionUpdate{
		SessionUpdate: "tool_call",
		ToolCallID:    "call_1",
		Title:         "mock tool",
		Kind:          "other",
		Status:        "pending",
	})

	if !h.noPermission {
		permissionID := json.RawMessage(`"perm_1"`)
		request := opencode.Message{
			JSONRPC: "2.0",
			ID:      permissionID,
			Method:  "session/request_permission",
			Params: opencode.MustParams(opencode.PermissionParams{
				SessionID: h.sessionID,
				Options: []opencode.PermissionOption{
					{OptionID: "once", Name: "Allow once", Kind: "allow_once"},
					{OptionID: "always", Name: "Allow always", Kind: "allow_always"},
					{OptionID: "reject", Name: "Reject", Kind: "reject_once"},
				},
				ToolCall: opencode.MustParams(map[string]any{"toolCallId": "call_1", "title": "mock tool"}),
			}),
		}
		if err := opencode.Write(os.Stdout, request); err != nil {
			return
		}
		selected := h.awaitPermission(reader, permissionID)
		if selected == "reject" {
			response = "denied: " + text
		}
	}
	notify(opencode.SessionUpdate{
		SessionUpdate: "agent_message_chunk",
		MessageID:     "msg_1",
		Content:       opencode.MustParams(opencode.ContentBlock{Type: "text", Text: response}),
	})

	notify(opencode.SessionUpdate{
		SessionUpdate: "tool_call_update",
		ToolCallID:    "call_1",
		Title:         "mock tool",
		Status:        "completed",
		Content: opencode.MustParams([]any{
			map[string]any{"type": "content", "content": opencode.ContentBlock{Type: "text", Text: "done"}},
		}),
	})

	stopReason := "end_turn"
	if h.badStop || h.cancelled {
		stopReason = "refusal"
	}
	writeResult(msg.ID, opencode.MustParams(opencode.PromptResult{StopReason: stopReason}))
}

func (h *host) awaitPermission(reader *bufio.Reader, id json.RawMessage) string {
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return ""
		}
		msg, err := opencode.Decode(line)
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
		var result opencode.PermissionResult
		if err := json.Unmarshal(msg.Result, &result); err != nil {
			return ""
		}
		return result.Outcome.OptionID
	}
}

func notify(item opencode.SessionUpdate) {
	notice := opencode.SessionNotification{
		SessionID: "ses_mock",
		Update:    item,
	}
	_ = opencode.Write(os.Stdout, opencode.Message{
		JSONRPC: "2.0",
		Method:  "session/update",
		Params:  opencode.MustParams(notice),
	})
}

func hasID(msg opencode.Message) bool {
	return len(msg.ID) > 0 && string(msg.ID) != "null"
}

func writeResult(id json.RawMessage, result json.RawMessage) {
	_ = opencode.Write(os.Stdout, opencode.Message{JSONRPC: "2.0", ID: id, Result: result})
}

func writeError(id json.RawMessage, code int, message string) {
	_ = opencode.Write(os.Stdout, opencode.Message{
		JSONRPC: "2.0",
		ID:      id,
		Error:   &opencode.RPCError{Code: code, Message: message},
	})
}
