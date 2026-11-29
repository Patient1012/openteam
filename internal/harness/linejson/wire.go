// Package linejson implements a newline-delimited JSON harness protocol. All
// framing and native-to-internal translation stays inside this adapter.
package linejson

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"

	"github.com/Patient1012/openteam/internal/core"
)

const (
	TypeRequest  = "request"
	TypeResponse = "response"
	TypeError    = "error"
	TypeEvent    = "event"
)

// Frame is one line on the wire. Unused fields are omitted.
type Frame struct {
	Type      string          `json:"type"`
	ID        string          `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	Name      string          `json:"name,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *RPCError       `json:"error,omitempty"`
	AgentID   core.ID         `json:"agent_id,omitempty"`
	SessionID core.ID         `json:"session_id,omitempty"`
	TaskID    core.ID         `json:"task_id,omitempty"`
	Payload   json.RawMessage `json:"payload,omitempty"`
}

// RPCError is the error object in an error frame.
type RPCError struct {
	Message string `json:"message"`
}

// StartParams are the parameters of the "start" method.
type StartParams struct {
	AgentID      core.ID           `json:"agent_id,omitempty"`
	SessionID    core.ID           `json:"session_id,omitempty"`
	TaskID       core.ID           `json:"task_id,omitempty"`
	Instructions string            `json:"instructions,omitempty"`
	Config       map[string]string `json:"config,omitempty"`
}

// SendParams are the parameters of the "send" method.
type SendParams struct {
	MessageID core.ID `json:"message_id,omitempty"`
	Text      string  `json:"text"`
	Role      string  `json:"role,omitempty"`
}

// StartResult is the result of the "start" method.
type StartResult struct {
	SessionRef string `json:"session_ref"`
}

// Write writes one frame followed by a newline.
func Write(w io.Writer, f Frame) error {
	data, err := json.Marshal(f)
	if err != nil {
		return fmt.Errorf("linejson: marshal frame: %w", err)
	}
	if _, err := io.WriteString(w, string(data)+"\n"); err != nil {
		return fmt.Errorf("linejson: write frame: %w", err)
	}
	return nil
}

// Read reads one frame from r. io.EOF is returned when the stream ends cleanly.
func Read(r *bufio.Reader) (Frame, error) {
	line, err := r.ReadString('\n')
	if err != nil {
		if err == io.EOF && line == "" {
			return Frame{}, io.EOF
		}
		return Frame{}, err
	}
	var f Frame
	if err := json.Unmarshal([]byte(line), &f); err != nil {
		return Frame{}, fmt.Errorf("linejson: invalid frame %q: %w", line, err)
	}
	return f, nil
}

// MustPayload marshals a payload, panicking only for programmer-provided types
// that cannot be represented as JSON.
func MustPayload(v any) json.RawMessage {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}
