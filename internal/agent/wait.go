package agent

import (
	"context"
	"errors"
	"math"
	"time"

	"github.com/vaduc079/local-agent-kit/internal/agent/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

const (
	restartDelay = 1 * time.Second
	outageBudget = 30 * time.Second
)

var errDeadlineReached = errors.New("wait deadline reached")

type snapshotSummary struct {
	state   domain.State
	stateAt *int64
}

func closedAt(now int64) domain.WakeDecision {
	return domain.WakeDecision{
		Wake:   true,
		Reason: domain.ReasonClosed,
		State:  domain.StateClosed,
		Since:  now,
	}
}

func (s *Service) Wait(ctx context.Context, in domain.WaitInput) (WaitResult, error) {
	if in.ID == "" {
		return WaitResult{}, domain.NewError(domain.ErrInvalidArgument, "id must be non-empty")
	}
	if in.Since != nil && (*in.Since < shared.MinTimestampMicros || *in.Since > shared.MaxTimestampMicros) {
		return WaitResult{}, domain.NewError(domain.ErrInvalidArgument, "outside the supported range 1970-01-01 to 2255-06-05 UTC")
	}
	timeoutMs := in.Timeout
	if timeoutMs == 0 {
		timeoutMs = domain.DefaultWaitTimeoutMs
	}
	if timeoutMs < 0 {
		return WaitResult{}, domain.NewError(domain.ErrInvalidArgument, "timeout must be positive")
	}

	var timeoutDur time.Duration
	if timeoutMs > math.MaxInt64/int64(time.Millisecond) {
		timeoutDur = time.Duration(math.MaxInt64)
	} else {
		timeoutDur = time.Duration(timeoutMs) * time.Millisecond
	}

	sinceOut := formatOptMicros(in.Since)
	startedAt := s.clock.MonotonicNow()
	deadlineAt := startedAt.Add(timeoutDur)

	waitCtx, cancelWait := context.WithCancelCause(ctx)
	watcherDone := make(chan struct{})
	go func() {
		defer close(watcherDone)
		if err := s.clock.Sleep(waitCtx, timeoutDur); err == nil {
			cancelWait(errDeadlineReached)
		}
	}()
	defer func() {
		cancelWait(nil)
		<-watcherDone
	}()

	var workingAt *int64
	var latest *snapshotSummary
	// Set by a watch's first snapshot; a watch that then stays up 30 s resets the outage budget.
	var upSince *time.Time
	var budgetStart *time.Time

	woke := func(w domain.WakeDecision) WaitResult {
		reason := w.Reason
		state := w.State
		sinceStr := shared.FormatTimestamp(w.Since)
		return WaitResult{
			Status:   domain.WaitWoke,
			Reason:   &reason,
			State:    &state,
			StateAt:  formatOptMicros(w.StateAt),
			Kind:     w.Kind,
			ExitCode: w.ExitCode,
			Since:    &sinceStr,
			Steps:    domain.WaitWokeSteps(in.ID, w),
		}
	}

	timedOut := func() WaitResult {
		var state *domain.State
		var stateAt *string
		if latest != nil {
			st := latest.state
			state = &st
			stateAt = formatOptMicros(latest.stateAt)
		}
		return WaitResult{
			Status:  domain.WaitTimedOut,
			State:   state,
			StateAt: stateAt,
			Since:   sinceOut,
			Steps:   domain.WaitTimedOutSteps(in.ID, sinceOut),
		}
	}

	runAttempt := func() (domain.WakeDecision, error) {
		upSince = nil
		requestedAt := s.clock.NowUTC()

		stream, err := s.runtime.Watch(waitCtx, in.ID)
		if err != nil {
			var ae *domain.AgentError
			if errors.As(err, &ae) && ae.Code == domain.ErrNotFound {
				return closedAt(s.clock.NowUTC()), nil
			}
			return domain.WakeDecision{}, err
		}
		defer stream.Close()

		for {
			obs, ok, err := stream.Next(waitCtx)
			if err != nil {
				var ae *domain.AgentError
				if errors.As(err, &ae) && ae.Code == domain.ErrNotFound {
					return closedAt(s.clock.NowUTC()), nil
				}
				return domain.WakeDecision{}, err
			}
			if !ok {
				return domain.WakeDecision{}, domain.NewError(domain.ErrRuntimeError, "the watch ended without a wake")
			}

			switch obs.Type {
			case shared.ObsError:
				return domain.WakeDecision{}, domain.NewError(domain.ErrRuntimeError, obs.Message)

			case shared.ObsSnapshot:
				if upSince == nil {
					t := s.clock.MonotonicNow()
					upSince = &t
				}
				derived := domain.DeriveState(shared.RexRead{
					Snapshot: shared.RexSnapshot{
						Records:  obs.Records,
						Child:    obs.Child,
						LastExit: obs.LastExit,
					},
				})
				latest = &snapshotSummary{state: derived.State, stateAt: derived.StateAt}
				if derived.Root != nil && derived.Root.State == domain.StateWorking {
					if workingAt == nil || derived.Root.At > *workingAt {
						at := derived.Root.At
						workingAt = &at
					}
				}
				decision := domain.DecideWake(derived, in.Since, requestedAt, workingAt)
				if decision.Wake {
					return decision, nil
				}

			default:
				decision := domain.WakeOnEvent(obs, in.Since, workingAt, s.clock.NowUTC())
				workingAt = decision.WorkingAt
				if decision.Wake {
					return decision, nil
				}
			}
		}
	}

	for {
		decision, err := runAttempt()
		if err == nil {
			return woke(decision), nil
		}
		if errors.Is(context.Cause(waitCtx), errDeadlineReached) {
			return timedOut(), nil
		}
		if ctx.Err() != nil {
			return WaitResult{}, ctx.Err()
		}

		now := s.clock.MonotonicNow()
		if upSince != nil && now.Sub(*upSince) >= outageBudget {
			budgetStart = nil
		}
		if budgetStart == nil {
			t := now
			budgetStart = &t
		} else if now.Sub(*budgetStart) >= outageBudget {
			if !now.Before(deadlineAt) {
				return timedOut(), nil
			}
			return WaitResult{}, err
		}

		if sleepErr := s.clock.Sleep(waitCtx, restartDelay); sleepErr != nil {
			if errors.Is(context.Cause(waitCtx), errDeadlineReached) {
				return timedOut(), nil
			}
			return WaitResult{}, ctx.Err()
		}
	}
}
