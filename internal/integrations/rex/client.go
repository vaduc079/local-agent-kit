package rex

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"

	"github.com/vaduc079/local-agent-kit/internal/shared"
)

//go:embed launch.lua
var launchLua string

//go:embed read-state.lua
var readStateLua string

//go:embed wait-agent.lua
var waitAgentLua string

const (
	autostartFlag     = "--autostart=false"
	pasteStart        = "\x1b[200~"
	pasteEnd          = "\x1b[201~"
	maxWatchLineBytes = 4 << 20 // 4 MiB cap per wait-agent.lua NDJSON line
)

var errWatchLineTooLong = errors.New("wait-agent.lua line exceeded 4 MiB limit")

// ErrorKind categorizes low-level Rex CLI failures.
type ErrorKind string

const (
	KindNotFound    ErrorKind = "not_found"
	KindUnavailable ErrorKind = "unavailable"
	KindFailed      ErrorKind = "failed"
)

// RexError describes a failure returned by invoking `rex`.
type RexError struct {
	Kind    ErrorKind
	Message string
}

func (e *RexError) Error() string {
	return e.Message
}

// LaunchError wraps RexError and records whether launch.lua emitted its phase-1
// "resolved" line (meaning rex.session.new_window may have run).
type LaunchError struct {
	RexError
	ResolvedSession string
}

func (e *LaunchError) Unwrap() error {
	return &e.RexError
}

// LaunchInput holds parameters for launching a new agent window in the caller's session.
type LaunchInput struct {
	CallerID string
	Cwd      string
	Label    string
	Argv     []string
}

// LaunchOutput is the resolved session, window, and block created by launch.lua.
type LaunchOutput struct {
	SessionID string
	WindowID  string
	BlockID   string
}

// ReadStateOutput is the decoded output of read-state.lua for a single block.
type ReadStateOutput struct {
	Gone      bool
	SessionID string
	WindowID  string
	Snapshot  shared.RexSnapshot
}

// Client executes Rex operations via embedded Lua scripts and direct CLI subcommands
// using at most one subprocess spawn per operation.
type Client struct {
	runner Runner
}

// NewClient constructs a Client backed by runner.
func NewClient(runner Runner) *Client {
	return &Client{runner: runner}
}

// Launch runs the embedded 2-phase launch.lua script in one `rex do` spawn.
func (c *Client) Launch(ctx context.Context, input LaunchInput) (LaunchOutput, error) {
	argv := input.Argv
	if argv == nil {
		argv = []string{}
	}
	argsJSON, err := json.Marshal(struct {
		Cwd   string   `json:"cwd"`
		Label string   `json:"label"`
		Argv  []string `json:"argv"`
	}{
		Cwd:   input.Cwd,
		Label: input.Label,
		Argv:  argv,
	})
	if err != nil {
		return LaunchOutput{}, &LaunchError{
			RexError: RexError{Kind: KindFailed, Message: fmt.Sprintf("marshal launch args: %v", err)},
		}
	}

	res := c.runner.Run(ctx, []string{
		autostartFlag, "do",
		"-s", input.CallerID,
		"-e", launchLua,
		"--args", string(argsJSON),
	}, "")

	// Parse stdout phases BEFORE interpreting exit status so a post-resolved failure
	// always preserves the resolved session_id for the "maybe started" contract.
	resolvedSession, launched, decodeErr := parseLaunchPhases(res.Stdout)

	if res.Err != nil {
		return LaunchOutput{}, &LaunchError{
			RexError:        RexError{Kind: KindFailed, Message: withStdout(res.Err.Error(), res.Stdout)},
			ResolvedSession: resolvedSession,
		}
	}
	if res.ExitCode != 0 {
		return LaunchOutput{}, &LaunchError{
			RexError:        *exitError(res.ExitCode, res.Stderr, res.Stdout),
			ResolvedSession: resolvedSession,
		}
	}
	if decodeErr != nil {
		return LaunchOutput{}, &LaunchError{
			RexError: RexError{
				Kind:    KindFailed,
				Message: fmt.Sprintf("undecodable launch.lua output: %v; stdout: %s", decodeErr, res.Stdout),
			},
			ResolvedSession: resolvedSession,
		}
	}
	if launched == nil {
		return LaunchOutput{}, &LaunchError{
			RexError: RexError{
				Kind:    KindFailed,
				Message: fmt.Sprintf("undecodable launch.lua output: missing launched phase; stdout: %s", res.Stdout),
			},
			ResolvedSession: resolvedSession,
		}
	}
	return *launched, nil
}

// ReadState reads program status, process info, and window_id for blockID in one `rex do` spawn.
func (c *Client) ReadState(ctx context.Context, blockID string) (ReadStateOutput, error) {
	argsJSON, err := json.Marshal(struct {
		Block string `json:"block"`
	}{Block: blockID})
	if err != nil {
		return ReadStateOutput{}, &RexError{Kind: KindFailed, Message: fmt.Sprintf("marshal read-state args: %v", err)}
	}

	res := c.runner.Run(ctx, []string{
		autostartFlag, "do",
		"-s", blockID,
		"-b", blockID,
		"-e", readStateLua,
		"--args", string(argsJSON),
	}, "")
	if err := checkRunResult(res); err != nil {
		return ReadStateOutput{}, err
	}
	return decodeReadState(res.Stdout)
}

// SendText types text into blockID without pressing Enter. Text containing '\n' (LF)
// is wrapped in bracketed paste markers; '\r' alone is sent as-is.
func (c *Client) SendText(ctx context.Context, blockID, body string) error {
	stdin := body
	if strings.Contains(body, "\n") {
		stdin = pasteStart + body + pasteEnd
	}
	res := c.runner.Run(ctx, []string{autostartFlag, "send", "-s", blockID, "-b", blockID}, stdin)
	return checkRunResult(res)
}

// SubmitText pastes text and presses Enter as one input via `rex send --submit`.
func (c *Client) SubmitText(ctx context.Context, blockID, body string) error {
	res := c.runner.Run(ctx, []string{autostartFlag, "send", "--submit", "-s", blockID, "-b", blockID}, body)
	return checkRunResult(res)
}

// BlockClose closes blockID via `rex block close`.
func (c *Client) BlockClose(ctx context.Context, blockID string) error {
	res := c.runner.Run(ctx, []string{autostartFlag, "block", "close", "-s", blockID, "--", blockID}, "")
	return checkRunResult(res)
}

// WatchBlock spawns wait-agent.lua and streams decoded NDJSON observations until exit or Close.
func (c *Client) WatchBlock(ctx context.Context, blockID string) (*WatchStream, error) {
	argsJSON, err := json.Marshal(struct {
		Block string `json:"block"`
	}{Block: blockID})
	if err != nil {
		return nil, &RexError{Kind: KindFailed, Message: fmt.Sprintf("marshal wait-agent args: %v", err)}
	}

	proc, err := c.runner.Start(ctx, []string{
		autostartFlag, "do", "--fail-fast",
		"-s", blockID,
		"-b", blockID,
		"-e", waitAgentLua,
		"--args", string(argsJSON),
	})
	if err != nil {
		return nil, &RexError{Kind: KindFailed, Message: err.Error()}
	}

	return newWatchStream(proc), nil
}

type watchItem struct {
	obs shared.Observation
	err error
}

// WatchStream streams NDJSON observations from a running wait-agent.lua subprocess.
// Callers must always call Close to terminate and reap the subprocess.
type WatchStream struct {
	proc       Process
	ch         chan watchItem
	done       chan struct{}
	readerDone chan struct{}
	closeOnce  sync.Once
}

func newWatchStream(proc Process) *WatchStream {
	s := &WatchStream{
		proc:       proc,
		ch:         make(chan watchItem),
		done:       make(chan struct{}),
		readerDone: make(chan struct{}),
	}
	go s.readLoop()
	return s
}

func (s *WatchStream) readLoop() {
	defer close(s.readerDone)
	defer close(s.ch)

	reader := bufio.NewReader(s.proc.Stdout())
	for {
		line, err := readLineLimited(reader, maxWatchLineBytes)
		if errors.Is(err, errWatchLineTooLong) {
			_ = s.proc.Kill()
			_, _, _ = s.proc.Wait()
			s.emit(watchItem{err: &RexError{Kind: KindFailed, Message: err.Error()}})
			return
		}
		if len(line) > 0 {
			trimmed := bytes.TrimRight(line, "\r\n")
			if len(trimmed) > 0 {
				obs, decErr := shared.DecodeObservation(trimmed)
				if decErr != nil {
					_ = s.proc.Kill()
					_, _, _ = s.proc.Wait()
					s.emit(watchItem{err: &RexError{
						Kind:    KindFailed,
						Message: fmt.Sprintf("undecodable wait-agent.lua line output: %v; stdout: %s", decErr, string(trimmed)),
					}})
					return
				}
				if !s.emit(watchItem{obs: obs}) {
					_ = s.proc.Kill()
					_, _, _ = s.proc.Wait()
					return
				}
			}
		}

		if err != nil {
			code, signaled, waitErr := s.proc.Wait()
			if s.isClosed() {
				return
			}
			if !errors.Is(err, io.EOF) {
				s.emit(watchItem{err: &RexError{Kind: KindFailed, Message: err.Error()}})
				return
			}
			if waitErr != nil || signaled {
				msg := "rex watch terminated by signal"
				if waitErr != nil {
					msg = waitErr.Error()
				}
				s.emit(watchItem{err: &RexError{Kind: KindFailed, Message: msg}})
				return
			}
			if code != 0 {
				s.emit(watchItem{err: exitError(code, s.proc.StderrTail(), "")})
			}
			return
		}
	}
}

func (s *WatchStream) emit(item watchItem) bool {
	select {
	case s.ch <- item:
		return true
	case <-s.done:
		return false
	}
}

func (s *WatchStream) isClosed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

// Next returns the next Observation, (zero, false, nil) on clean EOF, or an error.
func (s *WatchStream) Next(ctx context.Context) (shared.Observation, bool, error) {
	select {
	case item, ok := <-s.ch:
		if !ok {
			return shared.Observation{}, false, nil
		}
		if item.err != nil {
			return shared.Observation{}, false, item.err
		}
		return item.obs, true, nil
	case <-ctx.Done():
		return shared.Observation{}, false, ctx.Err()
	}
}

// Close stops the subprocess and waits until the reader goroutine reaps it.
func (s *WatchStream) Close() error {
	s.closeOnce.Do(func() {
		close(s.done)
		select {
		case <-s.readerDone:
		default:
			_ = s.proc.Kill()
			<-s.readerDone
		}
	})
	return nil
}

func readLineLimited(r *bufio.Reader, limit int) ([]byte, error) {
	var buf []byte
	for {
		frag, err := r.ReadSlice('\n')
		if len(buf)+len(frag) > limit {
			return nil, errWatchLineTooLong
		}
		if len(frag) > 0 {
			buf = append(buf, frag...)
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		return buf, err
	}
}

func checkRunResult(res RunResult) error {
	if res.Err != nil {
		return &RexError{Kind: KindFailed, Message: withStdout(res.Err.Error(), res.Stdout)}
	}
	if res.ExitCode != 0 {
		return exitError(res.ExitCode, res.Stderr, res.Stdout)
	}
	return nil
}

func exitError(code int, stderr, stdout string) *RexError {
	kind := KindFailed
	switch code {
	case 3:
		kind = KindNotFound
	case 4:
		kind = KindUnavailable
	}
	msg := fmt.Sprintf("rex exited %d: %s", code, strings.TrimSpace(stderr))
	return &RexError{Kind: kind, Message: withStdout(msg, stdout)}
}

func withStdout(message, stdout string) string {
	if stdout == "" {
		return message
	}
	return message + "; stdout: " + stdout
}

type launchPhaseLine struct {
	Phase     string `json:"phase"`
	SessionID string `json:"session_id"`
	WindowID  string `json:"window_id"`
	BlockID   string `json:"block_id"`
}

func parseLaunchPhases(stdout string) (resolvedSession string, launched *LaunchOutput, decodeErr error) {
	for rawLine := range strings.SplitSeq(stdout, "\n") {
		line := strings.TrimRight(rawLine, "\r")
		if line == "" {
			continue
		}
		var msg launchPhaseLine
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			if decodeErr == nil {
				decodeErr = err
			}
			continue
		}
		switch msg.Phase {
		case "resolved":
			if msg.SessionID != "" && resolvedSession == "" {
				resolvedSession = msg.SessionID
			} else if msg.SessionID == "" && decodeErr == nil {
				decodeErr = errors.New("resolved phase missing session_id")
			}
		case "launched":
			if msg.SessionID == "" || msg.WindowID == "" || msg.BlockID == "" {
				if decodeErr == nil {
					decodeErr = errors.New("launched phase missing session_id, window_id, or block_id")
				}
				continue
			}
			if resolvedSession == "" {
				resolvedSession = msg.SessionID
			}
			launched = &LaunchOutput{
				SessionID: msg.SessionID,
				WindowID:  msg.WindowID,
				BlockID:   msg.BlockID,
			}
		default:
			if decodeErr == nil {
				decodeErr = fmt.Errorf("unknown launch phase %q", msg.Phase)
			}
		}
	}
	return resolvedSession, launched, decodeErr
}

func decodeReadState(stdout string) (ReadStateOutput, error) {
	fail := func(err error) (ReadStateOutput, error) {
		return ReadStateOutput{}, &RexError{
			Kind:    KindFailed,
			Message: fmt.Sprintf("undecodable read-state output: %v; stdout: %s", err, stdout),
		}
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(stdout), &raw); err != nil || raw == nil {
		if err == nil {
			err = errors.New("expected JSON object")
		}
		return fail(err)
	}

	if goneRaw, ok := raw["gone"]; ok {
		var gone bool
		if err := json.Unmarshal(goneRaw, &gone); err != nil || !gone {
			return fail(errors.New("expected gone: true"))
		}
		return ReadStateOutput{Gone: true}, nil
	}

	if errRaw, ok := raw["error"]; ok {
		var entry struct {
			Code    *string `json:"code"`
			Message *string `json:"message"`
		}
		if err := json.Unmarshal(errRaw, &entry); err != nil || entry.Code == nil || entry.Message == nil {
			return fail(errors.New("invalid error object"))
		}
		return ReadStateOutput{}, &RexError{
			Kind:    KindFailed,
			Message: fmt.Sprintf("read-state.lua: %s: %s", *entry.Code, *entry.Message),
		}
	}

	sessionID, err := decodeRequiredString(raw, "session_id")
	if err != nil || sessionID == "" {
		return fail(errors.New("missing or invalid session_id"))
	}
	windowID, err := decodeRequiredString(raw, "window_id")
	if err != nil || windowID == "" {
		return fail(errors.New("missing or invalid window_id"))
	}

	records, err := decodeRecords(raw["records"])
	if err != nil {
		return fail(err)
	}

	childRaw, hasChild := raw["child"]
	if !hasChild {
		return fail(errors.New("missing child field"))
	}
	var child map[string]any
	if !isJSONNull(childRaw) {
		if err := json.Unmarshal(childRaw, &child); err != nil || child == nil {
			return fail(errors.New("invalid child field"))
		}
	}

	exitRaw, hasExit := raw["last_exit"]
	if !hasExit {
		return fail(errors.New("missing last_exit field"))
	}
	var lastExit *shared.RexLastExit
	if !isJSONNull(exitRaw) {
		var le shared.RexLastExit
		if err := json.Unmarshal(exitRaw, &le); err != nil {
			return fail(fmt.Errorf("invalid last_exit field: %w", err))
		}
		lastExit = &le
	}

	return ReadStateOutput{
		SessionID: sessionID,
		WindowID:  windowID,
		Snapshot: shared.RexSnapshot{
			Records:  records,
			Child:    child,
			LastExit: lastExit,
		},
	}, nil
}

func decodeRequiredString(obj map[string]json.RawMessage, key string) (string, error) {
	raw, ok := obj[key]
	if !ok || isJSONNull(raw) {
		return "", fmt.Errorf("missing %s", key)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", err
	}
	return s, nil
}

func decodeRecords(raw json.RawMessage) ([]shared.RexRecord, error) {
	if len(raw) == 0 || isJSONNull(raw) {
		return nil, errors.New("missing or null records")
	}
	var records []shared.RexRecord
	if err := json.Unmarshal(raw, &records); err != nil {
		return nil, fmt.Errorf("invalid records: %w", err)
	}
	if records == nil {
		records = []shared.RexRecord{}
	}
	return records, nil
}

func isJSONNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}
