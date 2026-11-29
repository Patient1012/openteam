package message_test

import (
	"testing"

	"github.com/Patient1012/openteam/internal/message"
)

func TestNew(t *testing.T) {
	msg, err := message.New(message.RoleUser, "hello")
	if err != nil {
		t.Fatalf("new message: %v", err)
	}
	if msg.ID.Empty() || msg.Text != "hello" || msg.Role != message.RoleUser || msg.CreatedAt.IsZero() {
		t.Fatalf("unexpected message: %+v", msg)
	}
}

func TestNewRejectsInvalidInput(t *testing.T) {
	if _, err := message.New(message.Role("bogus"), "hello"); err == nil {
		t.Fatal("invalid role should fail")
	}
	if _, err := message.New(message.RoleUser, "  "); err == nil {
		t.Fatal("empty text should fail")
	}
}
