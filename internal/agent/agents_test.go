package agent

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/vaduc079/local-agent-kit/internal/agent/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

type stubHarness struct {
	name domain.Harness
}

func (h stubHarness) Name() domain.Harness { return h.name }
func (h stubHarness) BuildArgv(spec HarnessSpec) []string {
	argv := []string{string(h.name), spec.Model}
	if spec.Effort != nil {
		argv = append(argv, *spec.Effort)
	}
	return append(argv, spec.Prompt)
}

type fakeRuntime struct {
	launchFn     func(ctx context.Context, spec LaunchSpec) (domain.RuntimeInfo, error)
	readFn       func(ctx context.Context, id string) (ReadResult, error)
	typeTextFn   func(ctx context.Context, id, text string) error
	submitTextFn func(ctx context.Context, id, text string) error
	closeFn      func(ctx context.Context, id string) (bool, error)
	watchFn      func(ctx context.Context, id string) (WatchStream, error)

	calls []string
}

func (f *fakeRuntime) Launch(ctx context.Context, spec LaunchSpec) (domain.RuntimeInfo, error) {
	f.calls = append(f.calls, "launch")
	return f.launchFn(ctx, spec)
}
func (f *fakeRuntime) Read(ctx context.Context, id string) (ReadResult, error) {
	f.calls = append(f.calls, "read")
	return f.readFn(ctx, id)
}
func (f *fakeRuntime) TypeText(ctx context.Context, id, text string) error {
	f.calls = append(f.calls, "typeText")
	return f.typeTextFn(ctx, id, text)
}
func (f *fakeRuntime) SubmitText(ctx context.Context, id, text string) error {
	f.calls = append(f.calls, "submitText")
	return f.submitTextFn(ctx, id, text)
}
func (f *fakeRuntime) Close(ctx context.Context, id string) (bool, error) {
	f.calls = append(f.calls, "close")
	return f.closeFn(ctx, id)
}
func (f *fakeRuntime) Watch(ctx context.Context, id string) (WatchStream, error) {
	f.calls = append(f.calls, "watch")
	return f.watchFn(ctx, id)
}

func strPtr(s string) *string { return &s }
func intPtr(n int) *int       { return &n }

func TestDetectRuntime(t *testing.T) {
	id, err := DetectRuntime(func(k string) string {
		if k == "REX_BLOCK" {
			return "block:1"
		}
		return ""
	})
	if err != nil || id != "block:1" {
		t.Fatalf("got (%q, %v), want (block:1, nil)", id, err)
	}

	for _, getenv := range []func(string) string{
		nil,
		func(string) string { return "" },
	} {
		_, err := DetectRuntime(getenv)
		var ae *domain.AgentError
		if !errors.As(err, &ae) || ae.Code != domain.ErrRuntimeNotDetected || len(ae.Steps) != 0 {
			t.Errorf("got err = %v, want RUNTIME_NOT_DETECTED with empty steps", err)
		}
	}
}

func TestServiceNewSendInspectClose(t *testing.T) {
	nowTime := time.Date(2026, 11, 28, 1, 15, 2, 120_000_000, time.UTC)
	const nowStr = "2026-11-28T01:15:02.120000Z"
	const after5sStr = "2026-11-28T01:15:07.120000Z"
	const earlier = "2026-11-28T01:10:00.000000Z"
	at := domain.RuntimeInfo{Name: "rex", Session: "session:S", Window: "window:W", Block: "block:B"}

	newSvc := func(rt *fakeRuntime, clk *shared.FakeClock) *Service {
		return NewService(
			rt,
			[]Harness{
				stubHarness{domain.HarnessClaude},
				stubHarness{domain.HarnessCodex},
				stubHarness{domain.HarnessPi},
				stubHarness{domain.HarnessAgy},
			},
			clk,
			func() (string, error) { return "/default/cwd", nil },
		)
	}

	t.Run("New reads clock before Launch and defaults label and cwd", func(t *testing.T) {
		clk := shared.NewFakeClock(nowTime)
		var gotSpec LaunchSpec
		rt := &fakeRuntime{
			launchFn: func(_ context.Context, spec LaunchSpec) (domain.RuntimeInfo, error) {
				gotSpec = spec
				clk.Advance(5 * time.Second)
				return at, nil
			},
		}
		res, err := newSvc(rt, clk).New(context.Background(), "block:C", domain.NewInput{
			Harness: domain.HarnessPi,
			Model:   "m",
			Effort:  strPtr("high"),
			Prompt:  "hello",
		})
		if err != nil {
			t.Fatalf("New: %v", err)
		}
		if gotSpec.CallerID != "block:C" || gotSpec.Cwd != "/default/cwd" || gotSpec.Label != "pi" {
			t.Errorf("gotSpec = %+v", gotSpec)
		}
		if !slices.Equal(gotSpec.Argv, []string{"pi", "m", "high", "hello"}) {
			t.Errorf("argv = %v", gotSpec.Argv)
		}
		if res.ID != "block:B" || res.Since != nowStr {
			t.Errorf("res = %+v, want ID=block:B Since=%s", res, nowStr)
		}
		if len(res.Steps) != 1 || res.Steps[0].Verb != domain.VerbWait || *res.Steps[0].Since != nowStr {
			t.Errorf("steps = %+v", res.Steps)
		}
	})

	t.Run("Send without submit skips Read and reads clock before TypeText", func(t *testing.T) {
		clk := shared.NewFakeClock(nowTime)
		rt := &fakeRuntime{
			typeTextFn: func(_ context.Context, id, text string) error {
				clk.Advance(5 * time.Second)
				if id != "block:B" || text != "1" {
					t.Errorf("TypeText(%q, %q)", id, text)
				}
				return nil
			},
		}
		res, err := newSvc(rt, clk).Send(context.Background(), domain.SendInput{ID: "block:B", Text: "1", Submit: false})
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		if !slices.Equal(rt.calls, []string{"typeText"}) {
			t.Errorf("calls = %v, want [typeText]", rt.calls)
		}
		if res.Since != nowStr {
			t.Errorf("Since = %q, want %q", res.Since, nowStr)
		}
	})

	t.Run("Send with submit checks Read, reads clock after Read, and submits", func(t *testing.T) {
		clk := shared.NewFakeClock(nowTime)
		rt := &fakeRuntime{
			readFn: func(_ context.Context, id string) (ReadResult, error) {
				clk.Advance(5 * time.Second)
				return ReadResult{
					Location: at,
					Snapshot: shared.RexSnapshot{
						Records: []shared.RexRecord{{State: "working", UpdatedAt: earlier}},
						Child:   map[string]any{"pid": 1},
					},
				}, nil
			},
			submitTextFn: func(_ context.Context, id, text string) error {
				if text != "-n hi" {
					t.Errorf("text = %q", text)
				}
				return nil
			},
		}
		res, err := newSvc(rt, clk).Send(context.Background(), domain.SendInput{ID: "block:B", Text: "-n hi", Submit: true})
		if err != nil {
			t.Fatalf("Send submit: %v", err)
		}
		if !slices.Equal(rt.calls, []string{"read", "submitText"}) {
			t.Errorf("calls = %v", rt.calls)
		}
		if res.Since != after5sStr {
			t.Errorf("Since = %q, want %q", res.Since, after5sStr)
		}
	})

	t.Run("Send with submit refuses blocked and exited before SubmitText", func(t *testing.T) {
		clk := shared.NewFakeClock(nowTime)
		rtBlocked := &fakeRuntime{
			readFn: func(_ context.Context, _ string) (ReadResult, error) {
				return ReadResult{
					Location: at,
					Snapshot: shared.RexSnapshot{
						Records: []shared.RexRecord{{State: "blocked", Kind: strPtr("permission"), UpdatedAt: earlier}},
						Child:   map[string]any{"pid": 1},
					},
				}, nil
			},
		}
		_, err := newSvc(rtBlocked, clk).Send(context.Background(), domain.SendInput{ID: "block:B", Text: "hi", Submit: true})
		var ae *domain.AgentError
		if !errors.As(err, &ae) || ae.Code != domain.ErrBlocked {
			t.Fatalf("blocked err = %v, want BLOCKED", err)
		}
		if len(ae.Steps) != 2 || ae.Steps[0].Verb != domain.VerbSend || ae.Steps[1].Verb != domain.VerbWait || *ae.Steps[1].Since != earlier {
			t.Errorf("blocked steps = %+v", ae.Steps)
		}
		if slices.Contains(rtBlocked.calls, "submitText") {
			t.Error("submitText must not be called when blocked")
		}

		rtExited := &fakeRuntime{
			readFn: func(_ context.Context, _ string) (ReadResult, error) {
				return ReadResult{
					Location: at,
					Snapshot: shared.RexSnapshot{
						Child:    nil,
						LastExit: &shared.RexLastExit{ExitCode: intPtr(3)},
					},
				}, nil
			},
		}
		_, err = newSvc(rtExited, clk).Send(context.Background(), domain.SendInput{ID: "block:B", Text: "hi", Submit: true})
		if !errors.As(err, &ae) || ae.Code != domain.ErrNotLive || len(ae.Steps) != 1 || ae.Steps[0].Verb != domain.VerbClose {
			t.Fatalf("exited err = %v", err)
		}
	})

	t.Run("Send with submit wraps SubmitText failure as SEND_UNCERTAIN", func(t *testing.T) {
		clk := shared.NewFakeClock(nowTime)
		rt := &fakeRuntime{
			readFn: func(_ context.Context, _ string) (ReadResult, error) {
				return ReadResult{Location: at, Snapshot: shared.RexSnapshot{Child: map[string]any{"pid": 1}}}, nil
			},
			submitTextFn: func(_ context.Context, _, _ string) error {
				return domain.NewError(domain.ErrRuntimeError, "rex send failed")
			},
		}
		_, err := newSvc(rt, clk).Send(context.Background(), domain.SendInput{ID: "block:B", Text: "hi", Submit: true})
		var ae *domain.AgentError
		if !errors.As(err, &ae) || ae.Code != domain.ErrSendUncertain || !strings.Contains(ae.Message, "rex send failed") {
			t.Fatalf("got err = %v", err)
		}
		if len(ae.Steps) != 2 || ae.Steps[1].Verb != domain.VerbInspect {
			t.Errorf("steps = %+v", ae.Steps)
		}
	})

	t.Run("Inspect reads clock before Read and forwards app/msg/state", func(t *testing.T) {
		clk := shared.NewFakeClock(nowTime)
		rt := &fakeRuntime{
			readFn: func(_ context.Context, _ string) (ReadResult, error) {
				clk.Advance(5 * time.Second)
				return ReadResult{
					Location: at,
					Snapshot: shared.RexSnapshot{
						Records: []shared.RexRecord{{State: "working", UpdatedAt: earlier, App: strPtr("pi"), Msg: strPtr("busy")}},
						Child:   map[string]any{"pid": 1},
					},
				}, nil
			},
		}
		res, err := newSvc(rt, clk).Inspect(context.Background(), domain.InspectInput{ID: "block:B"})
		if err != nil {
			t.Fatalf("Inspect: %v", err)
		}
		if res.State != domain.StateWorking || *res.StateAt != earlier || *res.App != "pi" || *res.Msg != "busy" {
			t.Fatalf("res = %+v", res)
		}
		if len(res.Steps) != 1 || *res.Steps[0].Since != nowStr {
			t.Errorf("working inspect step should use readAt=%s, got %+v", nowStr, res.Steps)
		}
	})

	t.Run("Close gone returns NOT_FOUND with same message as Inspect gone; ToOutput never marshals null hints", func(t *testing.T) {
		clk := shared.NewFakeClock(nowTime)
		rt := &fakeRuntime{
			readFn:  func(_ context.Context, _ string) (ReadResult, error) { return ReadResult{Gone: true}, nil },
			closeFn: func(_ context.Context, _ string) (bool, error) { return true, nil },
		}
		svc := newSvc(rt, clk)
		_, closeErr := svc.Close(context.Background(), domain.CloseInput{ID: "block:B"})
		_, inspectErr := svc.Inspect(context.Background(), domain.InspectInput{ID: "block:B"})
		var aeClose, aeInspect *domain.AgentError
		if !errors.As(closeErr, &aeClose) || !errors.As(inspectErr, &aeInspect) {
			t.Fatalf("expected AgentError: close=%v inspect=%v", closeErr, inspectErr)
		}
		if aeClose.Code != domain.ErrNotFound || aeClose.Message != aeInspect.Message {
			t.Errorf("close=%+v inspect=%+v", aeClose, aeInspect)
		}

		rt.closeFn = func(_ context.Context, _ string) (bool, error) { return false, nil }
		closeRes, err := svc.Close(context.Background(), domain.CloseInput{ID: "block:B"})
		if err != nil {
			t.Fatalf("Close: %v", err)
		}
		raw, err := json.Marshal(closeRes.ToOutput(nil))
		if err != nil {
			t.Fatalf("marshal CloseOutput: %v", err)
		}
		if string(raw) != `{"id":"block:B","hints":[]}` {
			t.Errorf("CloseOutput JSON = %s", raw)
		}
	})
}
