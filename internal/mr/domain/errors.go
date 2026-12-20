package domain

// ErrorCode identifies a merge-request domain or forge failure.
type ErrorCode string

const (
	ErrInvalidArgument  ErrorCode = "INVALID_ARGUMENT"
	ErrNotFound         ErrorCode = "NOT_FOUND"
	ErrForgeUnavailable ErrorCode = "FORGE_UNAVAILABLE"
	ErrForgeError       ErrorCode = "FORGE_ERROR"
)

// MrError is the typed error returned across the merge-request domain, service, and forge layers.
type MrError struct {
	Code    ErrorCode
	Message string
}

func (e *MrError) Error() string {
	return e.Message
}

func NewError(code ErrorCode, message string) *MrError {
	return &MrError{Code: code, Message: message}
}
