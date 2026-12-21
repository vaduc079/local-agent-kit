package rex

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/vaduc079/local-agent-kit/internal/shared"
)

type recordedCall struct {
	Kind  string // "run" or "start"
	Args  []string
	Stdin string
}

type fakeRunner struct {
	mu           sync.Mutex
	calls        []recordedCall
	runResults   []RunResult
	startResults []fakeStartResult
}

type fakeStartResult struct {
	proc Process
	err  error
}

func (f *fakeRunner) Run(_ context.Context, args []string, stdin string) RunResult {
	f.mu.Lock()
	defer f.mu.Unlock()
	copied := append([]string(nil), args...)
	f.calls = append(f.calls, recordedCall{Kind: "run", Args: copied, Stdin: stdin})
	if len(f.runResults) == 0 {
		return RunResult{}
	}
	res := f.runResults[0]
	f.runResults = f.runResults[1:]
	return res
}

func (f *fakeRunner) Start(_ context.Context, args []string) (Process, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	copied := append([]string(nil), args...)
	f.calls = append(f.calls, recordedCall{Kind: "start", Args: copied})
	if len(f.startResults) == 0 {
		return nil, errors.New("unexpected Start call")
	}
	res := f.startResults[0]
	f.startResults = f.startResults[1:]
	return res.proc, res.err
}

func (f *fakeRunner) spawnCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

func (f *fakeRunner) lastCall() recordedCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls[len(f.calls)-1]
}

// fakeProcess simulates a streaming wait-agent.lua subprocess with controllable pipe & exit.
type fakeProcess struct {
	pr       *io.PipeReader
	pw       *io.PipeWriter
	stderr   *BoundedBuffer
	exitCode int
	signaled bool
	waitErr  error
	killCh   chan struct{}
	killOnce sync.Once
	killed   bool
	waited   bool
	mu       sync.Mutex
}

func newStaticFakeProcess(stdout, stderr string, exitCode int) *fakeProcess {
	pr, pw := io.Pipe()
	sb := NewBoundedBuffer(DefaultStderrCap)
	_, _ = sb.Write([]byte(stderr))
	go func() {
		_, _ = io.WriteString(pw, stdout)
		_ = pw.Close()
	}()
	return &fakeProcess{
		pr:       pr,
		pw:       pw,
		stderr:   sb,
		exitCode: exitCode,
		killCh:   make(chan struct{}),
	}
}

func newHangingFakeProcess(initialStdout, stderr string) *fakeProcess {
	pr, pw := io.Pipe()
	sb := NewBoundedBuffer(DefaultStderrCap)
	_, _ = sb.Write([]byte(stderr))
	fp := &fakeProcess{
		pr:     pr,
		pw:     pw,
		stderr: sb,
		killCh: make(chan struct{}),
	}
	go func() {
		if initialStdout != "" {
			_, _ = io.WriteString(pw, initialStdout)
		}
		<-fp.killCh
		_ = pw.Close()
	}()
	return fp
}

func (p *fakeProcess) Stdout() io.ReadCloser { return p.pr }
func (p *fakeProcess) StderrTail() string    { return p.stderr.String() }

func (p *fakeProcess) Wait() (int, bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.waited = true
	return p.exitCode, p.signaled, p.waitErr
}

func (p *fakeProcess) Kill() error {
	p.killOnce.Do(func() {
		p.mu.Lock()
		p.killed = true
		p.mu.Unlock()
		close(p.killCh)
		_ = p.pw.Close()
	})
	return nil
}

func (p *fakeProcess) wasKilledAndWaited() (bool, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.killed, p.waited
}

func TestClient_Launch_SingleSpawnAnd2PhaseNDJSON(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	stdout := "{\"phase\":\"resolved\",\"session_id\":\"session:S\"}\n" +
		"{\"phase\":\"launched\",\"session_id\":\"session:S\",\"window_id\":\"window:W\",\"block_id\":\"block:N\"}\n"
	fr := &fakeRunner{runResults: []RunResult{{Stdout: stdout}}}
	client := NewClient(fr)

	out, err := client.Launch(ctx, LaunchInput{
		CallerID: "block:CALLER",
		Cwd:      "/work",
		Label:    "task",
		Argv:     []string{"pi", "--model", "-x"},
	})
	if err != nil {
		t.Fatalf("Launch failed: %v", err)
	}
	if out != (LaunchOutput{SessionID: "session:S", WindowID: "window:W", BlockID: "block:N"}) {
		t.Fatalf("got %+v", out)
	}
	if fr.spawnCount() != 1 {
		t.Fatalf("spawns = %d, want 1", fr.spawnCount())
	}

	call := fr.lastCall()
	wantHead := []string{"--autostart=false", "do", "-s", "block:CALLER", "-e", launchLua, "--args"}
	if !reflect.DeepEqual(call.Args[:len(wantHead)], wantHead) {
		t.Fatalf("argv head = %v, want %v", call.Args[:len(wantHead)], wantHead)
	}
	var gotArgs struct {
		Cwd   string   `json:"cwd"`
		Label string   `json:"label"`
		Argv  []string `json:"argv"`
	}
	if err := json.Unmarshal([]byte(call.Args[len(wantHead)]), &gotArgs); err != nil {
		t.Fatalf("unmarshal --args: %v", err)
	}
	if gotArgs.Cwd != "/work" || gotArgs.Label != "task" || !reflect.DeepEqual(gotArgs.Argv, []string{"pi", "--model", "-x"}) {
		t.Fatalf("unexpected --args: %+v", gotArgs)
	}
}

func TestClient_Launch_PreResolvedVsPostResolvedErrors(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cases := []struct {
		name            string
		res             RunResult
		wantKind        ErrorKind
		wantResolved    string
		wantMsgContains []string
	}{
		{
			name:            "pre-resolved exit 3 (caller gone)",
			res:             RunResult{ExitCode: 3, Stderr: "block not found\n"},
			wantKind:        KindNotFound,
			wantResolved:    "",
			wantMsgContains: []string{"rex exited 3: block not found"},
		},
		{
			name:            "pre-resolved exit 4 (rex unreachable)",
			res:             RunResult{ExitCode: 4, Stderr: "connect failed\n"},
			wantKind:        KindUnavailable,
			wantResolved:    "",
			wantMsgContains: []string{"rex exited 4: connect failed"},
		},
		{
			name:            "pre-resolved undecodable stdout",
			res:             RunResult{Stdout: "oops"},
			wantKind:        KindFailed,
			wantResolved:    "",
			wantMsgContains: []string{"undecodable launch.lua output", "stdout: oops"},
		},
		{
			name: "post-resolved exit 1 preserves resolved session and stdout/stderr",
			res: RunResult{
				ExitCode: 1,
				Stdout:   "{\"phase\":\"resolved\",\"session_id\":\"session:S\"}\n",
				Stderr:   "boom\n",
			},
			wantKind:        KindFailed,
			wantResolved:    "session:S",
			wantMsgContains: []string{"rex exited 1: boom", "session:S"},
		},
		{
			name: "post-resolved signal kill preserves resolved session and stdout",
			res: RunResult{
				Signaled: true,
				Err:      errors.New("signal: terminated"),
				Stdout:   "{\"phase\":\"resolved\",\"session_id\":\"session:S\"}\n",
			},
			wantKind:        KindFailed,
			wantResolved:    "session:S",
			wantMsgContains: []string{"signal: terminated", "session:S"},
		},
		{
			name: "post-resolved missing launched phase",
			res: RunResult{
				Stdout: "{\"phase\":\"resolved\",\"session_id\":\"session:S\"}\n",
			},
			wantKind:        KindFailed,
			wantResolved:    "session:S",
			wantMsgContains: []string{"undecodable launch.lua output", "missing launched phase"},
		},
		{
			name: "post-resolved garbage phase 2 line",
			res: RunResult{
				Stdout: "{\"phase\":\"resolved\",\"session_id\":\"session:S\"}\noops\n",
			},
			wantKind:        KindFailed,
			wantResolved:    "session:S",
			wantMsgContains: []string{"undecodable launch.lua output", "oops"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fr := &fakeRunner{runResults: []RunResult{tc.res}}
			_, err := NewClient(fr).Launch(ctx, LaunchInput{CallerID: "block:C", Cwd: "/work", Label: "task", Argv: []string{"pi"}})
			if err == nil {
				t.Fatal("expected error, got nil")
			}
			var le *LaunchError
			if !errors.As(err, &le) {
				t.Fatalf("expected *LaunchError, got %T: %v", err, err)
			}
			if le.Kind != tc.wantKind {
				t.Fatalf("Kind = %q, want %q", le.Kind, tc.wantKind)
			}
			if le.ResolvedSession != tc.wantResolved {
				t.Fatalf("ResolvedSession = %q, want %q", le.ResolvedSession, tc.wantResolved)
			}
			for _, sub := range tc.wantMsgContains {
				if !strings.Contains(le.Message, sub) {
					t.Fatalf("Message %q missing %q", le.Message, sub)
				}
			}
		})
	}
}

func TestClient_SendText_BracketedPasteLFOnly(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cases := []struct {
		name      string
		body      string
		wantStdin string
	}{
		{name: "plain text", body: "hello", wantStdin: "hello"},
		{name: "dash-leading text", body: "-n --flag", wantStdin: "-n --flag"},
		{name: "CR only is NOT pasted", body: "yes\r", wantStdin: "yes\r"},
		{name: "standalone CR is NOT pasted", body: "\r", wantStdin: "\r"},
		{name: "LF triggers bracketed paste", body: "one\ntwo", wantStdin: "\x1b[200~one\ntwo\x1b[201~"},
		{name: "CRLF triggers bracketed paste", body: "one\r\ntwo", wantStdin: "\x1b[200~one\r\ntwo\x1b[201~"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fr := &fakeRunner{runResults: []RunResult{{}}}
			if err := NewClient(fr).SendText(ctx, "block:B", tc.body); err != nil {
				t.Fatalf("SendText failed: %v", err)
			}
			if fr.spawnCount() != 1 {
				t.Fatalf("spawns = %d, want 1", fr.spawnCount())
			}
			call := fr.lastCall()
			wantArgs := []string{"--autostart=false", "send", "-s", "block:B", "-b", "block:B"}
			if !reflect.DeepEqual(call.Args, wantArgs) {
				t.Fatalf("argv = %v, want %v", call.Args, wantArgs)
			}
			if call.Stdin != tc.wantStdin {
				t.Fatalf("stdin = %q, want %q", call.Stdin, tc.wantStdin)
			}
		})
	}
}

func TestClient_SubmitText_RawStdin(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	fr := &fakeRunner{runResults: []RunResult{{}}}
	if err := NewClient(fr).SubmitText(ctx, "block:B", "-n one\ntwo"); err != nil {
		t.Fatalf("SubmitText failed: %v", err)
	}
	if fr.spawnCount() != 1 {
		t.Fatalf("spawns = %d, want 1", fr.spawnCount())
	}
	call := fr.lastCall()
	wantArgs := []string{"--autostart=false", "send", "--submit", "-s", "block:B", "-b", "block:B"}
	if !reflect.DeepEqual(call.Args, wantArgs) {
		t.Fatalf("argv = %v, want %v", call.Args, wantArgs)
	}
	if call.Stdin != "-n one\ntwo" {
		t.Fatalf("stdin = %q, want raw %q", call.Stdin, "-n one\ntwo")
	}
}

func TestClient_BlockClose_DashLeadingOperandAndExitCodes(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	fr := &fakeRunner{runResults: []RunResult{
		{},
		{ExitCode: 3, Stderr: "not found\n"},
		{ExitCode: 4, Stderr: "down\n"},
		{ExitCode: 1, Stderr: "boom\n"},
	}}
	client := NewClient(fr)

	if err := client.BlockClose(ctx, "--help"); err != nil {
		t.Fatalf("BlockClose failed: %v", err)
	}
	wantArgs := []string{"--autostart=false", "block", "close", "-s", "--help", "--", "--help"}
	if !reflect.DeepEqual(fr.lastCall().Args, wantArgs) {
		t.Fatalf("argv = %v, want %v", fr.lastCall().Args, wantArgs)
	}

	wantErrors := []struct {
		kind ErrorKind
		msg  string
	}{
		{KindNotFound, "rex exited 3: not found"},
		{KindUnavailable, "rex exited 4: down"},
		{KindFailed, "rex exited 1: boom"},
	}
	for _, want := range wantErrors {
		err := client.BlockClose(ctx, "block:B")
		var re *RexError
		if !errors.As(err, &re) {
			t.Fatalf("expected *RexError, got %T: %v", err, err)
		}
		if re.Kind != want.kind || re.Message != want.msg {
			t.Fatalf("got (%q, %q), want (%q, %q)", re.Kind, re.Message, want.kind, want.msg)
		}
	}
}

func TestClient_ReadState_DecodingAndLiveFixtures(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Verify exact 1-spawn argv & gone entry.
	fr := &fakeRunner{runResults: []RunResult{{Stdout: `{"gone":true}`}}}
	out, err := NewClient(fr).ReadState(ctx, "block:B")
	if err != nil || !out.Gone {
		t.Fatalf("got (%+v, %v), want Gone=true", out, err)
	}
	if fr.spawnCount() != 1 {
		t.Fatalf("spawns = %d, want 1", fr.spawnCount())
	}
	call := fr.lastCall()
	wantHead := []string{"--autostart=false", "do", "-s", "block:B", "-b", "block:B", "-e", readStateLua, "--args"}
	if !reflect.DeepEqual(call.Args[:len(wantHead)], wantHead) {
		t.Fatalf("argv head = %v, want %v", call.Args[:len(wantHead)], wantHead)
	}
	if call.Args[len(wantHead)] != `{"block":"block:B"}` {
		t.Fatalf("--args = %s", call.Args[len(wantHead)])
	}

	// Error entry preserves code and message.
	fr = &fakeRunner{runResults: []RunResult{{Stdout: `{"error":{"code":"internal","message":"bad"}}`}}}
	_, err = NewClient(fr).ReadState(ctx, "block:B")
	var re *RexError
	if !errors.As(err, &re) || re.Kind != KindFailed || re.Message != "read-state.lua: internal: bad" {
		t.Fatalf("got err=%v, want read-state.lua: internal: bad", err)
	}

	// Malformed payloads fail with raw stdout included (including empty window_id / session_id).
	for _, bad := range []string{
		"not json",
		"{}",
		`{"session_id":"","window_id":"window:W","records":[],"child":null,"last_exit":null}`,
		`{"session_id":"session:S","window_id":"","records":[],"child":null,"last_exit":null}`,
		`{"session_id":"session:S","window_id":"window:W","records":null,"child":null,"last_exit":null}`,
		`{"session_id":"session:S","window_id":"window:W","records":[{"state":"working","updated_at":"bad-ts"}],"child":null,"last_exit":null}`,
		`{"session_id":"session:S","window_id":"window:W","records":[{"updated_at":"2026-11-29T01:00:00.000000Z"}],"child":null,"last_exit":null}`,
	} {
		fr = &fakeRunner{runResults: []RunResult{{Stdout: bad}}}
		_, err = NewClient(fr).ReadState(ctx, "block:B")
		if !errors.As(err, &re) || re.Kind != KindFailed || !strings.Contains(re.Message, "stdout: "+bad) {
			t.Fatalf("for %q expected undecodable RexError with stdout, got %v", bad, err)
		}
	}

	// Decode every existing live fixture payload wrapped with session_id + window_id.
	fixturesDir := filepath.Join("..", "..", "..", "test", "live", "fixtures")
	entries, err := os.ReadDir(fixturesDir)
	if err != nil {
		t.Fatalf("ReadDir(%s): %v", fixturesDir, err)
	}
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		rawBytes, err := os.ReadFile(filepath.Join(fixturesDir, entry.Name()))
		if err != nil {
			t.Fatalf("ReadFile(%s): %v", entry.Name(), err)
		}
		var keyed map[string]map[string]any
		if err := json.Unmarshal(rawBytes, &keyed); err != nil {
			t.Fatalf("unmarshal fixture %s: %v", entry.Name(), err)
		}
		for blockID, val := range keyed {
			if _, isGone := val["gone"]; !isGone {
				val["session_id"] = "session:S"
				val["window_id"] = "window:W"
			}
			encoded, err := json.Marshal(val)
			if err != nil {
				t.Fatalf("marshal %s/%s: %v", entry.Name(), blockID, err)
			}
			fr = &fakeRunner{runResults: []RunResult{{Stdout: string(encoded)}}}
			got, err := NewClient(fr).ReadState(ctx, blockID)
			if err != nil {
				t.Fatalf("fixture %s (%s) failed to decode: %v", entry.Name(), blockID, err)
			}
			if _, isGone := val["gone"]; isGone {
				if !got.Gone {
					t.Fatalf("fixture %s (%s): expected Gone=true", entry.Name(), blockID)
				}
			} else if got.Snapshot.Records == nil {
				t.Fatalf("fixture %s (%s): Records must be non-nil", entry.Name(), blockID)
			}
		}
	}
}

func TestClient_WatchBlock_NDJSONEventsErrorsAndClose(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	snapLine := `{"type":"snapshot","records":[{"state":"working","updated_at":"2026-11-29T01:00:00.000000Z"}],"child":null,"last_exit":null}`
	statusLine := `{"type":"status","id":"","record":{"state":"done","updated_at":"2026-11-29T01:00:05.000000Z"}}`
	exitedLine := `{"type":"exited","exit_code":5}`
	closedLine := `{"type":"closed"}`

	// 1) Normal multi-line stream with blank lines skipped -> clean EOF on exit 0.
	fp := newStaticFakeProcess(snapLine+"\n\n"+statusLine+"\n"+exitedLine+"\n"+closedLine+"\n", "", 0)
	fr := &fakeRunner{startResults: []fakeStartResult{{proc: fp}}}
	stream, err := NewClient(fr).WatchBlock(ctx, "block:B")
	if err != nil {
		t.Fatalf("WatchBlock failed: %v", err)
	}
	defer stream.Close()

	if fr.spawnCount() != 1 {
		t.Fatalf("spawns = %d, want 1", fr.spawnCount())
	}
	call := fr.lastCall()
	wantHead := []string{"--autostart=false", "do", "--fail-fast", "-s", "block:B", "-b", "block:B", "-e", waitAgentLua, "--args"}
	if !reflect.DeepEqual(call.Args[:len(wantHead)], wantHead) {
		t.Fatalf("argv head = %v, want %v", call.Args[:len(wantHead)], wantHead)
	}
	if call.Args[len(wantHead)] != `{"block":"block:B"}` {
		t.Fatalf("--args = %s", call.Args[len(wantHead)])
	}

	var types []shared.ObservationType
	for {
		obs, ok, err := stream.Next(ctx)
		if err != nil {
			t.Fatalf("unexpected Next error: %v", err)
		}
		if !ok {
			break
		}
		types = append(types, obs.Type)
	}
	wantTypes := []shared.ObservationType{shared.ObsSnapshot, shared.ObsStatus, shared.ObsExited, shared.ObsClosed}
	if !reflect.DeepEqual(types, wantTypes) {
		t.Fatalf("types = %v, want %v", types, wantTypes)
	}

	// 2) Yields snapshot first, then fails KindUnavailable when rex exits 4.
	fp2 := newStaticFakeProcess(snapLine+"\n", "server lost\n", 4)
	fr2 := &fakeRunner{startResults: []fakeStartResult{{proc: fp2}}}
	s2, err := NewClient(fr2).WatchBlock(ctx, "block:B")
	if err != nil {
		t.Fatalf("WatchBlock failed: %v", err)
	}
	defer s2.Close()

	obs, ok, err := s2.Next(ctx)
	if err != nil || !ok || obs.Type != shared.ObsSnapshot {
		t.Fatalf("first Next = (%+v, %v, %v), want snapshot", obs, ok, err)
	}
	_, ok, err = s2.Next(ctx)
	var re *RexError
	if ok || !errors.As(err, &re) || re.Kind != KindUnavailable {
		t.Fatalf("second Next = (ok=%v, err=%v), want KindUnavailable", ok, err)
	}

	// 3) Undecodable line fails KindFailed and kills/reaps subprocess.
	fp3 := newStaticFakeProcess(`{"type":"nope"}`+"\n", "", 0)
	fr3 := &fakeRunner{startResults: []fakeStartResult{{proc: fp3}}}
	s3, err := NewClient(fr3).WatchBlock(ctx, "block:B")
	if err != nil {
		t.Fatalf("WatchBlock failed: %v", err)
	}
	_, ok, err = s3.Next(ctx)
	if ok || !errors.As(err, &re) || re.Kind != KindFailed {
		t.Fatalf("bad line Next = (ok=%v, err=%v), want KindFailed", ok, err)
	}
	_ = s3.Close()
	if killed, waited := fp3.wasKilledAndWaited(); !killed || !waited {
		t.Fatalf("expected kill+wait on bad line, got killed=%v waited=%v", killed, waited)
	}

	// 4) Live hanging process delivers snapshot, respects Next ctx cancel, and Close kills+reaps.
	fp4 := newHangingFakeProcess(snapLine+"\n", "")
	fr4 := &fakeRunner{startResults: []fakeStartResult{{proc: fp4}}}
	s4, err := NewClient(fr4).WatchBlock(ctx, "block:B")
	if err != nil {
		t.Fatalf("WatchBlock failed: %v", err)
	}
	obs, ok, err = s4.Next(ctx)
	if err != nil || !ok || obs.Type != shared.ObsSnapshot {
		t.Fatalf("first Next = (%+v, %v, %v), want snapshot", obs, ok, err)
	}
	shortCtx, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	_, ok, err = s4.Next(shortCtx)
	if ok || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("canceled Next = (ok=%v, err=%v), want DeadlineExceeded", ok, err)
	}
	if err := s4.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	if killed, waited := fp4.wasKilledAndWaited(); !killed || !waited {
		t.Fatalf("expected kill+wait on Close, got killed=%v waited=%v", killed, waited)
	}

	// 5) Close after clean EOF must NOT call Kill() on an already-reaped process.
	if killed, waited := fp.wasKilledAndWaited(); killed || !waited {
		t.Fatalf("clean-EOF process should be waited but not killed on Close, got killed=%v waited=%v", killed, waited)
	}

	// 6) Oversized line > maxWatchLineBytes fails KindFailed and kills/reaps subprocess.
	hugeLine := strings.Repeat("a", maxWatchLineBytes+16) + "\n"
	fp5 := newStaticFakeProcess(hugeLine, "", 0)
	fr5 := &fakeRunner{startResults: []fakeStartResult{{proc: fp5}}}
	s5, err := NewClient(fr5).WatchBlock(ctx, "block:B")
	if err != nil {
		t.Fatalf("WatchBlock failed: %v", err)
	}
	_, ok, err = s5.Next(ctx)
	if ok || !errors.As(err, &re) || re.Kind != KindFailed || !strings.Contains(re.Message, "4 MiB") {
		t.Fatalf("oversized line Next = (ok=%v, err=%v), want KindFailed 4 MiB limit", ok, err)
	}
	_ = s5.Close()
	if killed, waited := fp5.wasKilledAndWaited(); !killed || !waited {
		t.Fatalf("expected kill+wait on oversized line, got killed=%v waited=%v", killed, waited)
	}
}

func TestEmbeddedLuaScripts_Invariants(t *testing.T) {
	t.Parallel()

	// launch.lua: 2-phase resolved+flush before new_window, mute via rex.call("client.perform", ...)
	// (rex.client.perform does not exist on Rex 1.0.1), then launched.
	resolvedIdx := strings.Index(launchLua, `phase = "resolved"`)
	flushIdx := strings.Index(launchLua, `io.stdout:flush()`)
	newWindowIdx := strings.Index(launchLua, `rex.session.new_window`)
	launchedIdx := strings.Index(launchLua, `phase = "launched"`)
	if !(resolvedIdx >= 0 && flushIdx > resolvedIdx && newWindowIdx > flushIdx && launchedIdx > newWindowIdx) {
		t.Fatalf("launch.lua phase ordering broken: resolved=%d flush=%d new_window=%d launched=%d",
			resolvedIdx, flushIdx, newWindowIdx, launchedIdx)
	}
	if strings.Contains(launchLua, "rex.client.perform") {
		t.Fatal("launch.lua must not call rex.client.perform (not exposed on Rex 1.0.1); use rex.call(\"client.perform\", ...)")
	}
	if !strings.Contains(launchLua, `"client.perform"`) {
		t.Fatal(`launch.lua must mute app tabs via rex.call("client.perform", ...)`)
	}
	for name, script := range map[string]string{
		"launch.lua":     launchLua,
		"read-state.lua": readStateLua,
		"wait-agent.lua": waitAgentLua,
	} {
		if strings.Contains(script, "rex.client.") {
			t.Fatalf("%s must not reference non-existent rex.client.* helpers", name)
		}
	}

	// read-state.lua: exact trailing error_code pattern, attach vs block gone distinction, view.windows lookup.
	for _, want := range []string{
		`rex.session_id`,
		`ATTACH_GONE = { session_not_found = true }`,
		`BLOCK_GONE = { not_found = true, session_not_found = true }`,
		`%(status=[^%s)]*%s+code=([^%s)]+)%)%s*$`,
		`view.windows`,
		`focused_block_id`,
		`window_id not found for block`,
	} {
		if !strings.Contains(readStateLua, want) {
			t.Fatalf("read-state.lua missing required snippet %q", want)
		}
	}

	// wait-agent.lua: all 4 handlers registered before read() call.
	readCallIdx := strings.Index(waitAgentLua, `local snapshot, err, gone_codes = read()`)
	if readCallIdx < 0 {
		t.Fatal("wait-agent.lua missing snapshot read call")
	}
	for _, ev := range []string{
		`"terminal.program_status_changed"`,
		`"terminal.child_exited"`,
		`"block_closed"`,
		`"session_destroyed"`,
	} {
		idx := strings.Index(waitAgentLua, ev)
		if idx < 0 || idx > readCallIdx {
			t.Fatalf("wait-agent.lua handler %s must be registered before read() (idx=%d, read=%d)", ev, idx, readCallIdx)
		}
	}
}

func TestLaunchLua_MutesViaRexCallAndIgnoresMuteErrors(t *testing.T) {
	t.Parallel()

	luaBin, err := exec.LookPath("luajit")
	if err != nil {
		luaBin, err = exec.LookPath("lua")
		if err != nil {
			t.Skip("no luajit or lua interpreter in PATH")
		}
	}

	// Minimal Lua harness emulating Rex 1.0.1's API surface: rex.client exists as an empty table
	// (no rex.client.perform function, matching Rex 1.0.1's "attempt to call a non-function object"),
	// while rex.call handles "client.list" and "client.perform".
	runHarness := func(t *testing.T, muteMode string) (string, error) {
		t.Helper()
		harness := `
local mute_mode = os.getenv("MUTE_MODE") or "ok"
local performed = {}

local function encode(v)
  local ty = type(v)
  if ty == "string" then return string.format("%q", v) end
  if ty == "number" or ty == "boolean" then return tostring(v) end
  if ty == "table" then
    local parts = {}
    for k, val in pairs(v) do
      parts[#parts + 1] = string.format("%q:%s", tostring(k), encode(val))
    end
    table.sort(parts)
    return "{" .. table.concat(parts, ",") .. "}"
  end
  return "null"
end

rex = {
  args = { cwd = "/work", label = "task", argv = { "pi" } },
  session_id = "session:S",
  json = { encode = encode },
  layout = { block = function(spec) return spec end },
  session = {
    new_window = function(_)
      return { window_id = "window:W", block_ids = { "block:B" } }, nil
    end,
  },
  client = {},
  call = function(method, params)
    if method == "client.list" then
      return { clients = { { client_id = "client:APP1" } } }, nil
    end
    if method == "client.perform" then
      performed[#performed + 1] = params
      if mute_mode == "return_err" then
        return nil, "mute failed (status=500 code=internal)"
      elseif mute_mode == "throw" then
        error("mute threw", 0)
      end
      return { ok = true }, nil
    end
    return nil, "unknown method: " .. tostring(method)
  end,
}

local fn, lerr = (loadstring or load)(io.read("*a"), "launch.lua")
if not fn then error(lerr, 0) end
fn()

io.stderr:write("PERFORMED=" .. #performed .. "\n")
if #performed == 1 then
  local p = performed[1]
  io.stderr:write("CALL=" .. p.client_id .. "|" .. p.action .. "|" .. p.session_id .. "|" .. tostring(p.args.muted) .. "|" .. p.args.window_id .. "\n")
end
`
		cmd := exec.Command(luaBin, "-e", harness)
		cmd.Env = append(os.Environ(), "MUTE_MODE="+muteMode)
		cmd.Stdin = strings.NewReader(launchLua)
		var stdout, stderr strings.Builder
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		runErr := cmd.Run()
		if runErr != nil {
			return stdout.String() + "\nSTDERR:\n" + stderr.String(), runErr
		}
		return stdout.String() + "\nSTDERR:\n" + stderr.String(), nil
	}

	for _, mode := range []string{"ok", "return_err", "throw"} {
		t.Run("mute_"+mode, func(t *testing.T) {
			t.Parallel()
			out, err := runHarness(t, mode)
			if err != nil {
				t.Fatalf("launch.lua failed in mode %s: %v\n%s", mode, err, out)
			}
			parts := strings.SplitN(out, "\nSTDERR:\n", 2)
			stdout, stderr := parts[0], parts[1]
			resolved, launched, decErr := parseLaunchPhases(stdout)
			if decErr != nil || resolved != "session:S" || launched == nil || launched.WindowID != "window:W" || launched.BlockID != "block:B" {
				t.Fatalf("unexpected launch phases: resolved=%q launched=%+v err=%v stdout=%q", resolved, launched, decErr, stdout)
			}
			wantCall := "CALL=client:APP1|client.tab.mute|session:S|true|window:W"
			if !strings.Contains(stderr, "PERFORMED=1") || !strings.Contains(stderr, wantCall) {
				t.Fatalf("expected rex.call(\"client.perform\", ...) with mute args, got stderr=%q", stderr)
			}
		})
	}
}
