package domain

import (
	"encoding/json"
	"errors"
	"testing"
)

func strPtr(s string) *string { return &s }

func TestValidation(t *testing.T) {
	if err := ValidateNewInput(NewInput{
		Harness: HarnessClaude,
		Model:   "opus",
		Effort:  strPtr("high"),
		Prompt:  "hi",
		Label:   strPtr("worker"),
		Cwd:     strPtr("/tmp"),
	}); err != nil {
		t.Fatalf("valid NewInput failed: %v", err)
	}

	badNew := []NewInput{
		{Harness: "bad", Model: "m", Prompt: "p"},
		{Harness: HarnessPi, Model: "", Prompt: "p"},
		{Harness: HarnessPi, Model: "m", Prompt: ""},
		{Harness: HarnessPi, Model: "m", Prompt: "p", Effort: strPtr("")},
		{Harness: HarnessPi, Model: "m", Prompt: "p", Label: strPtr("")},
		{Harness: HarnessPi, Model: "m", Prompt: "p", Label: strPtr("-bad")},
		{Harness: HarnessPi, Model: "m", Prompt: "p", Cwd: strPtr("")},
	}
	for i, in := range badNew {
		err := ValidateNewInput(in)
		var ae *AgentError
		if !errors.As(err, &ae) || ae.Code != ErrInvalidArgument {
			t.Errorf("case %d: err = %v, want ErrInvalidArgument", i, err)
		}
	}

	if err := ValidateSendInput(SendInput{ID: "", Text: "hi"}); err == nil {
		t.Error("empty ID should fail")
	}
	if err := ValidateSendInput(SendInput{ID: "b1", Text: ""}); err == nil {
		t.Error("empty Text should fail")
	}
	if err := ValidateInspectInput(InspectInput{ID: ""}); err == nil {
		t.Error("empty InspectInput.ID should fail")
	}
	if err := ValidateCloseInput(CloseInput{ID: ""}); err == nil {
		t.Error("empty CloseInput.ID should fail")
	}
}

func TestWireOutputJSONShapes(t *testing.T) {
	inspectOut := InspectOutput{
		ID:      "block:1",
		Runtime: RuntimeInfo{Name: "rex", Session: "s1", Window: "w1", Block: "block:1"},
		State:   StateIdle,
		StateAt: nil,
		Hints:   []string{},
	}
	raw, err := json.Marshal(inspectOut)
	if err != nil {
		t.Fatalf("marshal InspectOutput: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if v, ok := m["state_at"]; !ok || v != nil {
		t.Errorf("state_at = (%v, %v), want (nil, true)", v, ok)
	}
	for _, omitted := range []string{"kind", "exit_code", "app", "msg"} {
		if _, exists := m[omitted]; exists {
			t.Errorf("optional field %q should be omitted when nil", omitted)
		}
	}

	waitTimedOut := WaitOutput{
		Status: WaitTimedOut,
		Hints:  []string{},
	}
	raw, err = json.Marshal(waitTimedOut)
	if err != nil {
		t.Fatalf("marshal WaitOutput: %v", err)
	}
	m = nil
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	for _, nullField := range []string{"reason", "state", "state_at", "since"} {
		if v, ok := m[nullField]; !ok || v != nil {
			t.Errorf("field %q = (%v, %v), want (nil, true)", nullField, v, ok)
		}
	}
	for _, omitted := range []string{"kind", "exit_code"} {
		if _, exists := m[omitted]; exists {
			t.Errorf("optional field %q should be omitted on timed_out", omitted)
		}
	}
}
