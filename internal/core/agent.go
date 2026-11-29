package core

import (
	"errors"
	"strings"
	"time"
)

// AgentState is the lifecycle state of an agent instance.
type AgentState string

const (
	AgentCreated AgentState = "created"
	AgentRunning AgentState = "running"
	AgentStopped AgentState = "stopped"
	AgentFailed  AgentState = "failed"
)

// Valid reports whether s is a known agent state.
func (s AgentState) Valid() bool {
	switch s {
	case AgentCreated, AgentRunning, AgentStopped, AgentFailed:
		return true
	default:
		return false
	}
}

// AgentDefinition describes a reusable agent. An instance is a run of one
// definition; the definition itself never changes while an instance is active.
type AgentDefinition struct {
	ID           ID                `json:"id"`
	Name         string            `json:"name"`
	Harness      string            `json:"harness"`
	Instructions string            `json:"instructions"`
	Capabilities []string          `json:"capabilities,omitempty"`
	Config       map[string]string `json:"config,omitempty"`
	CreatedAt    time.Time         `json:"created_at"`
}

// Validate checks the fields required to start an agent.
func (d AgentDefinition) Validate() error {
	if strings.TrimSpace(d.Name) == "" {
		return errors.New("agent definition: name is required")
	}
	if strings.TrimSpace(d.Harness) == "" {
		return errors.New("agent definition: harness is required")
	}
	return nil
}

// AgentInstance is one execution of an AgentDefinition.
type AgentInstance struct {
	ID           ID         `json:"id"`
	DefinitionID ID         `json:"definition_id"`
	Harness      string     `json:"harness"`
	State        AgentState `json:"state"`
	SessionID    ID         `json:"session_id,omitempty"`
	StartedAt    *time.Time `json:"started_at,omitempty"`
	StoppedAt    *time.Time `json:"stopped_at,omitempty"`
	Error        string     `json:"error,omitempty"`
}

// NewAgentInstance creates an instance in the created state.
func NewAgentInstance(def AgentDefinition, sessionID ID) *AgentInstance {
	return &AgentInstance{
		ID:           NewID("agent"),
		DefinitionID: def.ID,
		Harness:      def.Harness,
		State:        AgentCreated,
		SessionID:    sessionID,
	}
}

// Session is a conversation or execution context owned by a harness.
type Session struct {
	ID          ID        `json:"id"`
	InstanceID  ID        `json:"instance_id"`
	Harness     string    `json:"harness"`
	ExternalRef string    `json:"external_ref,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

// NewSession creates a session for an instance.
func NewSession(instanceID ID, harnessName string) *Session {
	return &Session{
		ID:         NewID("session"),
		InstanceID: instanceID,
		Harness:    harnessName,
		CreatedAt:  time.Now().UTC(),
	}
}
