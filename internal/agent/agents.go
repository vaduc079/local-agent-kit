package agent

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/vaduc079/local-agent-kit/internal/agent/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

type StepRenderer func([]domain.NextStep) []string

// Result structs carry Steps (not pre-rendered hints) so CLI and MCP render hints identically
// from one Service without duplicating logic.
type NewResult struct {
	ID      string
	Runtime domain.RuntimeInfo
	Since   string
	Steps   []domain.NextStep
}

type SendResult struct {
	ID    string
	Since string
	Steps []domain.NextStep
}

type InspectResult struct {
	ID       string
	Runtime  domain.RuntimeInfo
	State    domain.State
	StateAt  *string
	Kind     *domain.BlockedKind
	ExitCode *int
	App      *string
	Msg      *string
	Steps    []domain.NextStep
}

type CloseResult struct {
	ID    string
	Steps []domain.NextStep
}

type WaitResult struct {
	Status   domain.WaitStatus
	Reason   *domain.WaitReason
	State    *domain.State
	StateAt  *string
	Kind     *domain.BlockedKind
	ExitCode *int
	Since    *string
	Steps    []domain.NextStep
}

type Service struct {
	runtime   Runtime
	harnesses map[domain.Harness]Harness
	clock     shared.Clock
	getwd     func() (string, error)
}

func NewService(rt Runtime, harnesses []Harness, clock shared.Clock, getwd func() (string, error)) *Service {
	hm := make(map[domain.Harness]Harness, len(harnesses))
	for _, h := range harnesses {
		if h != nil {
			hm[h.Name()] = h
		}
	}
	if clock == nil {
		clock = shared.SystemClock{}
	}
	if getwd == nil {
		getwd = os.Getwd
	}
	return &Service{
		runtime:   rt,
		harnesses: hm,
		clock:     clock,
		getwd:     getwd,
	}
}

func (s *Service) New(ctx context.Context, callerID string, in domain.NewInput) (NewResult, error) {
	if err := domain.ValidateNewInput(in); err != nil {
		return NewResult{}, err
	}
	h, ok := s.harnesses[in.Harness]
	if !ok {
		return NewResult{}, domain.NewError(domain.ErrInvalidArgument, fmt.Sprintf("unknown harness %q", in.Harness))
	}

	cwd := ""
	if in.Cwd != nil {
		cwd = *in.Cwd
	} else {
		wd, err := s.getwd()
		if err != nil {
			return NewResult{}, domain.NewError(domain.ErrRuntimeError, fmt.Sprintf("could not determine working directory: %v", err))
		}
		cwd = wd
	}

	label := string(in.Harness)
	if in.Label != nil {
		label = *in.Label
	}

	since := shared.FormatTimestamp(s.clock.NowUTC())
	argv := h.BuildArgv(HarnessSpec{
		Model:  in.Model,
		Effort: in.Effort,
		Prompt: in.Prompt,
	})
	info, err := s.runtime.Launch(ctx, LaunchSpec{
		CallerID: callerID,
		Cwd:      cwd,
		Label:    label,
		Argv:     argv,
	})
	if err != nil {
		return NewResult{}, err
	}

	id := info.Block
	return NewResult{
		ID:      id,
		Runtime: info,
		Since:   since,
		Steps:   domain.NewSteps(id, since),
	}, nil
}

func (s *Service) Send(ctx context.Context, in domain.SendInput) (SendResult, error) {
	if err := domain.ValidateSendInput(in); err != nil {
		return SendResult{}, err
	}

	if !in.Submit {
		since := shared.FormatTimestamp(s.clock.NowUTC())
		if err := s.runtime.TypeText(ctx, in.ID, in.Text); err != nil {
			return SendResult{}, err
		}
		return SendResult{
			ID:    in.ID,
			Since: since,
			Steps: domain.SendSteps(in.ID, since),
		}, nil
	}

	read, err := s.runtime.Read(ctx, in.ID)
	if err != nil {
		return SendResult{}, err
	}
	if read.Gone {
		return SendResult{}, notFoundError(in.ID)
	}

	derived := domain.DeriveState(shared.RexRead{Snapshot: read.Snapshot})
	if derived.State == domain.StateBlocked {
		stateAt := formatOptMicros(derived.StateAt)
		return SendResult{}, domain.NewError(
			domain.ErrBlocked,
			fmt.Sprintf("%s is waiting at a prompt, so the text would answer it.", in.ID),
			domain.BlockedSteps(in.ID, derived.Kind, stateAt)...,
		)
	}
	if derived.State == domain.StateExited {
		return SendResult{}, domain.NewError(
			domain.ErrNotLive,
			fmt.Sprintf("The CLI in %s has quit.", in.ID),
			domain.NotLiveSteps(in.ID)...,
		)
	}

	since := shared.FormatTimestamp(s.clock.NowUTC())
	if err := s.runtime.SubmitText(ctx, in.ID, in.Text); err != nil {
		msg := err.Error()
		var ae *domain.AgentError
		if errors.As(err, &ae) {
			msg = ae.Message
		}
		return SendResult{}, domain.NewError(
			domain.ErrSendUncertain,
			fmt.Sprintf("The message may or may not have been submitted to %s: %s", in.ID, msg),
			domain.SendUncertainSteps(in.ID)...,
		)
	}

	return SendResult{
		ID:    in.ID,
		Since: since,
		Steps: domain.SendSteps(in.ID, since),
	}, nil
}

func (s *Service) Inspect(ctx context.Context, in domain.InspectInput) (InspectResult, error) {
	if err := domain.ValidateInspectInput(in); err != nil {
		return InspectResult{}, err
	}

	readAt := shared.FormatTimestamp(s.clock.NowUTC())
	read, err := s.runtime.Read(ctx, in.ID)
	if err != nil {
		return InspectResult{}, err
	}
	if read.Gone {
		return InspectResult{}, notFoundError(in.ID)
	}

	d := domain.DeriveState(shared.RexRead{Snapshot: read.Snapshot})
	return InspectResult{
		ID:       in.ID,
		Runtime:  read.Location,
		State:    d.State,
		StateAt:  formatOptMicros(d.StateAt),
		Kind:     d.Kind,
		ExitCode: d.ExitCode,
		App:      d.App,
		Msg:      d.Msg,
		Steps:    domain.InspectSteps(in.ID, d, readAt),
	}, nil
}

func (s *Service) Close(ctx context.Context, in domain.CloseInput) (CloseResult, error) {
	if err := domain.ValidateCloseInput(in); err != nil {
		return CloseResult{}, err
	}

	gone, err := s.runtime.Close(ctx, in.ID)
	if err != nil {
		return CloseResult{}, err
	}
	if gone {
		return CloseResult{}, notFoundError(in.ID)
	}

	return CloseResult{
		ID:    in.ID,
		Steps: domain.CloseSteps(),
	}, nil
}

func (r NewResult) ToOutput(render StepRenderer) domain.NewOutput {
	return domain.NewOutput{
		ID:      r.ID,
		Runtime: r.Runtime,
		Since:   r.Since,
		Hints:   renderHints(render, r.Steps),
	}
}

func (r SendResult) ToOutput(render StepRenderer) domain.SendOutput {
	return domain.SendOutput{
		ID:    r.ID,
		Since: r.Since,
		Hints: renderHints(render, r.Steps),
	}
}

func (r InspectResult) ToOutput(render StepRenderer) domain.InspectOutput {
	return domain.InspectOutput{
		ID:       r.ID,
		Runtime:  r.Runtime,
		State:    r.State,
		StateAt:  r.StateAt,
		Kind:     r.Kind,
		ExitCode: r.ExitCode,
		App:      r.App,
		Msg:      r.Msg,
		Hints:    renderHints(render, r.Steps),
	}
}

func (r CloseResult) ToOutput(render StepRenderer) domain.CloseOutput {
	return domain.CloseOutput{
		ID:    r.ID,
		Hints: renderHints(render, r.Steps),
	}
}

func (r WaitResult) ToOutput(render StepRenderer) domain.WaitOutput {
	return domain.WaitOutput{
		Status:   r.Status,
		Reason:   r.Reason,
		State:    r.State,
		StateAt:  r.StateAt,
		Kind:     r.Kind,
		ExitCode: r.ExitCode,
		Since:    r.Since,
		Hints:    renderHints(render, r.Steps),
	}
}

func notFoundError(id string) *domain.AgentError {
	return domain.NewError(domain.ErrNotFound, fmt.Sprintf("No agent %s: its block is closed or the id is wrong.", id))
}

func formatOptMicros(us *int64) *string {
	if us == nil {
		return nil
	}
	s := shared.FormatTimestamp(*us)
	return &s
}

func renderHints(render StepRenderer, steps []domain.NextStep) []string {
	if render == nil {
		return []string{}
	}
	hints := render(steps)
	if hints == nil {
		return []string{}
	}
	return hints
}
