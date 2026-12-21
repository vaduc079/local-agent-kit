package rex

import (
	"context"
	"errors"
	"fmt"

	"github.com/vaduc079/local-agent-kit/internal/agent"
	"github.com/vaduc079/local-agent-kit/internal/agent/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

var _ agent.Runtime = (*Runtime)(nil)

// Runtime adapts Client to the agent.Runtime port, mapping Rex failures to domain.AgentError.
type Runtime struct {
	client *Client
}

// NewRuntime creates an agent.Runtime backed by a Rex Client.
func NewRuntime(client *Client) *Runtime {
	return &Runtime{client: client}
}

// Launch starts an agent in the caller's session in one Rex spawn.
// Failures before launch.lua flushes its "resolved" phase map normally (exit 3 -> NOT_FOUND,
// exit 4 -> RUNTIME_UNAVAILABLE). Any failure after "resolved" collapses to RUNTIME_ERROR with
// Launched set, because rex.session.new_window may have started the agent.
func (r *Runtime) Launch(ctx context.Context, spec agent.LaunchSpec) (domain.RuntimeInfo, error) {
	out, err := r.client.Launch(ctx, LaunchInput{
		CallerID: spec.CallerID,
		Cwd:      spec.Cwd,
		Label:    spec.Label,
		Argv:     spec.Argv,
	})
	if err != nil {
		return domain.RuntimeInfo{}, mapLaunchError(err, spec)
	}
	return domain.RuntimeInfo{
		Name:    "rex",
		Session: out.SessionID,
		Window:  out.WindowID,
		Block:   out.BlockID,
	}, nil
}

// Read fetches a block's location and snapshot in one Rex spawn.
// Rex exit 3 or a {"gone":true} payload maps to ReadResult{Gone: true}.
func (r *Runtime) Read(ctx context.Context, id string) (agent.ReadResult, error) {
	out, err := r.client.ReadState(ctx, id)
	if err != nil {
		var re *RexError
		if errors.As(err, &re) && re.Kind == KindNotFound {
			return agent.ReadResult{Gone: true}, nil
		}
		return agent.ReadResult{}, toAgentError(err)
	}
	if out.Gone {
		return agent.ReadResult{Gone: true}, nil
	}
	return agent.ReadResult{
		Location: domain.RuntimeInfo{
			Name:    "rex",
			Session: out.SessionID,
			Window:  out.WindowID,
			Block:   id,
		},
		Snapshot: out.Snapshot,
	}, nil
}

// TypeText sends text directly to block id (bracketed paste on LF, no Enter).
func (r *Runtime) TypeText(ctx context.Context, id, text string) error {
	if err := r.client.SendText(ctx, id, text); err != nil {
		var re *RexError
		if errors.As(err, &re) && re.Kind == KindNotFound {
			return domain.NewError(
				domain.ErrNotFound,
				fmt.Sprintf("No agent %s: its block is closed or the id is wrong.", id),
			)
		}
		return toAgentError(err)
	}
	return nil
}

// SubmitText pastes text and presses Enter as one input.
func (r *Runtime) SubmitText(ctx context.Context, id, text string) error {
	if err := r.client.SubmitText(ctx, id, text); err != nil {
		return toAgentError(err)
	}
	return nil
}

// Close closes block id. Rex exit 3 returns gone=true without error.
func (r *Runtime) Close(ctx context.Context, id string) (bool, error) {
	err := r.client.BlockClose(ctx, id)
	if err == nil {
		return false, nil
	}
	var re *RexError
	if errors.As(err, &re) && re.Kind == KindNotFound {
		return true, nil
	}
	return false, toAgentError(err)
}

// Watch streams observations for block id in one Rex spawn.
func (r *Runtime) Watch(ctx context.Context, id string) (agent.WatchStream, error) {
	s, err := r.client.WatchBlock(ctx, id)
	if err != nil {
		return nil, toAgentError(err)
	}
	return &runtimeWatchStream{stream: s}, nil
}

type runtimeWatchStream struct {
	stream *WatchStream
}

func (s *runtimeWatchStream) Next(ctx context.Context) (shared.Observation, bool, error) {
	obs, ok, err := s.stream.Next(ctx)
	if err != nil {
		var re *RexError
		if errors.As(err, &re) {
			return shared.Observation{}, false, toAgentError(re)
		}
		return shared.Observation{}, false, err
	}
	return obs, ok, nil
}

func (s *runtimeWatchStream) Close() error {
	return s.stream.Close()
}

func mapLaunchError(err error, spec agent.LaunchSpec) *domain.AgentError {
	var le *LaunchError
	if errors.As(err, &le) {
		if le.ResolvedSession != "" {
			sid := le.ResolvedSession
			return &domain.AgentError{
				Code:     domain.ErrRuntimeError,
				Message:  fmt.Sprintf("%s (the agent may have started in session %s as %s)", le.Message, sid, spec.Label),
				Steps:    domain.MaybeStartedSteps(sid, spec.Label),
				Launched: &domain.LaunchedRef{Session: sid, Label: spec.Label},
			}
		}
		if le.Kind == KindNotFound {
			return domain.NewError(
				domain.ErrNotFound,
				fmt.Sprintf("The calling block %s is gone.", spec.CallerID),
			)
		}
		return toAgentError(&le.RexError)
	}
	return toAgentError(err)
}

func toAgentError(err error) *domain.AgentError {
	var re *RexError
	if errors.As(err, &re) {
		switch re.Kind {
		case KindNotFound:
			return domain.NewError(domain.ErrNotFound, re.Message)
		case KindUnavailable:
			return domain.NewError(domain.ErrRuntimeUnavailable, re.Message, domain.RuntimeUnavailableSteps()...)
		default:
			return domain.NewError(domain.ErrRuntimeError, re.Message)
		}
	}
	return domain.NewError(domain.ErrRuntimeError, err.Error())
}
