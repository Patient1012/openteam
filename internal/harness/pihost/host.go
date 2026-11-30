// Package pihost implements a small Pi RPC agent for tests and demos. It is
// test infrastructure, not a product harness.
package pihost

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"
)

// Main runs the Pi RPC protocol loop until stdin closes.
func Main() {
	reader := bufio.NewReader(os.Stdin)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimSuffix(strings.TrimSuffix(line, "\n"), "\r")
		if line == "" {
			continue
		}
		record, err := Decode(line)
		if err != nil {
			respond("", "parse", false, err.Error(), nil)
			continue
		}
		switch record.Type {
		case "new_session":
			respond(record.ID, "new_session", true, "", map[string]any{"cancelled": false})
		case "get_state":
			respond(record.ID, "get_state", true, "", map[string]any{
				"sessionId":   "ses_mock",
				"sessionFile": "/tmp/pi-mock-session.jsonl",
				"isStreaming": false,
			})
		case "set_model":
			if os.Getenv("OPENTEAM_PI_BAD_MODEL") == "1" {
				respond(record.ID, "set_model", false, "Model not found: invalid/model", nil)
				continue
			}
			respond(record.ID, "set_model", true, "", map[string]any{
				"id":       record.ModelID,
				"provider": record.Provider,
			})
		case "prompt":
			prompt(record)
		case "abort":
			respond(record.ID, "abort", true, "", nil)
		default:
			respond(record.ID, record.Type, false, "unknown command: "+record.Type, nil)
		}
	}
}

func prompt(record Message) {
	respond(record.ID, "prompt", true, "", nil)
	text := ""
	if len(record.Message) > 0 {
		_ = json.Unmarshal(record.Message, &text)
	}
	// The Lua harness prefixes agent instructions and separates them with a blank
	// line; echo only the user message so tests can assert the task result.
	if index := strings.LastIndex(text, "\n\n"); index >= 0 {
		text = text[index+2:]
	}
	response := "echo: " + text
	stopReason := "stop"
	if os.Getenv("OPENTEAM_PI_BAD_STOP") == "1" {
		stopReason = "error"
	}

	write(map[string]any{"type": "agent_start"})
	write(map[string]any{
		"type":    "message_update",
		"message": assistantMessage(response, stopReason),
		"assistantMessageEvent": map[string]any{
			"type":         "text_delta",
			"contentIndex": 0,
			"delta":        response,
			"partial":      assistantMessage(response, stopReason),
		},
	})
	write(map[string]any{
		"type":       "tool_execution_start",
		"toolCallId": "call_1",
		"toolName":   "mock_tool",
		"args":       map[string]any{"input": text},
	})
	write(map[string]any{
		"type":       "tool_execution_end",
		"toolCallId": "call_1",
		"toolName":   "mock_tool",
		"result":     map[string]any{"content": []any{map[string]any{"type": "text", "text": "done"}}},
		"isError":    false,
	})
	if os.Getenv("OPENTEAM_PI_SLOW") == "1" {
		time.Sleep(2 * time.Second)
	}
	write(map[string]any{
		"type":     "agent_end",
		"messages": []any{assistantMessage(response, stopReason)},
	})
}

func assistantMessage(text, stopReason string) map[string]any {
	return map[string]any{
		"role":       "assistant",
		"content":    []any{map[string]any{"type": "text", "text": text}},
		"provider":   "mock",
		"model":      "mock-1",
		"stopReason": stopReason,
	}
}

func respond(id, command string, success bool, errText string, data any) {
	record := map[string]any{
		"type":    "response",
		"command": command,
		"success": success,
	}
	if id != "" {
		record["id"] = id
	}
	if errText != "" {
		record["error"] = errText
	}
	if data != nil {
		record["data"] = data
	}
	write(record)
}

func write(record map[string]any) {
	data, err := json.Marshal(record)
	if err != nil {
		fmt.Fprintln(os.Stderr, "mockpirpc:", err)
		return
	}
	_, _ = os.Stdout.Write(append(data, '\n'))
}
