package shared

// ErrorPayload is the uniform wire error JSON emitted on CLI stderr and MCP CallToolResult.
type ErrorPayload struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	Hints   []string `json:"hints"` // NEVER nil on wire; always [] when empty
}

func NewErrorPayload(code, message string, hints []string) ErrorPayload {
	if hints == nil {
		hints = []string{}
	}
	return ErrorPayload{
		Code:    code,
		Message: message,
		Hints:   hints,
	}
}

// ExitCode maps any lak error code (agent or mr) to its CLI process exit code:
// INVALID_ARGUMENT -> 2
// RUNTIME_UNAVAILABLE, FORGE_UNAVAILABLE -> 4
// All other error codes -> 1
func ExitCode(code string) int {
	switch code {
	case "INVALID_ARGUMENT":
		return 2
	case "RUNTIME_UNAVAILABLE", "FORGE_UNAVAILABLE":
		return 4
	default:
		return 1
	}
}
