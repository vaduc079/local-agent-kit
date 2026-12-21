package shared

import (
	"encoding/json"
	"testing"
)

func TestErrorPayloadAndExitCode(t *testing.T) {
	p := NewErrorPayload("NOT_FOUND", "missing", nil)
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if string(raw) != `{"code":"NOT_FOUND","message":"missing","hints":[]}` {
		t.Errorf("got %s", raw)
	}

	codes := map[string]int{
		"INVALID_ARGUMENT":     2,
		"NOT_FOUND":            1,
		"BLOCKED":              1,
		"NOT_LIVE":             1,
		"SEND_UNCERTAIN":       1,
		"RUNTIME_NOT_DETECTED": 1,
		"RUNTIME_UNAVAILABLE":  4,
		"RUNTIME_ERROR":        1,
		"FORGE_UNAVAILABLE":    4,
		"FORGE_ERROR":          1,
	}
	for code, want := range codes {
		if got := ExitCode(code); got != want {
			t.Errorf("ExitCode(%q) = %d, want %d", code, got, want)
		}
	}
}
