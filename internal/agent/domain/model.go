package domain

import (
	"fmt"
	"strings"
)

type Harness string

const (
	HarnessClaude Harness = "claude"
	HarnessCodex  Harness = "codex"
	HarnessPi     Harness = "pi"
	HarnessAgy    Harness = "agy"
)

func ParseHarness(s string) (Harness, error) {
	switch Harness(s) {
	case HarnessClaude, HarnessCodex, HarnessPi, HarnessAgy:
		return Harness(s), nil
	default:
		return "", NewError(ErrInvalidArgument, fmt.Sprintf("invalid harness %q: expected claude, codex, pi, or agy", s))
	}
}

type State string

const (
	StateIdle    State = "idle"
	StateWorking State = "working"
	StateDone    State = "done"
	StateBlocked State = "blocked"
	StateError   State = "error"
	StateExited  State = "exited"
	StateClosed  State = "closed"
)

type BlockedKind string

const (
	BlockedPermission BlockedKind = "permission"
	BlockedQuestion   BlockedKind = "question"
	BlockedAuth       BlockedKind = "auth"
)

func ParseBlockedKind(s string) (BlockedKind, bool) {
	switch BlockedKind(s) {
	case BlockedPermission, BlockedQuestion, BlockedAuth:
		return BlockedKind(s), true
	default:
		return "", false
	}
}

type WaitReason string

const (
	ReasonDone    WaitReason = "done"
	ReasonBlocked WaitReason = "blocked"
	ReasonError   WaitReason = "error"
	ReasonExited  WaitReason = "exited"
	ReasonClosed  WaitReason = "closed"
	ReasonAborted WaitReason = "aborted"
)

type RuntimeInfo struct {
	Name    string `json:"name"` // always "rex"
	Session string `json:"session"`
	Window  string `json:"window"`
	Block   string `json:"block"`
}

const DefaultWaitTimeoutMs int64 = 7_200_000 // 2h

type NewInput struct {
	Harness Harness
	Model   string
	Effort  *string
	Prompt  string
	Label   *string // non-empty, must NOT start with '-'
	Cwd     *string
}

type SendInput struct {
	ID     string
	Text   string
	Submit bool
}

type InspectInput struct {
	ID string
}

type CloseInput struct {
	ID string
}

type WaitInput struct {
	ID      string
	Since   *int64 // parsed epoch µs from lenient Timestamp; nil if omitted
	Timeout int64  // milliseconds (default 7_200_000 = 2h)
}

func ValidateNewInput(in NewInput) error {
	if _, err := ParseHarness(string(in.Harness)); err != nil {
		return err
	}
	if in.Model == "" {
		return NewError(ErrInvalidArgument, "model must be non-empty")
	}
	if in.Effort != nil && *in.Effort == "" {
		return NewError(ErrInvalidArgument, "effort must be non-empty")
	}
	if in.Prompt == "" {
		return NewError(ErrInvalidArgument, "prompt must be non-empty")
	}
	if in.Label != nil {
		if *in.Label == "" {
			return NewError(ErrInvalidArgument, "label must be non-empty")
		}
		if strings.HasPrefix(*in.Label, "-") {
			return NewError(ErrInvalidArgument, "label must not start with '-'")
		}
	}
	if in.Cwd != nil && *in.Cwd == "" {
		return NewError(ErrInvalidArgument, "cwd must be non-empty")
	}
	return nil
}

func ValidateSendInput(in SendInput) error {
	if in.ID == "" {
		return NewError(ErrInvalidArgument, "id must be non-empty")
	}
	if in.Text == "" {
		return NewError(ErrInvalidArgument, "text must be non-empty")
	}
	return nil
}

func ValidateInspectInput(in InspectInput) error {
	if in.ID == "" {
		return NewError(ErrInvalidArgument, "id must be non-empty")
	}
	return nil
}

func ValidateCloseInput(in CloseInput) error {
	if in.ID == "" {
		return NewError(ErrInvalidArgument, "id must be non-empty")
	}
	return nil
}

type NewOutput struct {
	ID      string      `json:"id"`
	Runtime RuntimeInfo `json:"runtime"`
	Since   string      `json:"since"` // CanonicalTimestamp
	Hints   []string    `json:"hints"`
}

type SendOutput struct {
	ID    string   `json:"id"`
	Since string   `json:"since"` // CanonicalTimestamp
	Hints []string `json:"hints"`
}

type InspectOutput struct {
	ID       string       `json:"id"`
	Runtime  RuntimeInfo  `json:"runtime"`
	State    State        `json:"state"`
	StateAt  *string      `json:"state_at"`            // CanonicalTimestamp | null (NEVER omitted)
	Kind     *BlockedKind `json:"kind,omitempty"`      // omitted unless blocked + valid kind
	ExitCode *int         `json:"exit_code,omitempty"` // omitted unless exited + int exit_code
	App      *string      `json:"app,omitempty"`
	Msg      *string      `json:"msg,omitempty"`
	Hints    []string     `json:"hints"`
}

type CloseOutput struct {
	ID    string   `json:"id"`
	Hints []string `json:"hints"` // always []
}

type WaitStatus string

const (
	WaitWoke     WaitStatus = "woke"
	WaitTimedOut WaitStatus = "timed_out"
)

type WaitOutput struct {
	Status   WaitStatus   `json:"status"`
	Reason   *WaitReason  `json:"reason"`              // non-nil on woke; null on timed_out
	State    *State       `json:"state"`               // non-nil on woke; State|null on timed_out
	StateAt  *string      `json:"state_at"`            // CanonicalTimestamp | null
	Kind     *BlockedKind `json:"kind,omitempty"`      // omitted on timed_out or absent
	ExitCode *int         `json:"exit_code,omitempty"` // omitted on timed_out or absent
	Since    *string      `json:"since"`               // CanonicalTimestamp (or null on timed_out w/o --since)
	Hints    []string     `json:"hints"`
}
