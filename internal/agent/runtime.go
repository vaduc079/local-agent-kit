package agent

import (
	"context"

	"github.com/vaduc079/local-agent-kit/internal/agent/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

type LaunchSpec struct {
	CallerID string // REX_BLOCK value
	Cwd      string
	Label    string
	Argv     []string
}

type ReadResult struct {
	Gone     bool
	Location domain.RuntimeInfo // populated when !Gone
	Snapshot shared.RexSnapshot // populated when !Gone
}

// WatchStream yields observations until closed or canceled.
// Always call Close() when done to reap the underlying subprocess.
type WatchStream interface {
	Next(ctx context.Context) (shared.Observation, bool, error) // (obs, ok, err); ok=false && err=nil => clean EOF
	Close() error
}

// Runtime is the terminal-multiplexer port (implemented by internal/integrations/rex).
// Every method maps Rex failures to *domain.AgentError.
type Runtime interface {
	Launch(ctx context.Context, spec LaunchSpec) (domain.RuntimeInfo, error)
	Read(ctx context.Context, id string) (ReadResult, error)
	TypeText(ctx context.Context, id, text string) error
	SubmitText(ctx context.Context, id, text string) error
	Close(ctx context.Context, id string) (gone bool, err error)
	Watch(ctx context.Context, id string) (WatchStream, error)
}

// DetectRuntime checks REX_BLOCK via getenv.
// Returns callerID or *domain.AgentError{Code: ErrRuntimeNotDetected}.
func DetectRuntime(getenv func(string) string) (string, error) {
	if getenv == nil {
		return "", domain.NewError(domain.ErrRuntimeNotDetected, "No runtime detected: REX_BLOCK is empty or unset.")
	}
	callerID := getenv("REX_BLOCK")
	if callerID == "" {
		return "", domain.NewError(domain.ErrRuntimeNotDetected, "No runtime detected: REX_BLOCK is empty or unset.")
	}
	return callerID, nil
}
