package rex

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/vaduc079/local-agent-kit/internal/agent"
	"github.com/vaduc079/local-agent-kit/internal/agent/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

func TestRuntime_SingleSpawnBudgetAcrossAllVerbs(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Launch: 1 spawn.
	fr := &fakeRunner{runResults: []RunResult{{
		Stdout: "{\"phase\":\"resolved\",\"session_id\":\"session:S\"}\n" +
			"{\"phase\":\"launched\",\"session_id\":\"session:S\",\"window_id\":\"window:W\",\"block_id\":\"block:B\"}\n",
	}}}
	rt := NewRuntime(NewClient(fr))
	info, err := rt.Launch(ctx, agent.LaunchSpec{
		CallerID: "block:CALLER",
		Cwd:      "/work",
		Label:    "task",
		Argv:     []string{"pi", "hi"},
	})
	if err != nil {
		t.Fatalf("Launch failed: %v", err)
	}
	wantInfo := domain.RuntimeInfo{Name: "rex", Session: "session:S", Window: "window:W", Block: "block:B"}
	if info != wantInfo {
		t.Fatalf("Launch info = %+v, want %+v", info, wantInfo)
	}
	if fr.spawnCount() != 1 {
		t.Fatalf("Launch spawns = %d, want 1", fr.spawnCount())
	}

	// Read (inspect): 1 spawn.
	fr = &fakeRunner{runResults: []RunResult{{
		Stdout: `{"session_id":"session:S","window_id":"window:W","records":[],"child":{"pid":7},"last_exit":null}`,
	}}}
	readRes, err := NewRuntime(NewClient(fr)).Read(ctx, "block:B")
	if err != nil {
		t.Fatalf("Read failed: %v", err)
	}
	if readRes.Gone || readRes.Location != wantInfo {
		t.Fatalf("Read = %+v, want location %+v", readRes, wantInfo)
	}
	if fr.spawnCount() != 1 {
		t.Fatalf("Read spawns = %d, want 1", fr.spawnCount())
	}

	// TypeText (send without submit): 1 spawn.
	fr = &fakeRunner{runResults: []RunResult{{}}}
	if err := NewRuntime(NewClient(fr)).TypeText(ctx, "block:B", "hello"); err != nil {
		t.Fatalf("TypeText failed: %v", err)
	}
	if fr.spawnCount() != 1 {
		t.Fatalf("TypeText spawns = %d, want 1", fr.spawnCount())
	}

	// SubmitText: 1 spawn.
	fr = &fakeRunner{runResults: []RunResult{{}}}
	if err := NewRuntime(NewClient(fr)).SubmitText(ctx, "block:B", "hello"); err != nil {
		t.Fatalf("SubmitText failed: %v", err)
	}
	if fr.spawnCount() != 1 {
		t.Fatalf("SubmitText spawns = %d, want 1", fr.spawnCount())
	}

	// Close: 1 spawn.
	fr = &fakeRunner{runResults: []RunResult{{}}}
	gone, err := NewRuntime(NewClient(fr)).Close(ctx, "block:B")
	if err != nil || gone {
		t.Fatalf("Close = (%v, %v), want (false, nil)", gone, err)
	}
	if fr.spawnCount() != 1 {
		t.Fatalf("Close spawns = %d, want 1", fr.spawnCount())
	}

	// Watch: 1 spawn.
	fp := newStaticFakeProcess(`{"type":"closed"}`+"\n", "", 0)
	fr = &fakeRunner{startResults: []fakeStartResult{{proc: fp}}}
	stream, err := NewRuntime(NewClient(fr)).Watch(ctx, "block:B")
	if err != nil {
		t.Fatalf("Watch failed: %v", err)
	}
	obs, ok, err := stream.Next(ctx)
	_ = stream.Close()
	if err != nil || !ok || obs.Type != shared.ObsClosed {
		t.Fatalf("Watch Next = (%+v, %v, %v), want closed", obs, ok, err)
	}
	if fr.spawnCount() != 1 {
		t.Fatalf("Watch spawns = %d, want 1", fr.spawnCount())
	}
}

func TestRuntime_Launch_2PhaseErrorCollapse(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	spec := agent.LaunchSpec{
		CallerID: "block:CALLER",
		Cwd:      "/work",
		Label:    "task",
		Argv:     []string{"pi", "hi"},
	}

	// Pre-resolved exit 3 -> NOT_FOUND ("The calling block <callerId> is gone."), no LaunchedRef.
	t.Run("pre-resolved exit 3 maps to NOT_FOUND", func(t *testing.T) {
		t.Parallel()
		fr := &fakeRunner{runResults: []RunResult{{ExitCode: 3, Stderr: "missing\n"}}}
		_, err := NewRuntime(NewClient(fr)).Launch(ctx, spec)
		var ae *domain.AgentError
		if !errors.As(err, &ae) {
			t.Fatalf("expected *domain.AgentError, got %T: %v", err, err)
		}
		if ae.Code != domain.ErrNotFound {
			t.Fatalf("Code = %q, want NOT_FOUND", ae.Code)
		}
		if ae.Message != "The calling block block:CALLER is gone." {
			t.Fatalf("Message = %q", ae.Message)
		}
		if ae.Launched != nil || len(ae.Steps) != 0 {
			t.Fatalf("expected nil Launched and empty Steps, got Launched=%+v Steps=%+v", ae.Launched, ae.Steps)
		}
	})

	// Pre-resolved exit 4 -> RUNTIME_UNAVAILABLE with RuntimeUnavailableSteps.
	t.Run("pre-resolved exit 4 maps to RUNTIME_UNAVAILABLE", func(t *testing.T) {
		t.Parallel()
		fr := &fakeRunner{runResults: []RunResult{{ExitCode: 4, Stderr: "down\n"}}}
		_, err := NewRuntime(NewClient(fr)).Launch(ctx, spec)
		var ae *domain.AgentError
		if !errors.As(err, &ae) {
			t.Fatalf("expected *domain.AgentError, got %T: %v", err, err)
		}
		if ae.Code != domain.ErrRuntimeUnavailable {
			t.Fatalf("Code = %q, want RUNTIME_UNAVAILABLE", ae.Code)
		}
		if ae.Launched != nil {
			t.Fatalf("expected nil Launched, got %+v", ae.Launched)
		}
		if !reflect.DeepEqual(ae.Steps, domain.RuntimeUnavailableSteps()) {
			t.Fatalf("Steps = %+v, want %+v", ae.Steps, domain.RuntimeUnavailableSteps())
		}
	})

	// Pre-resolved exit 1 -> RUNTIME_ERROR, no LaunchedRef.
	t.Run("pre-resolved exit 1 maps to RUNTIME_ERROR without Launched", func(t *testing.T) {
		t.Parallel()
		fr := &fakeRunner{runResults: []RunResult{{ExitCode: 1, Stderr: "boom\n"}}}
		_, err := NewRuntime(NewClient(fr)).Launch(ctx, spec)
		var ae *domain.AgentError
		if !errors.As(err, &ae) || ae.Code != domain.ErrRuntimeError || ae.Launched != nil || len(ae.Steps) != 0 {
			t.Fatalf("got %+v, want plain RUNTIME_ERROR without Launched", ae)
		}
	})

	// Post-resolved: EVERY failure kind (exit 1, exit 3, exit 4, signal, undecodable) collapses to RUNTIME_ERROR
	// with LaunchedRef and exact "(the agent may have started in session <sid> as <label>)" suffix!
	resolvedLine := "{\"phase\":\"resolved\",\"session_id\":\"session:S\"}\n"
	postCases := []struct {
		name string
		res  RunResult
	}{
		{name: "exit 1", res: RunResult{ExitCode: 1, Stdout: resolvedLine, Stderr: "new_window failed\n"}},
		{name: "exit 3", res: RunResult{ExitCode: 3, Stdout: resolvedLine, Stderr: "gone\n"}},
		{name: "exit 4", res: RunResult{ExitCode: 4, Stdout: resolvedLine, Stderr: "disconnected\n"}},
		{name: "signal", res: RunResult{Signaled: true, Err: errors.New("signal: killed"), Stdout: resolvedLine}},
		{name: "missing launched", res: RunResult{Stdout: resolvedLine}},
		{name: "corrupt phase 2", res: RunResult{Stdout: resolvedLine + "oops\n"}},
	}

	wantRef := &domain.LaunchedRef{Session: "session:S", Label: "task"}
	wantSuffix := " (the agent may have started in session session:S as task)"
	wantSteps := domain.MaybeStartedSteps("session:S", "task")

	for _, tc := range postCases {
		t.Run("post-resolved "+tc.name, func(t *testing.T) {
			t.Parallel()
			fr := &fakeRunner{runResults: []RunResult{tc.res}}
			_, err := NewRuntime(NewClient(fr)).Launch(ctx, spec)
			var ae *domain.AgentError
			if !errors.As(err, &ae) {
				t.Fatalf("expected *domain.AgentError, got %T: %v", err, err)
			}
			if ae.Code != domain.ErrRuntimeError {
				t.Fatalf("Code = %q, want RUNTIME_ERROR", ae.Code)
			}
			if ae.Launched == nil || *ae.Launched != *wantRef {
				t.Fatalf("Launched = %+v, want %+v", ae.Launched, wantRef)
			}
			if len(ae.Message) <= len(wantSuffix) || ae.Message[len(ae.Message)-len(wantSuffix):] != wantSuffix {
				t.Fatalf("Message = %q, want suffix %q", ae.Message, wantSuffix)
			}
			if !reflect.DeepEqual(ae.Steps, wantSteps) {
				t.Fatalf("Steps = %+v, want %+v", ae.Steps, wantSteps)
			}
		})
	}
}

func TestRuntime_ReadCloseWatchErrorMapping(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Read: exit 3 -> Gone=true (no error); {"gone":true} -> Gone=true; exit 4 -> RUNTIME_UNAVAILABLE; exit 1 -> RUNTIME_ERROR.
	fr := &fakeRunner{runResults: []RunResult{
		{ExitCode: 3, Stderr: "gone\n"},
		{Stdout: `{"gone":true}`},
		{ExitCode: 4, Stderr: "down\n"},
		{ExitCode: 1, Stderr: "err\n"},
	}}
	rt := NewRuntime(NewClient(fr))

	r1, err := rt.Read(ctx, "block:B")
	if err != nil || !r1.Gone {
		t.Fatalf("Read exit 3 = (%+v, %v), want Gone=true", r1, err)
	}
	r2, err := rt.Read(ctx, "block:B")
	if err != nil || !r2.Gone {
		t.Fatalf("Read gone json = (%+v, %v), want Gone=true", r2, err)
	}
	_, err = rt.Read(ctx, "block:B")
	var ae *domain.AgentError
	if !errors.As(err, &ae) || ae.Code != domain.ErrRuntimeUnavailable || !reflect.DeepEqual(ae.Steps, domain.RuntimeUnavailableSteps()) {
		t.Fatalf("Read exit 4 = %+v, want RUNTIME_UNAVAILABLE", ae)
	}
	_, err = rt.Read(ctx, "block:B")
	if !errors.As(err, &ae) || ae.Code != domain.ErrRuntimeError {
		t.Fatalf("Read exit 1 = %+v, want RUNTIME_ERROR", ae)
	}

	// Close: exit 3 -> gone=true, nil; exit 4 -> RUNTIME_UNAVAILABLE.
	fr = &fakeRunner{runResults: []RunResult{
		{ExitCode: 3, Stderr: "gone\n"},
		{ExitCode: 4, Stderr: "down\n"},
	}}
	rt = NewRuntime(NewClient(fr))
	gone, err := rt.Close(ctx, "block:B")
	if err != nil || !gone {
		t.Fatalf("Close exit 3 = (%v, %v), want (true, nil)", gone, err)
	}
	_, err = rt.Close(ctx, "block:B")
	if !errors.As(err, &ae) || ae.Code != domain.ErrRuntimeUnavailable {
		t.Fatalf("Close exit 4 = %+v, want RUNTIME_UNAVAILABLE", ae)
	}

	// Watch: exit 3 -> NOT_FOUND, exit 4 -> RUNTIME_UNAVAILABLE.
	fp3 := newStaticFakeProcess("", "gone\n", 3)
	fp4 := newStaticFakeProcess("", "down\n", 4)
	fr = &fakeRunner{startResults: []fakeStartResult{{proc: fp3}, {proc: fp4}}}
	rt = NewRuntime(NewClient(fr))

	s3, err := rt.Watch(ctx, "block:B")
	if err != nil {
		t.Fatalf("Watch start failed: %v", err)
	}
	_, _, err = s3.Next(ctx)
	_ = s3.Close()
	if !errors.As(err, &ae) || ae.Code != domain.ErrNotFound {
		t.Fatalf("Watch exit 3 = %+v, want NOT_FOUND", ae)
	}

	s4, err := rt.Watch(ctx, "block:B")
	if err != nil {
		t.Fatalf("Watch start failed: %v", err)
	}
	_, _, err = s4.Next(ctx)
	_ = s4.Close()
	if !errors.As(err, &ae) || ae.Code != domain.ErrRuntimeUnavailable {
		t.Fatalf("Watch exit 4 = %+v, want RUNTIME_UNAVAILABLE", ae)
	}

	// TypeText / SubmitText: exit 3 -> NOT_FOUND (TypeText carries exact spec not-found message).
	fr = &fakeRunner{runResults: []RunResult{{ExitCode: 3}, {ExitCode: 3}}}
	rt = NewRuntime(NewClient(fr))
	if err := rt.TypeText(ctx, "block:B", "hi"); !errors.As(err, &ae) || ae.Code != domain.ErrNotFound ||
		ae.Message != "No agent block:B: its block is closed or the id is wrong." {
		t.Fatalf("TypeText exit 3 = %+v, want NOT_FOUND with spec message", err)
	}
	if err := rt.SubmitText(ctx, "block:B", "hi"); !errors.As(err, &ae) || ae.Code != domain.ErrNotFound {
		t.Fatalf("SubmitText exit 3 = %+v, want NOT_FOUND", err)
	}
}
