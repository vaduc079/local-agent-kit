package mr

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/vaduc079/local-agent-kit/internal/mr/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

type fakeForgeCall struct {
	ref  domain.MrRef
	opts ReadOptions
}

type fakeForgeResponse struct {
	snap  *domain.MrSnapshot
	err   error
	block <-chan struct{} // optional channel to block until closed or ctx canceled
}

type fakeForge struct {
	mu        sync.Mutex
	responses []fakeForgeResponse
	calls     []fakeForgeCall
	onCall    func(idx int, opts ReadOptions)
}

func (f *fakeForge) Read(ctx context.Context, ref domain.MrRef, opts ReadOptions) (*domain.MrSnapshot, error) {
	f.mu.Lock()
	idx := len(f.calls)
	f.calls = append(f.calls, fakeForgeCall{ref: ref, opts: opts})
	var resp fakeForgeResponse
	if idx < len(f.responses) {
		resp = f.responses[idx]
	} else if len(f.responses) > 0 {
		resp = f.responses[len(f.responses)-1]
	}
	cb := f.onCall
	f.mu.Unlock()

	if cb != nil {
		cb(idx, opts)
	}

	if resp.block != nil {
		select {
		case <-resp.block:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return resp.snap, resp.err
}

func (f *fakeForge) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeForge) getCalls() []fakeForgeCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]fakeForgeCall, len(f.calls))
	copy(out, f.calls)
	return out
}

func sampleRef(t *testing.T) domain.MrRef {
	t.Helper()
	ref, err := domain.ParseMrRef("https://gitlab.com/group/project/-/merge_requests/42")
	if err != nil {
		t.Fatalf("ParseMrRef: %v", err)
	}
	return ref
}

func sampleSnap(head string) *domain.MrSnapshot {
	return &domain.MrSnapshot{
		Forge:               domain.ForgeGitLab,
		Username:            "alice",
		State:               domain.StateOpen,
		Draft:               false,
		Head:                head,
		DetailedMergeStatus: "checking",
		Conflicts:           false,
		CI: &domain.CI{
			Status: "running",
			URL:    "https://gitlab.com/group/project/-/pipelines/10",
			Failed: []domain.FailedCheck{},
			Pipeline: &domain.PipelineDetail{
				ID:         10,
				Downstream: []domain.Downstream{},
			},
		},
		CIKey:             "10",
		ProjectHasCI:      true,
		Reviews:           domain.Reviews{Approved: false, ApprovalsLeft: 1, ApprovedBy: []string{}, ChangesRequestedBy: []string{}},
		UnresolvedThreads: []domain.UnresolvedThread{},
		Notes:             []domain.Note{},
	}
}

func TestServiceInspect(t *testing.T) {
	ref := sampleRef(t)
	snap := sampleSnap("head111")
	snap.UnresolvedThreads = []domain.UnresolvedThread{
		{Author: "alice", Body: "my thread", URL: ref.URL + "#note_1"},
		{Author: "bob", Body: "bob thread", URL: ref.URL + "#note_2"},
	}

	forge := &fakeForge{responses: []fakeForgeResponse{{snap: snap}}}
	svc := NewService(forge, shared.SystemClock{})

	out, err := svc.Inspect(context.Background(), ref)
	if err != nil {
		t.Fatalf("Inspect error: %v", err)
	}
	if out.URL != ref.URL || out.Head != "head111" || out.Merge.Verdict != domain.VerdictWaiting {
		t.Fatalf("unexpected inspect output: %+v", out)
	}
	if len(out.UnresolvedThreads) != 2 || !out.UnresolvedThreads[0].ByYou || out.UnresolvedThreads[1].ByYou {
		t.Fatalf("unexpected unresolved threads: %+v", out.UnresolvedThreads)
	}
	if _, err := domain.DecodeCursor(out.Since); err != nil {
		t.Fatalf("inspect cursor invalid: %v", err)
	}
	if len(out.Hints) != 2 {
		t.Fatalf("expected 2 open hints, got %#v", out.Hints)
	}
}

func TestWatchImmediateWakeAndPolling(t *testing.T) {
	ref := sampleRef(t)
	clock := shared.NewFakeClock(time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC))

	s1 := sampleSnap("aaa111")
	s2 := sampleSnap("bbb222")

	forge := &fakeForge{
		responses: []fakeForgeResponse{
			{snap: s1},
			{snap: s2},
		},
	}
	svc := NewService(forge, clock)

	done := make(chan struct{})
	var (
		out domain.WatchOutput
		err error
	)
	go func() {
		defer close(done)
		out, err = svc.Watch(context.Background(), WatchInput{
			Ref:      ref,
			Timeout:  5 * time.Minute,
			Interval: 30 * time.Second,
		})
	}()

	// Wait until both the timeout watchdog and the poll interval sleeper are registered.
	if !clock.WaitForWaiters(2, time.Second) {
		t.Fatal("timed out waiting for watch sleepers")
	}
	clock.Advance(30 * time.Second)
	<-done

	if err != nil {
		t.Fatalf("Watch error: %v", err)
	}
	if out.Status != domain.WatchWoke || out.Head == nil || *out.Head != "bbb222" {
		t.Fatalf("unexpected watch output: %+v", out)
	}
	if len(out.Changes) != 1 || out.Changes[0].ChangeKind() != "pushed" {
		t.Fatalf("unexpected changes: %+v", out.Changes)
	}
}

func TestWatchFailureBudgetAndFastFail(t *testing.T) {
	ref := sampleRef(t)

	t.Run("NOT_FOUND fast-fails before first good read", func(t *testing.T) {
		clock := shared.NewFakeClock(time.Unix(1000, 0))
		forge := &fakeForge{
			responses: []fakeForgeResponse{
				{err: domain.NewError(domain.ErrNotFound, "missing")},
			},
		}
		svc := NewService(forge, clock)
		_, err := svc.Watch(context.Background(), WatchInput{Ref: ref, Timeout: time.Minute, Interval: 10 * time.Second})
		var mrErr *domain.MrError
		if !errors.As(err, &mrErr) || mrErr.Code != domain.ErrNotFound {
			t.Fatalf("got err=%v, want NOT_FOUND", err)
		}
		if forge.callCount() != 1 {
			t.Fatalf("expected 1 call on fast-fail, got %d", forge.callCount())
		}
	})

	t.Run("FORGE_UNAVAILABLE retried, then NOT_FOUND fast-fails before good read", func(t *testing.T) {
		clock := shared.NewFakeClock(time.Unix(1000, 0))
		forge := &fakeForge{
			responses: []fakeForgeResponse{
				{err: domain.NewError(domain.ErrForgeUnavailable, "offline")},
				{err: domain.NewError(domain.ErrNotFound, "gone")},
			},
		}
		svc := NewService(forge, clock)
		done := make(chan error, 1)
		go func() {
			_, err := svc.Watch(context.Background(), WatchInput{Ref: ref, Timeout: time.Minute, Interval: 10 * time.Second})
			done <- err
		}()
		if !clock.WaitForWaiters(2, time.Second) {
			t.Fatal("expected sleepers after attempt 1")
		}
		clock.Advance(10 * time.Second)
		err := <-done
		var mrErr *domain.MrError
		if !errors.As(err, &mrErr) || mrErr.Code != domain.ErrNotFound {
			t.Fatalf("got err=%v, want NOT_FOUND", err)
		}
		if forge.callCount() != 2 {
			t.Fatalf("expected 2 calls, got %d", forge.callCount())
		}
	})

	t.Run("NOT_FOUND after good read retries up to FailureBudget=3", func(t *testing.T) {
		clock := shared.NewFakeClock(time.Unix(1000, 0))
		forge := &fakeForge{
			responses: []fakeForgeResponse{
				{snap: sampleSnap("aaa")},
				{err: domain.NewError(domain.ErrNotFound, "blip 1")},
				{err: domain.NewError(domain.ErrNotFound, "blip 2")},
				{err: domain.NewError(domain.ErrNotFound, "blip 3")},
			},
		}
		svc := NewService(forge, clock)
		done := make(chan error, 1)
		go func() {
			_, err := svc.Watch(context.Background(), WatchInput{Ref: ref, Timeout: 5 * time.Minute, Interval: 10 * time.Second})
			done <- err
		}()
		for range 3 {
			if !clock.WaitForWaiters(2, time.Second) {
				t.Fatal("expected sleepers")
			}
			clock.Advance(10 * time.Second)
		}
		err := <-done
		var mrErr *domain.MrError
		if !errors.As(err, &mrErr) || mrErr.Code != domain.ErrNotFound || mrErr.Message != "blip 3" {
			t.Fatalf("got err=%v, want blip 3", err)
		}
		if forge.callCount() != 4 {
			t.Fatalf("expected 4 calls (1 good + 3 failures), got %d", forge.callCount())
		}
	})
}

func TestWatchTimeoutBehavior(t *testing.T) {
	ref := sampleRef(t)

	t.Run("timeout with baseline returns timed_out with cursor", func(t *testing.T) {
		clock := shared.NewFakeClock(time.Unix(1000, 0))
		block := make(chan struct{})
		defer close(block)

		forge := &fakeForge{
			responses: []fakeForgeResponse{
				{snap: sampleSnap("aaa")},
				{block: block}, // in-flight read canceled by timeout
			},
		}
		svc := NewService(forge, clock)
		type res struct {
			out domain.WatchOutput
			err error
		}
		done := make(chan res, 1)
		go func() {
			out, err := svc.Watch(context.Background(), WatchInput{
				Ref:      ref,
				Timeout:  25 * time.Second,
				Interval: 10 * time.Second,
			})
			done <- res{out, err}
		}()

		if !clock.WaitForWaiters(2, time.Second) {
			t.Fatal("waiting for poll sleep")
		}
		// Advance to trigger 2nd read (which blocks on `block`)
		clock.Advance(10 * time.Second)
		// Wait until poll sleeper exited and only watchdog remains
		deadline := time.Now().Add(time.Second)
		for forge.callCount() < 2 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		if forge.callCount() != 2 {
			t.Fatalf("expected 2nd read in-flight, got %d calls", forge.callCount())
		}
		// Advance past timeout to cancel in-flight read
		clock.Advance(20 * time.Second)
		r := <-done
		if r.err != nil {
			t.Fatalf("expected timed_out output, got error: %v", r.err)
		}
		if r.out.Status != domain.WatchTimedOut || r.out.Head != nil || r.out.Changes != nil {
			t.Fatalf("unexpected timed_out output: %+v", r.out)
		}
		if _, err := domain.DecodeCursor(r.out.Since); err != nil {
			t.Fatalf("invalid timed_out cursor: %v", err)
		}
	})

	t.Run("timeout without baseline returns no read finished error", func(t *testing.T) {
		clock := shared.NewFakeClock(time.Unix(1000, 0))
		block := make(chan struct{})
		defer close(block)

		forge := &fakeForge{responses: []fakeForgeResponse{{block: block}}}
		svc := NewService(forge, clock)
		done := make(chan error, 1)
		go func() {
			_, err := svc.Watch(context.Background(), WatchInput{
				Ref:      ref,
				Timeout:  15 * time.Second,
				Interval: 10 * time.Second,
			})
			done <- err
		}()
		if !clock.WaitForWaiters(1, time.Second) {
			t.Fatal("waiting for watchdog sleeper")
		}
		clock.Advance(15 * time.Second)
		err := <-done
		var mrErr *domain.MrError
		if !errors.As(err, &mrErr) || mrErr.Code != domain.ErrForgeError || mrErr.Message != "no read finished before the timeout" {
			t.Fatalf("got %v, want FORGE_ERROR no read finished before the timeout", err)
		}
	})

	t.Run("timeout without baseline returns lastError when a read failed", func(t *testing.T) {
		clock := shared.NewFakeClock(time.Unix(1000, 0))
		forge := &fakeForge{
			responses: []fakeForgeResponse{
				{err: domain.NewError(domain.ErrForgeUnavailable, "temporarily down")},
			},
		}
		svc := NewService(forge, clock)
		done := make(chan error, 1)
		go func() {
			_, err := svc.Watch(context.Background(), WatchInput{
				Ref:      ref,
				Timeout:  5 * time.Second,
				Interval: 10 * time.Second,
			})
			done <- err
		}()
		if !clock.WaitForWaiters(2, time.Second) {
			t.Fatal("waiting for sleepers")
		}
		clock.Advance(5 * time.Second)
		err := <-done
		var mrErr *domain.MrError
		if !errors.As(err, &mrErr) || mrErr.Code != domain.ErrForgeUnavailable || mrErr.Message != "temporarily down" {
			t.Fatalf("got %v, want lastError FORGE_UNAVAILABLE", err)
		}
	})
}

func TestWatchAlwaysRunsFullReadAndWakesOnEveryChange(t *testing.T) {
	ref := sampleRef(t)
	clock := shared.NewFakeClock(time.Unix(1000, 0))

	// Tick 0: draft MR with an unresolved thread and 2 notes (note 10 older, note 11 newer).
	// Tick 1: older note 10 is edited AND thread is resolved while detailedMergeStatus stays draft_status.
	s1 := sampleSnap("aaa111")
	s1.Draft = true
	s1.DetailedMergeStatus = "draft_status"
	s1.CI.Status = "success"
	s1.UnresolvedThreads = []domain.UnresolvedThread{
		{Author: "bob", Body: "fix this", URL: ref.URL + "#note_10"},
	}
	s1.Notes = []domain.Note{
		{ID: "10", Author: "bob", Body: "fix this", URL: ref.URL + "#note_10", CreatedAt: "2026-12-20T00:00:00Z"},
		{ID: "11", Author: "alice", Body: "later", URL: ref.URL + "#note_11", CreatedAt: "2026-12-20T00:01:00Z"},
	}

	edited := "2026-12-20T00:05:00Z"
	s2 := sampleSnap("aaa111")
	s2.Draft = true
	s2.DetailedMergeStatus = "draft_status"
	s2.CI.Status = "success"
	s2.UnresolvedThreads = []domain.UnresolvedThread{}
	s2.Notes = []domain.Note{
		{ID: "10", Author: "bob", Body: "fix this (edited)", URL: ref.URL + "#note_10", CreatedAt: "2026-12-20T00:00:00Z", EditedAt: &edited},
		{ID: "11", Author: "alice", Body: "later", URL: ref.URL + "#note_11", CreatedAt: "2026-12-20T00:01:00Z"},
	}

	forge := &fakeForge{
		responses: []fakeForgeResponse{{snap: s1}, {snap: s2}},
	}
	svc := NewService(forge, clock)

	type res struct {
		out domain.WatchOutput
		err error
	}
	done := make(chan res, 1)
	go func() {
		out, err := svc.Watch(context.Background(), WatchInput{
			Ref:      ref,
			Timeout:  5 * time.Minute,
			Interval: 10 * time.Second,
		})
		done <- res{out, err}
	}()

	if !clock.WaitForWaiters(2, time.Second) {
		t.Fatal("waiting for poll interval sleeper")
	}
	clock.Advance(10 * time.Second)

	r := <-done
	if r.err != nil {
		t.Fatalf("Watch error: %v", r.err)
	}
	if r.out.Status != domain.WatchWoke {
		t.Fatalf("expected woke, got %+v", r.out)
	}
	kinds := make([]string, 0, len(r.out.Changes))
	for _, c := range r.out.Changes {
		kinds = append(kinds, c.ChangeKind())
	}
	if len(kinds) != 2 || kinds[0] != "comments" || kinds[1] != "verdict" {
		t.Fatalf("expected [comments verdict], got %v", kinds)
	}
	if calls := forge.getCalls(); len(calls) != 2 || calls[1].opts.NotesAfter != "2026-12-20T00:01:00Z" {
		t.Fatalf("unexpected forge calls: %+v", calls)
	}
}

func TestForgeRouterDispatchesByForgeKind(t *testing.T) {
	gl := &fakeForge{responses: []fakeForgeResponse{{snap: sampleSnap("gl-head")}}}
	gh := &fakeForge{responses: []fakeForgeResponse{{snap: sampleSnap("gh-head")}}}
	router := NewForgeRouter(map[domain.ForgeKind]Forge{
		domain.ForgeGitLab: gl,
		domain.ForgeGitHub: gh,
	})

	glRef, err := domain.ParseMrRef("https://gitlab.com/g/p/-/merge_requests/1")
	if err != nil {
		t.Fatalf("ParseMrRef gitlab: %v", err)
	}
	ghRef, err := domain.ParseMrRef("https://github.com/o/r/pull/2")
	if err != nil {
		t.Fatalf("ParseMrRef github: %v", err)
	}

	s1, err := router.Read(context.Background(), glRef, ReadOptions{})
	if err != nil || s1.Head != "gl-head" {
		t.Fatalf("gitlab dispatch: snap=%+v err=%v", s1, err)
	}
	s2, err := router.Read(context.Background(), ghRef, ReadOptions{})
	if err != nil || s2.Head != "gh-head" {
		t.Fatalf("github dispatch: snap=%+v err=%v", s2, err)
	}

	_, err = router.Read(context.Background(), domain.MrRef{Forge: "bitbucket"}, ReadOptions{})
	var mrErr *domain.MrError
	if !errors.As(err, &mrErr) || mrErr.Code != domain.ErrInvalidArgument {
		t.Fatalf("expected INVALID_ARGUMENT for unsupported forge, got %v", err)
	}
}
