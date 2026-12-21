package domain

type ErrorCode string

const (
	ErrInvalidArgument    ErrorCode = "INVALID_ARGUMENT"
	ErrNotFound           ErrorCode = "NOT_FOUND"
	ErrBlocked            ErrorCode = "BLOCKED"
	ErrNotLive            ErrorCode = "NOT_LIVE"
	ErrSendUncertain      ErrorCode = "SEND_UNCERTAIN"
	ErrRuntimeNotDetected ErrorCode = "RUNTIME_NOT_DETECTED"
	ErrRuntimeUnavailable ErrorCode = "RUNTIME_UNAVAILABLE"
	ErrRuntimeError       ErrorCode = "RUNTIME_ERROR"
)

type LaunchedRef struct {
	Session string
	Label   string
}

type AgentError struct {
	Code     ErrorCode
	Message  string
	Steps    []NextStep   // rendered differently by CLI vs MCP
	Launched *LaunchedRef // set only when launch failed after session resolution
}

func (e *AgentError) Error() string {
	return e.Message
}

func NewError(code ErrorCode, message string, steps ...NextStep) *AgentError {
	if steps == nil {
		steps = []NextStep{}
	}
	return &AgentError{
		Code:    code,
		Message: message,
		Steps:   steps,
	}
}
