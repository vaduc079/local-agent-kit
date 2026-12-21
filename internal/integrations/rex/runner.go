package rex

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"sync"
	"syscall"
	"time"
)

const (
	// DefaultStderrCap limits buffered stderr to the trailing 8 KiB so long-running
	// watches never accumulate unbounded memory.
	DefaultStderrCap = 8 * 1024
	// DefaultStdoutCap limits one-shot stdout capture to 16 MiB.
	DefaultStdoutCap = 16 << 20
)

// RunResult is the completed outcome of a one-shot Rex subprocess.
type RunResult struct {
	Stdout   string
	Stderr   string
	ExitCode int
	Signaled bool
	Err      error // non-nil on spawn/signal failure (not normal non-zero exit)
}

// Process represents a running streaming Rex subprocess (e.g. wait-agent.lua).
type Process interface {
	Stdout() io.ReadCloser
	StderrTail() string // capped 8 KiB ring buffer
	Wait() (exitCode int, signaled bool, err error)
	Kill() error
}

// Runner abstracts spawning `rex`. Unit tests inject a counting fake Runner to assert
// <= 1 spawn per verb and simulate exact exit codes, NDJSON streams, and stderr floods.
type Runner interface {
	Run(ctx context.Context, args []string, stdin string) RunResult
	Start(ctx context.Context, args []string) (Process, error)
}

// BoundedBuffer is a thread-safe ring buffer that retains only the last max bytes written.
type BoundedBuffer struct {
	mu    sync.Mutex
	buf   []byte
	max   int
	start int
	size  int
}

// NewBoundedBuffer creates a BoundedBuffer retaining at most maxBytes trailing bytes.
func NewBoundedBuffer(maxBytes int) *BoundedBuffer {
	if maxBytes < 0 {
		maxBytes = 0
	}
	return &BoundedBuffer{max: maxBytes}
}

// Write appends p to the ring buffer, discarding the oldest bytes once capacity is reached.
func (b *BoundedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if n == 0 || b.max == 0 {
		return n, nil
	}

	b.mu.Lock()
	defer b.mu.Unlock()

	if b.buf == nil {
		b.buf = make([]byte, b.max)
	}

	if n >= b.max {
		copy(b.buf, p[n-b.max:])
		b.start = 0
		b.size = b.max
		return n, nil
	}

	writePos := (b.start + b.size) % b.max
	first := min(n, b.max-writePos)
	copy(b.buf[writePos:], p[:first])
	if second := n - first; second > 0 {
		copy(b.buf, p[first:])
	}

	if b.size+n <= b.max {
		b.size += n
	} else {
		overflow := b.size + n - b.max
		b.start = (b.start + overflow) % b.max
		b.size = b.max
	}
	return n, nil
}

// Bytes returns a copy of the retained bytes in chronological order.
func (b *BoundedBuffer) Bytes() []byte {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.size == 0 {
		return nil
	}
	out := make([]byte, b.size)
	first := min(b.size, b.max-b.start)
	copy(out, b.buf[b.start:b.start+first])
	if second := b.size - first; second > 0 {
		copy(out[first:], b.buf[:second])
	}
	return out
}

// String returns the retained bytes as a string.
func (b *BoundedBuffer) String() string {
	return string(b.Bytes())
}

// Len returns the number of currently retained bytes.
func (b *BoundedBuffer) Len() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.size
}

// ExecRunner spawns the real `rex` binary via os/exec, inheriting the full environment
// (including REX_SERVER and PATH).
type ExecRunner struct {
	// Binary overrides the executable name; defaults to "rex".
	Binary string
}

func (r ExecRunner) binary() string {
	if r.Binary != "" {
		return r.Binary
	}
	return "rex"
}

// Run executes `rex` to completion, optionally writing stdin and capturing bounded stdout and stderr.
func (r ExecRunner) Run(ctx context.Context, args []string, stdin string) RunResult {
	cmd := exec.CommandContext(ctx, r.binary(), args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	stdout := &limitedBuffer{max: DefaultStdoutCap}
	stderr := NewBoundedBuffer(DefaultStderrCap)
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	err := cmd.Run()
	code, signaled, runErr := classifyExecError(err)
	if stdout.exceeded && runErr == nil {
		runErr = fmt.Errorf("rex stdout exceeded %d byte limit", DefaultStdoutCap)
	}
	return RunResult{
		Stdout:   stdout.buf.String(),
		Stderr:   stderr.String(),
		ExitCode: code,
		Signaled: signaled,
		Err:      runErr,
	}
}

type limitedBuffer struct {
	buf      bytes.Buffer
	max      int
	exceeded bool
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	rem := b.max - b.buf.Len()
	if rem > 0 {
		if len(p) <= rem {
			_, _ = b.buf.Write(p)
			return len(p), nil
		}
		_, _ = b.buf.Write(p[:rem])
	}
	if len(p) > rem {
		b.exceeded = true
	}
	return len(p), nil
}

// Start launches `rex` for streaming stdout reads while draining stderr into an 8 KiB ring buffer.
func (r ExecRunner) Start(ctx context.Context, args []string) (Process, error) {
	cmd := exec.CommandContext(ctx, r.binary(), args...)
	// Put the child in its own process group so Kill/Cancel cleanly reaps any helper
	// processes that might otherwise keep stderr open.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			if errors.Is(err, syscall.ESRCH) {
				return os.ErrProcessDone
			}
			return err
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second

	stdoutPipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	stderrPipe, err := cmd.StderrPipe()
	if err != nil {
		_ = stdoutPipe.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	stderrBuf := NewBoundedBuffer(DefaultStderrCap)
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		_, _ = io.Copy(stderrBuf, stderrPipe)
	}()

	return &execProcess{
		cmd:        cmd,
		stdout:     stdoutPipe,
		stderr:     stderrBuf,
		stderrDone: stderrDone,
	}, nil
}

type execProcess struct {
	cmd        *exec.Cmd
	stdout     io.ReadCloser
	stderr     *BoundedBuffer
	stderrDone chan struct{}

	mu       sync.Mutex
	reaped   bool
	waitOnce sync.Once
	exitCode int
	signaled bool
	waitErr  error
}

func (p *execProcess) Stdout() io.ReadCloser {
	return p.stdout
}

func (p *execProcess) StderrTail() string {
	return p.stderr.String()
}

func (p *execProcess) Wait() (int, bool, error) {
	p.waitOnce.Do(func() {
		<-p.stderrDone
		code, sig, err := classifyExecError(p.cmd.Wait())
		p.mu.Lock()
		p.reaped = true
		p.mu.Unlock()
		p.exitCode, p.signaled, p.waitErr = code, sig, err
	})
	return p.exitCode, p.signaled, p.waitErr
}

func (p *execProcess) Kill() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.reaped || p.cmd.Process == nil {
		return nil
	}
	// os.Process.Signal checks Go's internal reaped state before touching the PID,
	// preventing signaling a reused PID if cmd.Wait() just reaped the child.
	if errors.Is(p.cmd.Process.Signal(syscall.Signal(0)), os.ErrProcessDone) {
		p.reaped = true
		return nil
	}
	if err := syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL); err == nil || errors.Is(err, syscall.ESRCH) {
		return nil
	}
	err := p.cmd.Process.Kill()
	if errors.Is(err, os.ErrProcessDone) {
		return nil
	}
	return err
}

func classifyExecError(err error) (exitCode int, signaled bool, runErr error) {
	if err == nil {
		return 0, false, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		if ws, ok := exitErr.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
			return -1, true, err
		}
		return exitErr.ExitCode(), false, nil
	}
	return -1, false, err
}
