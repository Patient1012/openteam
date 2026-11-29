package opencode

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
		{"block", `{"type":"text","text":"hello"}`, "hello"},
		{"list", `[{"type":"text","text":"a"},{"type":"text","text":"b"}]`, "ab"},
		{"other type", `{"type":"image","data":"x"}`, ""},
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

func TestPermissionOutcomeSelection(t *testing.T) {
	params := PermissionParams{Options: []PermissionOption{
		{OptionID: "once", Kind: "allow_once"},
		{OptionID: "always", Kind: "allow_always"},
		{OptionID: "reject", Kind: "reject_once"},
	}}
	cases := []struct {
		policy string
		want   string
	}{
		{"allow_once", "once"},
		{"allow_always", "always"},
		{"deny", "reject"},
		{"cancelled", ""},
	}
	for _, tc := range cases {
		a := &Adapter{permission: tc.policy}
		outcome := a.permissionOutcome(params)
		if tc.want == "" {
			if outcome.Outcome != "cancelled" {
				t.Fatalf("policy %q: got %+v, want cancelled", tc.policy, outcome)
			}
			continue
		}
		if outcome.Outcome != "selected" || outcome.OptionID != tc.want {
			t.Fatalf("policy %q: got %+v, want selected %q", tc.policy, outcome, tc.want)
		}
	}
}

func TestHasSessionCapability(t *testing.T) {
	caps := AgentCapabilities{SessionCapabilities: map[string]json.RawMessage{
		"close": json.RawMessage(`{}`),
		"list":  json.RawMessage(`null`),
	}}
	if !caps.HasSessionCapability("close") {
		t.Fatal("close capability should be present")
	}
	if caps.HasSessionCapability("list") {
		t.Fatal("null capability should be absent")
	}
	if caps.HasSessionCapability("delete") {
		t.Fatal("missing capability should be absent")
	}
}
