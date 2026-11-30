// Package message defines the harness-neutral message format used by the core.
package message

import (
	"errors"
	"strings"
	"time"

	"github.com/Patient1012/openteam/internal/core"
)

// Role identifies the origin of a message.
type Role string

const (
	RoleSystem Role = "system"
	RoleUser   Role = "user"
	RoleAgent  Role = "agent"
	RoleTool   Role = "tool"
	RoleError  Role = "error"
)

// Valid reports whether r is a known role.
func (r Role) Valid() bool {
	switch r {
	case RoleSystem, RoleUser, RoleAgent, RoleTool, RoleError:
		return true
	default:
		return false
	}
}

// Message is a single unit of communication between a client and an agent.
type Message struct {
	ID        core.ID   `json:"id"`
	Role      Role      `json:"role"`
	Text      string    `json:"text"`
	CreatedAt time.Time `json:"created_at"`
}

// New creates a message with a fresh ID and timestamp.
func New(role Role, text string) (Message, error) {
	if !role.Valid() {
		return Message{}, errors.New("message: invalid role")
	}
	if strings.TrimSpace(text) == "" {
		return Message{}, errors.New("message: text is required")
	}
	return Message{
		ID:        core.NewID("message"),
		Role:      role,
		Text:      text,
		CreatedAt: time.Now().UTC(),
	}, nil
}
