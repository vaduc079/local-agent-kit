package domain

import "github.com/vaduc079/local-agent-kit/internal/shared"

type WakeDecision struct {
	Wake      bool
	Reason    WaitReason
	State     State
	StateAt   *int64
	Kind      *BlockedKind
	ExitCode  *int
	Since     int64
	WorkingAt *int64 // updated workingAt for WakeOnEvent
}

func DecideWake(derived Derived, since *int64, requestedAt int64, workingAt *int64) WakeDecision {
	cursor := requestedAt
	if derived.StateAt != nil && *derived.StateAt > cursor {
		cursor = *derived.StateAt
	}

	woke := func(reason WaitReason) WakeDecision {
		return WakeDecision{
			Wake:     true,
			Reason:   reason,
			State:    derived.State,
			StateAt:  copyInt64Ptr(derived.StateAt),
			Kind:     copyBlockedKindPtr(derived.Kind),
			ExitCode: copyIntPtr(derived.ExitCode),
			Since:    cursor,
		}
	}

	switch derived.State {
	case StateExited:
		return woke(ReasonExited)
	case StateClosed:
		return woke(ReasonClosed)
	case StateDone, StateBlocked, StateError:
		if since == nil || (derived.StateAt != nil && *derived.StateAt > *since) {
			return woke(WaitReason(derived.State))
		}
		return WakeDecision{Wake: false}
	case StateIdle:
		if workingAt != nil && derived.Root != nil && derived.Root.State == StateIdle && derived.Root.At > *workingAt {
			return woke(ReasonAborted)
		}
		return WakeDecision{Wake: false}
	case StateWorking:
		return WakeDecision{Wake: false}
	default:
		return WakeDecision{Wake: false}
	}
}

func WakeOnEvent(ev shared.Observation, since *int64, workingAt *int64, now int64) WakeDecision {
	switch ev.Type {
	case shared.ObsExited:
		return WakeDecision{
			Wake:      true,
			Reason:    ReasonExited,
			State:     StateExited,
			ExitCode:  copyIntPtr(ev.ExitCode),
			Since:     now,
			WorkingAt: copyInt64Ptr(workingAt),
		}

	case shared.ObsClosed:
		return WakeDecision{
			Wake:      true,
			Reason:    ReasonClosed,
			State:     StateClosed,
			Since:     now,
			WorkingAt: copyInt64Ptr(workingAt),
		}

	case shared.ObsStatus:
		quiet := WakeDecision{Wake: false, WorkingAt: copyInt64Ptr(workingAt)}
		if ev.Record == nil {
			return quiet
		}

		isRoot := ev.ID == ""
		state := rexState(ev.Record.State)
		at, err := shared.ParseTimestamp(ev.Record.UpdatedAt)
		if err != nil {
			return quiet
		}

		if isRoot && state == StateWorking {
			nextWorking := at
			if workingAt != nil && *workingAt > nextWorking {
				nextWorking = *workingAt
			}
			return WakeDecision{Wake: false, WorkingAt: &nextWorking}
		}

		if since != nil && at <= *since {
			return quiet
		}

		wakeAt := func(reason WaitReason, kind *BlockedKind) WakeDecision {
			stateAt := at
			return WakeDecision{
				Wake:      true,
				Reason:    reason,
				State:     state,
				StateAt:   &stateAt,
				Kind:      kind,
				Since:     at,
				WorkingAt: copyInt64Ptr(workingAt),
			}
		}

		if state == StateDone && isRoot {
			return wakeAt(ReasonDone, nil)
		}
		if state == StateBlocked || state == StateError {
			var kind *BlockedKind
			if state == StateBlocked && ev.Record.Kind != nil {
				if k, ok := ParseBlockedKind(*ev.Record.Kind); ok {
					kind = &k
				}
			}
			return wakeAt(WaitReason(state), kind)
		}
		if isRoot && state == StateIdle && workingAt != nil && at > *workingAt {
			return wakeAt(ReasonAborted, nil)
		}
		return quiet

	default:
		return WakeDecision{Wake: false, WorkingAt: copyInt64Ptr(workingAt)}
	}
}

func copyInt64Ptr(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func copyIntPtr(p *int) *int {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func copyBlockedKindPtr(p *BlockedKind) *BlockedKind {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}
