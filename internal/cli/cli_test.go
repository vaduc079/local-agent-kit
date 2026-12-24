package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/vaduc079/local-agent-kit/internal/agent"
	agentdomain "github.com/vaduc079/local-agent-kit/internal/agent/domain"
	"github.com/vaduc079/local-agent-kit/internal/ext"
	"github.com/vaduc079/local-agent-kit/internal/mr"
	mrdomain "github.com/vaduc079/local-agent-kit/internal/mr/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

type fakeHarness struct{ name agentdomain.Harness }

func (h fakeHarness) Name() agentdomain.Harness { return h.name }
func (h fakeHarness) BuildArgv(spec agent.HarnessSpec) []string {
	return []string{string(h.name), "--model", spec.Model, "--", spec.Prompt}
}

type fakeStream struct {
	obs    []shared.Observation
	idx    int
	block  bool
	closed bool
}

func (s *fakeStream) Next(ctx context.Context) (shared.Observation, bool, error) {
	if s.idx < len(s.obs) {
		o := s.obs[s.idx]
		s.idx++
		return o, true, nil
	}
	if s.block {
		<-ctx.Done()
		return shared.Observation{}, false, ctx.Err()
	}
	return shared.Observation{}, false, nil
}

func (s *fakeStream) Close() error {
	s.closed = true
	return nil
}

type fakeRuntime struct {
	launchSpec agent.LaunchSpec
	launchInfo agentdomain.RuntimeInfo
	launchErr  error

	readRes agent.ReadResult
	readErr error

	typedID    string
	typedText  string
	typeErr    error
	submitID   string
	submitText string
	submitErr  error

	closeGone bool
	closeErr  error

	watchStream agent.WatchStream
	watchErr    error
}

func (r *fakeRuntime) Launch(_ context.Context, spec agent.LaunchSpec) (agentdomain.RuntimeInfo, error) {
	r.launchSpec = spec
	return r.launchInfo, r.launchErr
}
func (r *fakeRuntime) Read(_ context.Context, _ string) (agent.ReadResult, error) {
	return r.readRes, r.readErr
}
func (r *fakeRuntime) TypeText(_ context.Context, id, text string) error {
	r.typedID, r.typedText = id, text
	return r.typeErr
}
func (r *fakeRuntime) SubmitText(_ context.Context, id, text string) error {
	r.submitID, r.submitText = id, text
	return r.submitErr
}
func (r *fakeRuntime) Close(_ context.Context, _ string) (bool, error) {
	return r.closeGone, r.closeErr
}
func (r *fakeRuntime) Watch(_ context.Context, _ string) (agent.WatchStream, error) {
	return r.watchStream, r.watchErr
}

type fakeForge struct {
	snap *mrdomain.MrSnapshot
	err  error
}

func (f *fakeForge) Read(_ context.Context, _ mrdomain.MrRef, _ mr.ReadOptions) (*mrdomain.MrSnapshot, error) {
	return f.snap, f.err
}

type errReader struct {
	called bool
	err    error
}

func (r *errReader) Read(_ []byte) (int, error) {
	r.called = true
	return 0, r.err
}

type harnessEnv struct {
	app    *App
	clk    *shared.FakeClock
	rt     *fakeRuntime
	fg     *fakeForge
	stdout *bytes.Buffer
	stderr *bytes.Buffer
}

func newTestApp(env map[string]string, stdin *strings.Reader, rt *fakeRuntime, fg *fakeForge) *harnessEnv {
	clk := shared.NewFakeClock(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC))
	if rt == nil {
		rt = &fakeRuntime{}
	}
	if fg == nil {
		fg = &fakeForge{}
	}
	agents := agent.NewService(rt, []agent.Harness{
		fakeHarness{name: agentdomain.HarnessClaude},
		fakeHarness{name: agentdomain.HarnessCodex},
		fakeHarness{name: agentdomain.HarnessPi},
		fakeHarness{name: agentdomain.HarnessAgy},
	}, clk, func() (string, error) { return "/work", nil })
	mrs := mr.NewService(fg, clk)

	var stdout, stderr bytes.Buffer
	cfg := Config{
		Version: "0.0.0",
		Env:     func(k string) string { return env[k] },
		Stdout:  &stdout,
		Stderr:  &stderr,
		Agents:  agents,
		MRs:     mrs,
		ExtDiscover: func() []ext.Extension {
			return nil
		},
		ExtExec: func(string, []string) (bool, error) {
			return false, nil
		},
	}
	if stdin != nil {
		cfg.Stdin = stdin
	} else {
		cfg.Stdin = strings.NewReader("")
	}
	return &harnessEnv{
		app:    NewApp(cfg),
		clk:    clk,
		rt:     rt,
		fg:     fg,
		stdout: &stdout,
		stderr: &stderr,
	}
}

func decodeJSON(t *testing.T, raw string) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(raw)), &m); err != nil {
		t.Fatalf("invalid JSON %q: %v", raw, err)
	}
	return m
}

func TestGlobalHelpVersionAndUnknownFlags(t *testing.T) {
	t.Run("bare help lists extensions", func(t *testing.T) {
		h := newTestApp(nil, nil, nil, nil)
		h.app.extDiscover = func() []ext.Extension {
			return []ext.Extension{{Name: "browser", Description: "Control browser"}}
		}
		code := h.app.Run(context.Background(), nil)
		if code != 0 || h.stderr.Len() != 0 {
			t.Fatalf("code=%d stderr=%q", code, h.stderr.String())
		}
		if !strings.Contains(h.stdout.String(), "browser") || !strings.Contains(h.stdout.String(), "Control browser") {
			t.Fatalf("help missing extension: %s", h.stdout.String())
		}
	})

	t.Run("version", func(t *testing.T) {
		h := newTestApp(nil, nil, nil, nil)
		code := h.app.Run(context.Background(), []string{"--version"})
		if code != 0 || h.stdout.String() != "0.0.0\n" || h.stderr.Len() != 0 {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
		}
	})

	for _, badFlag := range []string{"--wizard", "--completions", "--unknown"} {
		t.Run("reject "+badFlag, func(t *testing.T) {
			h := newTestApp(nil, nil, nil, nil)
			code := h.app.Run(context.Background(), []string{badFlag})
			if code != 2 || h.stdout.Len() != 0 {
				t.Fatalf("code=%d stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
			}
			errObj := decodeJSON(t, h.stderr.String())
			if errObj["code"] != "INVALID_ARGUMENT" {
				t.Fatalf("error = %v", errObj)
			}
		})
	}
}

func TestAgentNewCwdResolutionAndErrors(t *testing.T) {
	rt := &fakeRuntime{
		launchInfo: agentdomain.RuntimeInfo{Name: "rex", Session: "s1", Window: "w1", Block: "b1"},
	}
	h := newTestApp(map[string]string{"REX_BLOCK": "caller"}, nil, rt, nil)

	code := h.app.Run(context.Background(), []string{
		"agent", "new", "--harness", "claude", "--model", "sonnet", "--cwd", "sub/dir", "--", "-dash-prompt",
	})
	if code != 0 || h.stderr.Len() != 0 {
		t.Fatalf("code=%d stderr=%q", code, h.stderr.String())
	}
	wantCwd, _ := filepath.Abs("sub/dir")
	if rt.launchSpec.Cwd != wantCwd {
		t.Fatalf("cwd = %q, want %q", rt.launchSpec.Cwd, wantCwd)
	}
	if rt.launchSpec.Argv[len(rt.launchSpec.Argv)-1] != "-dash-prompt" {
		t.Fatalf("argv = %v", rt.launchSpec.Argv)
	}

	// Reject label starting with '-'
	h2 := newTestApp(map[string]string{"REX_BLOCK": "caller"}, nil, rt, nil)
	code = h2.app.Run(context.Background(), []string{
		"agent", "new", "--harness", "claude", "--model", "sonnet", "--label=-bad", "--", "hi",
	})
	if code != 2 {
		t.Fatalf("code = %d, want 2 (stderr=%s)", code, h2.stderr.String())
	}

	// Runtime unavailable -> exit 4
	rtUnavail := &fakeRuntime{
		launchErr: agentdomain.NewError(agentdomain.ErrRuntimeUnavailable, "rex unreachable", agentdomain.RuntimeUnavailableSteps()...),
	}
	h3 := newTestApp(map[string]string{"REX_BLOCK": "caller"}, nil, rtUnavail, nil)
	code = h3.app.Run(context.Background(), []string{
		"agent", "new", "--harness", "claude", "--model", "sonnet", "--", "hi",
	})
	if code != 4 {
		t.Fatalf("code = %d, want 4", code)
	}
}

func TestAgentSendDetectRuntimeBeforeStdinAndTrailingNewline(t *testing.T) {
	t.Run("detect runtime before reading stdin", func(t *testing.T) {
		h := newTestApp(map[string]string{}, nil, nil, nil)
		er := &errReader{err: errors.New("should not read")}
		h.app.stdin = er

		code := h.app.Run(context.Background(), []string{"agent", "send", "block-1"})
		if code != 1 {
			t.Fatalf("code = %d, want 1 (stderr=%s)", code, h.stderr.String())
		}
		if er.called {
			t.Fatal("stdin was read before DetectRuntime")
		}
		errObj := decodeJSON(t, h.stderr.String())
		if errObj["code"] != "RUNTIME_NOT_DETECTED" {
			t.Fatalf("code = %v, want RUNTIME_NOT_DETECTED", errObj["code"])
		}
	})

	t.Run("stdin drops exactly one trailing newline", func(t *testing.T) {
		rt := &fakeRuntime{}
		h := newTestApp(map[string]string{"REX_BLOCK": "caller"}, strings.NewReader("line1\n\n"), rt, nil)
		code := h.app.Run(context.Background(), []string{"agent", "send", "block-1"})
		if code != 0 {
			t.Fatalf("code=%d stderr=%s", code, h.stderr.String())
		}
		if rt.typedText != "line1\n" {
			t.Fatalf("typedText = %q, want %q", rt.typedText, "line1\n")
		}
	})

	t.Run("stdin read error -> INVALID_ARGUMENT exit 2", func(t *testing.T) {
		h := newTestApp(map[string]string{"REX_BLOCK": "caller"}, nil, nil, nil)
		h.app.stdin = &errReader{err: errors.New("broken pipe")}
		code := h.app.Run(context.Background(), []string{"agent", "send", "block-1"})
		if code != 2 {
			t.Fatalf("code=%d want 2", code)
		}
		errObj := decodeJSON(t, h.stderr.String())
		if errObj["code"] != "INVALID_ARGUMENT" || !strings.Contains(errObj["message"].(string), "Could not read stdin:") {
			t.Fatalf("err = %v", errObj)
		}
	})

	t.Run("submit blocked prints CLI hints unescaped", func(t *testing.T) {
		kind := "question"
		rt := &fakeRuntime{
			readRes: agent.ReadResult{
				Location: agentdomain.RuntimeInfo{Name: "rex", Session: "s1", Window: "w1", Block: "b1"},
				Snapshot: shared.RexSnapshot{
					Records: []shared.RexRecord{{State: "blocked", Kind: &kind, UpdatedAt: "2026-12-01T10:00:00.000000Z"}},
				},
			},
		}
		h := newTestApp(map[string]string{"REX_BLOCK": "caller"}, nil, rt, nil)
		code := h.app.Run(context.Background(), []string{"agent", "send", "--submit", "b1", "--", "hello"})
		if code != 1 || h.stdout.Len() != 0 {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
		}
		if strings.Contains(h.stderr.String(), `\u003c`) {
			t.Fatalf("stderr HTML-escaped <text>: %s", h.stderr.String())
		}
		errObj := decodeJSON(t, h.stderr.String())
		if errObj["code"] != "BLOCKED" {
			t.Fatalf("err = %v", errObj)
		}
		hints := errObj["hints"].([]any)
		if len(hints) < 2 || hints[1] != "lak agent send b1 -- <text>" {
			t.Fatalf("hints = %v", hints)
		}
	})
}

func TestAgentWaitTimeoutStdoutExit3(t *testing.T) {
	stream := &fakeStream{
		obs: []shared.Observation{
			{
				Type: shared.ObsSnapshot,
				Records: []shared.RexRecord{
					{State: "working", UpdatedAt: "2026-12-01T10:00:00.000000Z"},
				},
			},
		},
		block: true,
	}
	rt := &fakeRuntime{watchStream: stream}
	h := newTestApp(map[string]string{"REX_BLOCK": "caller"}, nil, rt, nil)

	go func() {
		if h.clk.WaitForWaiters(1, time.Second) {
			h.clk.Advance(2 * time.Second)
		}
	}()

	code := h.app.Run(context.Background(), []string{"agent", "wait", "b1", "--timeout", "1s"})
	if code != 3 {
		t.Fatalf("code = %d, want 3 (stdout=%q stderr=%q)", code, h.stdout.String(), h.stderr.String())
	}
	if h.stderr.Len() != 0 {
		t.Fatalf("stderr should be empty on wait timeout, got %q", h.stderr.String())
	}
	out := decodeJSON(t, h.stdout.String())
	if out["status"] != "timed_out" || out["state"] != "working" {
		t.Fatalf("unexpected wait timeout output: %v", out)
	}
}

func TestMRCommandsAliasAndWatchTimeoutExit3(t *testing.T) {
	snap := &mrdomain.MrSnapshot{
		Forge:               mrdomain.ForgeGitLab,
		Username:            "alice",
		State:               mrdomain.StateOpen,
		Head:                "sha1",
		DetailedMergeStatus: "mergeable",
		ProjectHasCI:        false,
		Reviews:             mrdomain.Reviews{Approved: true, ApprovedBy: []string{"bob"}, ChangesRequestedBy: []string{}},
	}

	t.Run("merge-request alias inspect works without REX_BLOCK", func(t *testing.T) {
		h := newTestApp(map[string]string{}, nil, nil, &fakeForge{snap: snap})
		code := h.app.Run(context.Background(), []string{
			"merge-request", "inspect", "https://gitlab.com/g/p/-/merge_requests/42",
		})
		if code != 0 || h.stderr.Len() != 0 {
			t.Fatalf("code=%d stderr=%q", code, h.stderr.String())
		}
		out := decodeJSON(t, h.stdout.String())
		if out["head"] != "sha1" {
			t.Fatalf("out = %v", out)
		}
	})

	t.Run("pr and pull-request aliases inspect GitHub PR without REX_BLOCK", func(t *testing.T) {
		for _, alias := range []string{"mr", "pr", "pull-request"} {
			h := newTestApp(map[string]string{}, nil, nil, &fakeForge{snap: snap})
			code := h.app.Run(context.Background(), []string{
				alias, "inspect", "https://github.com/octocat/hello-world/pull/42",
			})
			if code != 0 || h.stderr.Len() != 0 {
				t.Fatalf("alias=%s code=%d stderr=%q", alias, code, h.stderr.String())
			}
			out := decodeJSON(t, h.stdout.String())
			if out["head"] != "sha1" || out["url"] != "https://github.com/octocat/hello-world/pull/42" {
				t.Fatalf("alias=%s out = %v", alias, out)
			}
		}
	})

	t.Run("mr watch timeout writes JSON to stdout and exits 3", func(t *testing.T) {
		h := newTestApp(map[string]string{}, nil, nil, &fakeForge{snap: snap})
		go func() {
			if h.clk.WaitForWaiters(2, time.Second) {
				h.clk.Advance(30 * time.Second)
			}
		}()

		code := h.app.Run(context.Background(), []string{
			"mr", "watch", "https://gitlab.com/g/p/-/merge_requests/42", "--timeout", "20s", "--interval", "10s",
		})
		if code != 3 || h.stderr.Len() != 0 {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
		}
		out := decodeJSON(t, h.stdout.String())
		if out["status"] != "timed_out" {
			t.Fatalf("out = %v", out)
		}
	})

	t.Run("mr watch rejects interval < 10s", func(t *testing.T) {
		h := newTestApp(map[string]string{}, nil, nil, &fakeForge{snap: snap})
		code := h.app.Run(context.Background(), []string{
			"mr", "watch", "https://gitlab.com/g/p/-/merge_requests/42", "--interval", "5s",
		})
		if code != 2 {
			t.Fatalf("code=%d want 2", code)
		}
	})

	t.Run("mr inspect FORGE_UNAVAILABLE exits 4", func(t *testing.T) {
		fg := &fakeForge{err: mrdomain.NewError(mrdomain.ErrForgeUnavailable, "not logged in")}
		h := newTestApp(map[string]string{}, nil, nil, fg)
		code := h.app.Run(context.Background(), []string{
			"mr", "inspect", "https://gitlab.com/g/p/-/merge_requests/42",
		})
		if code != 4 {
			t.Fatalf("code=%d want 4", code)
		}
	})
}

func TestTier2ExtensionDispatchAndMCP(t *testing.T) {
	t.Run("unknown command delegates to Tier 2 extension", func(t *testing.T) {
		h := newTestApp(nil, nil, nil, nil)
		var gotCmd string
		var gotArgs []string
		h.app.extExec = func(cmd string, args []string) (bool, error) {
			gotCmd, gotArgs = cmd, args
			return true, nil
		}
		code := h.app.Run(context.Background(), []string{"browser", "open", "https://example.com"})
		if code != 0 || gotCmd != "browser" || len(gotArgs) != 2 {
			t.Fatalf("code=%d cmd=%q args=%v", code, gotCmd, gotArgs)
		}
	})

	t.Run("unknown command without extension exits 2", func(t *testing.T) {
		h := newTestApp(nil, nil, nil, nil)
		code := h.app.Run(context.Background(), []string{"nonexistent"})
		if code != 2 {
			t.Fatalf("code=%d want 2", code)
		}
	})

	t.Run("mcp invokes ServeMCP without REX_BLOCK", func(t *testing.T) {
		h := newTestApp(map[string]string{}, nil, nil, nil)
		called := false
		h.app.serveMCP = func(context.Context) error {
			called = true
			return nil
		}
		code := h.app.Run(context.Background(), []string{"mcp"})
		if code != 0 || !called {
			t.Fatalf("code=%d called=%v", code, called)
		}
	})

	t.Run("mcp rejects unexpected args", func(t *testing.T) {
		h := newTestApp(nil, nil, nil, nil)
		code := h.app.Run(context.Background(), []string{"mcp", "--bad"})
		if code != 2 {
			t.Fatalf("code=%d want 2", code)
		}
	})
}

func TestAgentRemainingVerbsAndHelp(t *testing.T) {
	t.Run("bare agent and subcommand help work without REX_BLOCK", func(t *testing.T) {
		for _, args := range [][]string{
			{"agent"},
			{"agent", "--help"},
			{"agent", "new", "--help"},
			{"mr"},
			{"merge-request", "--help"},
		} {
			h := newTestApp(map[string]string{}, nil, nil, nil)
			code := h.app.Run(context.Background(), args)
			if code != 0 || h.stderr.Len() != 0 || h.stdout.Len() == 0 {
				t.Fatalf("args=%v code=%d stdout=%q stderr=%q", args, code, h.stdout.String(), h.stderr.String())
			}
		}
	})

	t.Run("agent inspect and close happy and NOT_FOUND", func(t *testing.T) {
		rt := &fakeRuntime{
			readRes: agent.ReadResult{
				Location: agentdomain.RuntimeInfo{Name: "rex", Session: "s1", Window: "w1", Block: "b1"},
				Snapshot: shared.RexSnapshot{
					Records: []shared.RexRecord{{State: "done", UpdatedAt: "2026-12-01T10:00:00.000000Z"}},
				},
			},
		}
		h := newTestApp(map[string]string{"REX_BLOCK": "caller"}, nil, rt, nil)
		if code := h.app.Run(context.Background(), []string{"agent", "inspect", "b1"}); code != 0 {
			t.Fatalf("inspect code=%d stderr=%s", code, h.stderr.String())
		}
		out := decodeJSON(t, h.stdout.String())
		if out["state"] != "done" {
			t.Fatalf("inspect out = %v", out)
		}

		hClose := newTestApp(map[string]string{"REX_BLOCK": "caller"}, nil, rt, nil)
		if code := hClose.app.Run(context.Background(), []string{"agent", "close", "b1"}); code != 0 {
			t.Fatalf("close code=%d stderr=%s", code, hClose.stderr.String())
		}

		rtGone := &fakeRuntime{readRes: agent.ReadResult{Gone: true}, closeGone: true}
		hGone := newTestApp(map[string]string{"REX_BLOCK": "caller"}, nil, rtGone, nil)
		if code := hGone.app.Run(context.Background(), []string{"agent", "inspect", "missing"}); code != 1 {
			t.Fatalf("inspect gone code=%d want 1", code)
		}
		if decodeJSON(t, hGone.stderr.String())["code"] != "NOT_FOUND" {
			t.Fatalf("stderr = %s", hGone.stderr.String())
		}

		hCloseGone := newTestApp(map[string]string{"REX_BLOCK": "caller"}, nil, rtGone, nil)
		if code := hCloseGone.app.Run(context.Background(), []string{"agent", "close", "missing"}); code != 1 {
			t.Fatalf("close gone code=%d want 1", code)
		}
	})

	t.Run("agent wait woke exit 0 and invalid since exit 2", func(t *testing.T) {
		stream := &fakeStream{
			obs: []shared.Observation{
				{
					Type: shared.ObsSnapshot,
					Records: []shared.RexRecord{
						{State: "done", UpdatedAt: "2026-12-01T10:00:01.000000Z"},
					},
				},
			},
		}
		h := newTestApp(map[string]string{"REX_BLOCK": "caller"}, nil, &fakeRuntime{watchStream: stream}, nil)
		code := h.app.Run(context.Background(), []string{"agent", "wait", "b1", "--since", "2026-12-01T10:00:00.000000Z"})
		if code != 0 || h.stderr.Len() != 0 {
			t.Fatalf("wait woke code=%d stderr=%q", code, h.stderr.String())
		}
		if decodeJSON(t, h.stdout.String())["status"] != "woke" {
			t.Fatalf("stdout = %s", h.stdout.String())
		}

		hBad := newTestApp(map[string]string{"REX_BLOCK": "caller"}, nil, nil, nil)
		if code := hBad.app.Run(context.Background(), []string{"agent", "wait", "b1", "--since", "not-a-timestamp"}); code != 2 {
			t.Fatalf("bad since code=%d want 2", code)
		}
	})

	t.Run("agent send empty stdin and crlf stripping", func(t *testing.T) {
		hEmpty := newTestApp(map[string]string{"REX_BLOCK": "caller"}, strings.NewReader("\n"), nil, nil)
		if code := hEmpty.app.Run(context.Background(), []string{"agent", "send", "b1"}); code != 2 {
			t.Fatalf("empty stdin code=%d want 2", code)
		}

		rt := &fakeRuntime{}
		hCRLF := newTestApp(map[string]string{"REX_BLOCK": "caller"}, strings.NewReader("yes\r\n"), rt, nil)
		if code := hCRLF.app.Run(context.Background(), []string{"agent", "send", "b1"}); code != 0 || rt.typedText != "yes" {
			t.Fatalf("crlf code=%d typed=%q", code, rt.typedText)
		}
	})

	t.Run("mr watch woke exit 0 and bad cursor exit 2", func(t *testing.T) {
		merged := &mrdomain.MrSnapshot{
			Username: "alice",
			State:    mrdomain.StateMerged,
			Head:     "sha2",
		}
		h := newTestApp(map[string]string{}, nil, nil, &fakeForge{snap: merged})
		code := h.app.Run(context.Background(), []string{
			"mr", "watch", "https://gitlab.com/g/p/-/merge_requests/42",
		})
		if code != 0 || h.stderr.Len() != 0 {
			t.Fatalf("mr watch woke code=%d stderr=%q", code, h.stderr.String())
		}
		if decodeJSON(t, h.stdout.String())["status"] != "woke" {
			t.Fatalf("stdout = %s", h.stdout.String())
		}

		hBad := newTestApp(map[string]string{}, nil, nil, &fakeForge{snap: merged})
		if code := hBad.app.Run(context.Background(), []string{
			"mr", "watch", "https://gitlab.com/g/p/-/merge_requests/42", "--since", "bad-cursor",
		}); code != 2 {
			t.Fatalf("bad cursor code=%d want 2", code)
		}
	})
}

func TestHasHelpFlagSkipsFlagValues(t *testing.T) {
	rt := &fakeRuntime{
		launchInfo: agentdomain.RuntimeInfo{Name: "rex", Session: "s1", Window: "w1", Block: "b1"},
	}

	t.Run("--label -h fails INVALID_ARGUMENT exit 2, not help exit 0", func(t *testing.T) {
		h := newTestApp(map[string]string{"REX_BLOCK": "caller"}, nil, rt, nil)
		code := h.app.Run(context.Background(), []string{
			"agent", "new", "--harness", "claude", "--model", "sonnet", "--label", "-h", "--", "hi",
		})
		if code != 2 || h.stdout.Len() != 0 {
			t.Fatalf("code=%d stdout=%q stderr=%q, want exit 2 INVALID_ARGUMENT", code, h.stdout.String(), h.stderr.String())
		}
		if decodeJSON(t, h.stderr.String())["code"] != "INVALID_ARGUMENT" {
			t.Fatalf("stderr = %s", h.stderr.String())
		}
	})

	t.Run("--model --help passes --help as model value, not help", func(t *testing.T) {
		h := newTestApp(map[string]string{"REX_BLOCK": "caller"}, nil, rt, nil)
		code := h.app.Run(context.Background(), []string{
			"agent", "new", "--harness", "claude", "--model", "--help", "--", "hi",
		})
		if code != 0 || h.stderr.Len() != 0 {
			t.Fatalf("code=%d stderr=%q", code, h.stderr.String())
		}
		if len(rt.launchSpec.Argv) < 3 || rt.launchSpec.Argv[2] != "--help" {
			t.Fatalf("argv = %v, want model --help", rt.launchSpec.Argv)
		}
	})

	t.Run("mr watch --timeout -h fails INVALID_ARGUMENT exit 2, not help", func(t *testing.T) {
		h := newTestApp(map[string]string{}, nil, nil, &fakeForge{})
		code := h.app.Run(context.Background(), []string{
			"mr", "watch", "https://gitlab.com/g/p/-/merge_requests/1", "--timeout", "-h",
		})
		if code != 2 || h.stdout.Len() != 0 {
			t.Fatalf("code=%d stdout=%q stderr=%q", code, h.stdout.String(), h.stderr.String())
		}
	})
}

func TestAgentSendStdinCancelableByContext(t *testing.T) {
	pr, pw := io.Pipe()
	defer pw.Close()
	defer pr.Close()

	h := newTestApp(map[string]string{"REX_BLOCK": "caller"}, nil, &fakeRuntime{}, nil)
	h.app.stdin = pr

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() {
		done <- h.app.Run(ctx, []string{"agent", "send", "b1"})
	}()

	cancel()
	select {
	case code := <-done:
		if code != 1 {
			t.Fatalf("code = %d, want 1 (stderr=%q)", code, h.stderr.String())
		}
	case <-time.After(time.Second):
		t.Fatal("agent send hung on stdin read after context cancellation")
	}
}

func TestAgentSyntaxErrorsBeforeDetectRuntime(t *testing.T) {
	// With REX_BLOCK unset:
	// - unknown flags / missing required flags or positionals -> INVALID_ARGUMENT (exit 2)
	// - valid syntax with bad domain values -> RUNTIME_NOT_DETECTED (exit 1)
	syntaxCases := [][]string{
		{"agent", "new", "--bogus"},
		{"agent", "new", "--harness", "claude"},
		{"agent", "send"},
		{"agent", "wait"},
		{"agent", "inspect"},
		{"agent", "close"},
	}
	for _, args := range syntaxCases {
		h := newTestApp(map[string]string{}, nil, nil, nil)
		code := h.app.Run(context.Background(), args)
		if code != 2 {
			t.Fatalf("args=%v code=%d want 2 (stderr=%s)", args, code, h.stderr.String())
		}
		if decodeJSON(t, h.stderr.String())["code"] != "INVALID_ARGUMENT" {
			t.Fatalf("args=%v stderr=%s", args, h.stderr.String())
		}
	}

	runtimeCases := [][]string{
		{"agent", "new", "--harness", "bogus", "--model", "m", "--", "hi"},
		{"agent", "wait", "b1", "--since", "not-a-timestamp"},
		{"agent", "inspect", "b1"},
		{"agent", "close", "b1"},
	}
	for _, args := range runtimeCases {
		h := newTestApp(map[string]string{}, nil, nil, nil)
		code := h.app.Run(context.Background(), args)
		if code != 1 {
			t.Fatalf("args=%v code=%d want 1 (stderr=%s)", args, code, h.stderr.String())
		}
		if decodeJSON(t, h.stderr.String())["code"] != "RUNTIME_NOT_DETECTED" {
			t.Fatalf("args=%v stderr=%s", args, h.stderr.String())
		}
	}
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func TestHelpColorFormatting(t *testing.T) {
	t.Run("non-TTY stdout emits zero ANSI sequences across all help commands", func(t *testing.T) {
		commands := [][]string{
			{"--help"},
			{"agent", "--help"},
			{"agent", "new", "--help"},
			{"agent", "send", "--help"},
			{"agent", "wait", "--help"},
			{"agent", "inspect", "--help"},
			{"agent", "close", "--help"},
			{"mr", "--help"},
			{"mr", "inspect", "--help"},
			{"mr", "watch", "--help"},
			{"mcp", "--help"},
		}
		for _, args := range commands {
			h := newTestApp(map[string]string{"TERM": "xterm-256color"}, nil, nil, nil)
			h.app.extDiscover = func() []ext.Extension {
				return []ext.Extension{
					{Name: "browser", Description: "Control browser"},
					{Name: "bare"},
				}
			}
			code := h.app.Run(context.Background(), args)
			if code != 0 || h.stderr.Len() != 0 {
				t.Fatalf("args=%v code=%d stderr=%q", args, code, h.stderr.String())
			}
			if strings.Contains(h.stdout.String(), "\x1b[") {
				t.Fatalf("args=%v emitted ANSI escapes on non-TTY: %q", args, h.stdout.String())
			}
		}
	})

	t.Run("colored help emits ANSI codes and preserves exact text when stripped", func(t *testing.T) {
		h := newTestApp(nil, nil, nil, nil)
		h.app.extDiscover = func() []ext.Extension {
			return []ext.Extension{
				{Name: "browser", Description: "Control browser"},
				{Name: "bare"},
			}
		}
		h.app.Run(context.Background(), []string{"--help"})
		rootPlain := h.stdout.String()

		samples := []string{
			rootPlain,
			agentHelp,
			agentNewHelp,
			agentSendHelp,
			agentWaitHelp,
			agentInspectHelp,
			agentCloseHelp,
			mrHelp,
			mrInspectHelp,
			mrWatchHelp,
			mcpHelp,
		}
		for i, plain := range samples {
			if got := formatHelp(plain, false); got != plain {
				t.Fatalf("sample %d: formatHelp(false) altered text", i)
			}
			colored := formatHelp(plain, true)
			if !strings.Contains(colored, "\x1b[") {
				t.Fatalf("sample %d: formatHelp(true) emitted no ANSI codes", i)
			}
			if stripped := ansiRe.ReplaceAllString(colored, ""); stripped != plain {
				t.Fatalf("sample %d: stripped colored help differs from plain:\ngot:  %q\nwant: %q", i, stripped, plain)
			}
			firstLine, _, _ := strings.Cut(colored, "\n")
			if strings.Contains(firstLine, "\x1b[") {
				t.Fatalf("sample %d: first description line should be plain, got %q", i, firstLine)
			}
		}
		coloredRoot := formatHelp(rootPlain, true)
		for _, hdr := range []string{"Usage:", "Commands:", "Extensions:", "Flags:"} {
			want := "\x1b[1m" + hdr + "\x1b[0m"
			if !strings.Contains(coloredRoot, want) {
				t.Fatalf("colored root help missing bold uncolored header %q", want)
			}
		}
	})

	t.Run("shouldUseColor respects TTY, NO_COLOR, and TERM=dumb", func(t *testing.T) {
		var buf bytes.Buffer
		if shouldUseColor(&buf, func(string) string { return "" }) {
			t.Fatal("bytes.Buffer should not use color")
		}

		tmpFile, err := os.CreateTemp(t.TempDir(), "not-tty-*")
		if err != nil {
			t.Fatalf("CreateTemp: %v", err)
		}
		defer tmpFile.Close()
		if shouldUseColor(tmpFile, func(string) string { return "" }) {
			t.Fatal("regular file should not use color")
		}

		// /dev/null is a character device (ModeCharDevice), so it exercises the env gates deterministically.
		devNull, err := os.OpenFile(os.DevNull, os.O_WRONLY, 0)
		if err != nil {
			t.Skipf("cannot open %s: %v", os.DevNull, err)
		}
		defer devNull.Close()

		if !shouldUseColor(devNull, func(k string) string {
			if k == "TERM" {
				return "xterm-256color"
			}
			return ""
		}) {
			t.Fatal("expected color enabled for char device with TERM=xterm-256color")
		}

		if shouldUseColor(devNull, func(k string) string {
			if k == "NO_COLOR" {
				return "1"
			}
			return ""
		}) {
			t.Fatal("NO_COLOR=1 must disable color")
		}

		if shouldUseColor(devNull, func(k string) string {
			if k == "TERM" {
				return "dumb"
			}
			return ""
		}) {
			t.Fatal("TERM=dumb must disable color")
		}
	})
}
