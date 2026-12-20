package antigravity

import (
	"slices"
	"testing"

	"github.com/vaduc079/local-agent-kit/internal/agent"
	"github.com/vaduc079/local-agent-kit/internal/agent/domain"
)

func TestAgyHarness(t *testing.T) {
	h := NewHarness()
	if h.Name() != domain.HarnessAgy {
		t.Fatalf("Name() = %q, want %q", h.Name(), domain.HarnessAgy)
	}

	got := h.BuildArgv(agent.HarnessSpec{
		Model:  "gemini-4-hydrogen-low",
		Prompt: "-n --flag  x",
	})
	want := []string{"agy", "--model=gemini-4-hydrogen-low", "--prompt-interactive=-n --flag  x"}
	if !slices.Equal(got, want) {
		t.Errorf("without effort:\ngot:  %#v\nwant: %#v", got, want)
	}

	effort := "low"
	gotWithEffort := h.BuildArgv(agent.HarnessSpec{
		Model:  "gemini-4-neon-high",
		Effort: &effort,
		Prompt: "--help",
	})
	wantWithEffort := []string{"agy", "--model=gemini-4-neon-high", "--effort=low", "--prompt-interactive=--help"}
	if !slices.Equal(gotWithEffort, wantWithEffort) {
		t.Errorf("with effort:\ngot:  %#v\nwant: %#v", gotWithEffort, wantWithEffort)
	}
	if slices.Contains(gotWithEffort, "--") {
		t.Errorf("agy argv must omit `--`: %#v", gotWithEffort)
	}
}
