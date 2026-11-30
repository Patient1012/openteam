package main

import (
	"strings"
	"testing"
)

func TestCommandDispatch(t *testing.T) {
	if err := run([]string{"help"}); err != nil {
		t.Fatalf("help: %v", err)
	}
	if err := run(nil); err == nil {
		t.Fatal("expected an error for a missing command")
	}
	if err := run([]string{"bogus"}); err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Fatalf("unknown command: %v", err)
	}
	if err := run([]string{"run"}); err == nil || !strings.Contains(err.Error(), "-agent and -message") {
		t.Fatalf("run flags: %v", err)
	}
}
