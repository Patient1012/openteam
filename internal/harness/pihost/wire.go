package pihost

import (
	"encoding/json"
	"fmt"
	"io"
)

// Message is one Pi RPC record. A response uses Type "response" and an ID;
// events use a descriptive type and no ID. The shipped Lua extension and this
// mock host share these wire shapes; no product adapter depends on them.
type Message struct {
	ID      string          `json:"id,omitempty"`
	Type    string          `json:"type"`
	Command string          `json:"command,omitempty"`
	Success *bool           `json:"success,omitempty"`
	Error   string          `json:"error,omitempty"`
	Data    json.RawMessage `json:"data,omitempty"`

	Message  json.RawMessage `json:"message,omitempty"`
	ModelID  string          `json:"modelId,omitempty"`
	Provider string          `json:"provider,omitempty"`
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
