package pi

import (
	"encoding/json"
	"testing"
)

func TestTextFromContent(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{"string", `"hello"`, "hello"},
		{"blocks", `[{"type":"text","text":"a"},{"type":"thinking","thinking":"x"},{"type":"text","text":"b"}]`, "ab"},
		{"empty", ``, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := TextFromContent(json.RawMessage(tc.raw)); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestDecodeCommandAndResponse(t *testing.T) {
	command, err := Decode(`{"id":"1","type":"prompt","message":"hello"}`)
	if err != nil {
		t.Fatalf("decode command: %v", err)
	}
	if command.ID != "1" || command.Type != "prompt" {
		t.Fatalf("unexpected command: %+v", command)
	}
	var text string
	if err := json.Unmarshal(command.Message, &text); err != nil || text != "hello" {
		t.Fatalf("unexpected message %q err=%v", text, err)
	}

	response, err := Decode(`{"id":"1","type":"response","command":"prompt","success":false,"error":"busy"}`)
	if err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if response.Success == nil || *response.Success || response.Error != "busy" {
		t.Fatalf("unexpected response: %+v", response)
	}
}
