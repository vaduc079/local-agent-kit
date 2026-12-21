package mr

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/vaduc079/local-agent-kit/internal/mr/domain"
)

func (s *Service) Watch(ctx context.Context, in WatchInput) (domain.WatchOutput, error) {
	timeout := in.Timeout
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	interval := in.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}

	deadline := s.clock.MonotonicNow().Add(timeout)
	watchCtx, cancelWatch := context.WithCancel(ctx)
	var timedOut atomic.Bool
	timerDone := make(chan struct{})
	go func() {
		defer close(timerDone)
		if err := s.clock.Sleep(watchCtx, timeout); err == nil {
			timedOut.Store(true)
			cancelWatch()
		}
	}()
	defer func() {
		cancelWatch()
		<-timerDone
	}()

	var baseline *domain.Baseline
	if in.Since != nil {
		b := *in.Since
		baseline = &b
	}

	readOnce := false
	failures := 0
	var lastError *domain.MrError

	for {
		if timedOut.Load() {
			return finishTimedOut(in.Ref.URL, baseline, lastError)
		}
		if ctx.Err() != nil {
			return domain.WatchOutput{}, ctx.Err()
		}

		var opts ReadOptions
		if baseline != nil && baseline.NotesThrough != nil {
			opts.NotesAfter = baseline.NotesThrough.At
		}

		snap, err := s.forge.Read(watchCtx, in.Ref, opts)
		if err != nil {
			if timedOut.Load() {
				return finishTimedOut(in.Ref.URL, baseline, lastError)
			}
			if ctx.Err() != nil {
				return domain.WatchOutput{}, ctx.Err()
			}
			var mrErr *domain.MrError
			if !errors.As(err, &mrErr) {
				mrErr = domain.NewError(domain.ErrForgeError, err.Error())
			}
			lastError = mrErr
			failures++
			// Before any read succeeds, a bad or unknown merge request will not fix itself.
			permanent := !readOnce && (mrErr.Code == domain.ErrInvalidArgument || mrErr.Code == domain.ErrNotFound)
			if permanent || failures >= FailureBudget {
				return domain.WatchOutput{}, lastError
			}
		} else {
			readOnce = true
			failures = 0

			var base domain.Baseline
			if baseline != nil {
				base = *baseline
			} else {
				base = domain.BaselineOf(*snap, nil)
			}
			changes, next := domain.DetectChanges(base, *snap)
			baseline = &next
			if len(changes) > 0 {
				cursor, encErr := domain.EncodeCursor(next)
				if encErr != nil {
					return domain.WatchOutput{}, encErr
				}
				ended := false
				for _, c := range changes {
					if c.ChangeKind() == "ended" {
						ended = true
						break
					}
				}
				head := snap.Head
				return domain.WatchOutput{
					Status:  domain.WatchWoke,
					URL:     in.Ref.URL,
					Head:    &head,
					Changes: changes,
					Since:   cursor,
					Hints:   domain.RenderHints(domain.WatchWokeSteps(in.Ref.URL, cursor, ended)),
				}, nil
			}
		}

		if sleepErr := s.clock.Sleep(watchCtx, interval); sleepErr != nil {
			if timedOut.Load() {
				return finishTimedOut(in.Ref.URL, baseline, lastError)
			}
			if ctx.Err() != nil {
				return domain.WatchOutput{}, ctx.Err()
			}
			return domain.WatchOutput{}, sleepErr
		}
		if timedOut.Load() || !s.clock.MonotonicNow().Before(deadline) {
			return finishTimedOut(in.Ref.URL, baseline, lastError)
		}
	}
}

func finishTimedOut(url string, baseline *domain.Baseline, lastError *domain.MrError) (domain.WatchOutput, error) {
	if baseline == nil {
		if lastError != nil {
			return domain.WatchOutput{}, lastError
		}
		return domain.WatchOutput{}, domain.NewError(domain.ErrForgeError, "no read finished before the timeout")
	}
	cursor, err := domain.EncodeCursor(*baseline)
	if err != nil {
		return domain.WatchOutput{}, err
	}
	return domain.WatchOutput{
		Status: domain.WatchTimedOut,
		URL:    url,
		Since:  cursor,
		Hints:  domain.RenderHints(domain.WatchTimedOutSteps(url, cursor)),
	}, nil
}
