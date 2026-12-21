package rex

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestBoundedBuffer_1MiBFloodCapsAt8KiB(t *testing.T) {
	t.Parallel()

	buf := NewBoundedBuffer(DefaultStderrCap)

	const total = 1024 * 1024 // 1 MiB
	payload := make([]byte, total)
	for i := range payload {
		payload[i] = byte('a' + (i % 26))
	}

	// Write in uneven chunks to exercise wrap-around across the ring boundary.
	chunkSizes := []int{13, 257, 4099, 10000, 17, 8192}
	for off, ci := 0, 0; off < total; ci++ {
		n := chunkSizes[ci%len(chunkSizes)]
		if off+n > total {
			n = total - off
		}
		written, err := buf.Write(payload[off : off+n])
		if err != nil {
			t.Fatalf("Write returned error: %v", err)
		}
		if written != n {
			t.Fatalf("Write returned %d, want %d", written, n)
		}
		off += n
	}

	if got := buf.Len(); got != DefaultStderrCap {
		t.Fatalf("Len() = %d, want %d", got, DefaultStderrCap)
	}
	want := payload[total-DefaultStderrCap:]
	if got := buf.Bytes(); !bytes.Equal(got, want) {
		t.Fatalf("tail mismatch: len=%d, first 16=%q want %q", len(got), got[:16], want[:16])
	}
}

func TestBoundedBuffer_EdgeCasesAndConcurrency(t *testing.T) {
	t.Parallel()

	// Single write larger than capacity.
	b := NewBoundedBuffer(4)
	_, _ = b.Write([]byte("abcdefgh"))
	if got := b.String(); got != "efgh" {
		t.Fatalf("got %q, want %q", got, "efgh")
	}

	// Zero capacity discards everything cleanly.
	z := NewBoundedBuffer(0)
	_, _ = z.Write([]byte("anything"))
	if z.Len() != 0 || z.String() != "" {
		t.Fatalf("zero buffer should stay empty, got len=%d str=%q", z.Len(), z.String())
	}

	// Concurrent writers and readers under -race.
	rb := NewBoundedBuffer(128)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			chunk := bytes.Repeat([]byte("x"), 37)
			for j := 0; j < 200; j++ {
				_, _ = rb.Write(chunk)
				_ = rb.String()
				_ = rb.Len()
			}
		}()
	}
	wg.Wait()
	if rb.Len() != 128 {
		t.Fatalf("Len() = %d, want 128", rb.Len())
	}
}

func TestExecRunner_Run_ExitCodesStdinSignalAndBoundedStderr(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	runner := ExecRunner{Binary: "/bin/sh"}

	// Stdin piping + exit 0.
	res := runner.Run(ctx, []string{"-c", "cat"}, "hello-stdin")
	if res.Err != nil || res.Signaled || res.ExitCode != 0 || res.Stdout != "hello-stdin" {
		t.Fatalf("unexpected Run result: %+v", res)
	}

	// Non-zero exit code (3) has Err == nil and captures trimmed stderr.
	res = runner.Run(ctx, []string{"-c", "echo boom >&2; exit 3"}, "")
	if res.Err != nil || res.Signaled || res.ExitCode != 3 || strings.TrimSpace(res.Stderr) != "boom" {
		t.Fatalf("unexpected exit 3 result: %+v", res)
	}

	// Signal kill sets Signaled=true, Err!=nil, and keeps stdout.
	res = runner.Run(ctx, []string{"-c", "printf 'partial'; kill -TERM $$"}, "")
	if !res.Signaled || res.Err == nil || res.Stdout != "partial" {
		t.Fatalf("expected signaled result with stdout 'partial', got %+v", res)
	}

	// Stderr flood > 8 KiB is capped at DefaultStderrCap bytes.
	res = runner.Run(ctx, []string{"-c", "head -c 32768 /dev/zero | tr '\\0' 'z' >&2; printf 'TAIL' >&2; exit 1"}, "")
	if res.ExitCode != 1 {
		t.Fatalf("ExitCode = %d, want 1", res.ExitCode)
	}
	if len(res.Stderr) != DefaultStderrCap {
		t.Fatalf("len(Stderr) = %d, want %d", len(res.Stderr), DefaultStderrCap)
	}
	if !strings.HasSuffix(res.Stderr, "TAIL") {
		t.Fatalf("Stderr tail does not end with TAIL: %q", res.Stderr[len(res.Stderr)-16:])
	}
}

func TestExecRunner_Start_StreamAndKill(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	runner := ExecRunner{Binary: "/bin/sh"}
	proc, err := runner.Start(ctx, []string{"-c", "printf 'line1\\n'; sleep 30"})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}

	buf := make([]byte, 6)
	if _, err := io.ReadFull(proc.Stdout(), buf); err != nil {
		t.Fatalf("ReadFull failed: %v", err)
	}
	if string(buf) != "line1\n" {
		t.Fatalf("got %q, want %q", string(buf), "line1\n")
	}

	if err := proc.Kill(); err != nil {
		t.Fatalf("Kill failed: %v", err)
	}
	_, signaled, waitErr := proc.Wait()
	if !signaled || waitErr == nil {
		t.Fatalf("expected signaled exit after Kill, got signaled=%v err=%v", signaled, waitErr)
	}
	// Calling Kill() again after Wait() has reaped the child must be a safe no-op.
	if err := proc.Kill(); err != nil {
		t.Fatalf("post-Wait Kill failed: %v", err)
	}
}

func TestLimitedBuffer_CapsStdout(t *testing.T) {
	t.Parallel()
	lb := &limitedBuffer{max: 8}
	_, _ = lb.Write([]byte("1234"))
	if lb.exceeded || lb.buf.String() != "1234" {
		t.Fatalf("unexpected state: exceeded=%v buf=%q", lb.exceeded, lb.buf.String())
	}
	_, _ = lb.Write([]byte("567890"))
	if !lb.exceeded || lb.buf.String() != "12345678" {
		t.Fatalf("expected exceeded with 8 bytes retained, got exceeded=%v buf=%q", lb.exceeded, lb.buf.String())
	}
}
