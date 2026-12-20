package claude

import (
	"slices"
	"testing"

	"github.com/vaduc079/local-agent-kit/internal/agent"
	"github.com/vaduc079/local-agent-kit/internal/agent/domain"
)

func TestClaudeHarness(t *testing.T) {
	h := NewHarness()
	if h.Name() != domain.HarnessClaude {
		t.Fatalf("Name() = %q, want %q", h.Name(), domain.HarnessClaude)
	}

	got := h.BuildArgv(agent.HarnessSpec{
		Model:  "opus",
		Prompt: "-n --flag  x",
	})
	want := []string{"claude", "--model", "opus", "--", "-n --flag  x"}
	if !slices.Equal(got, want) {
		t.Errorf("without effort:\ngot:  %#v\nwant: %#v", got, want)
	}

	effort := "high"
	gotWithEffort := h.BuildArgv(agent.HarnessSpec{
		Model:  "opus",
		Effort: &effort,
		Prompt: "hi",
	})
	wantWithEffort := []string{"claude", "--model", "opus", "--effort", "high", "--", "hi"}
	if !slices.Equal(gotWithEffort, wantWithEffort) {
		t.Errorf("with effort:\ngot:  %#v\nwant: %#v", gotWithEffort, wantWithEffort)
	}
}
