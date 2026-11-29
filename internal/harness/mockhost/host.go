// Package mockhost implements the linejson protocol for a mock agent process.
// It is shared by cmd/mockharness and by process-level tests.
package mockhost

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/Patient1012/openteam/internal/harness/linejson"
)

// Main runs the protocol loop until stdin closes or a stop request arrives.
func Main() {
	reader := bufio.NewReader(os.Stdin)
	var start linejson.StartParams
	sessionRef := ""
	for {
		frame, err := linejson.Read(reader)
		if err != nil {
			if err != io.EOF {
				fmt.Fprintln(os.Stderr, "mockharness:", err)
			}
			return
		}
		if frame.Type != linejson.TypeRequest {
			continue
		}
		switch frame.Method {
		case "start":
			if err := json.Unmarshal(frame.Params, &start); err != nil {
				writeError(frame.ID, err)
				continue
			}
			sessionRef = "mock-session-" + string(start.SessionID)
			emit("agent.started", start, linejson.MustPayload(struct{}{}))
			writeResult(frame.ID, linejson.MustPayload(linejson.StartResult{SessionRef: sessionRef}))
		case "send":
			if sessionRef == "" {
				writeError(frame.ID, fmt.Errorf("harness is not started"))
				continue
			}
			var params linejson.SendParams
			if err := json.Unmarshal(frame.Params, &params); err != nil {
				writeError(frame.ID, err)
				continue
			}
			emit("message.started", start, linejson.MustPayload(params))
			params.Text = "echo: " + params.Text
			emit("message.completed", start, linejson.MustPayload(params))
			writeResult(frame.ID, linejson.MustPayload(struct{}{}))
		case "stop":
			emit("agent.stopped", start, linejson.MustPayload(struct{}{}))
			writeResult(frame.ID, linejson.MustPayload(struct{}{}))
			return
		default:
			writeError(frame.ID, fmt.Errorf("unknown method %q", frame.Method))
		}
	}
}

func emit(name string, start linejson.StartParams, payload json.RawMessage) {
	f := linejson.Frame{
		Type:      linejson.TypeEvent,
		Name:      name,
		AgentID:   start.AgentID,
		SessionID: start.SessionID,
		TaskID:    start.TaskID,
		Payload:   payload,
	}
	if err := linejson.Write(os.Stdout, f); err != nil {
		fmt.Fprintln(os.Stderr, "mockharness:", err)
	}
}

func writeResult(id string, result json.RawMessage) {
	_ = linejson.Write(os.Stdout, linejson.Frame{Type: linejson.TypeResponse, ID: id, Result: result})
}

func writeError(id string, err error) {
	_ = linejson.Write(os.Stdout, linejson.Frame{
		Type:  linejson.TypeError,
		ID:    id,
		Error: &linejson.RPCError{Message: err.Error()},
	})
}
