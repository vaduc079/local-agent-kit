package codex

import (
	"slices"
	"testing"

	"github.com/vaduc079/local-agent-kit/internal/agent"
	"github.com/vaduc079/local-agent-kit/internal/agent/domain"
)

func TestCodexHarness(t *testing.T) {
	h := NewHarness()
	if h.Name() != domain.HarnessCodex {
		t.Fatalf("Name() = %q, want %q", h.Name(), domain.HarnessCodex)
	}

	got := h.BuildArgv(agent.HarnessSpec{
		Model:  "gpt-5",
		Prompt: "-n --flag  x",
	})
	want := []string{"codex", "--model", "gpt-5", "--", "-n --flag  x"}
	if !slices.Equal(got, want) {
		t.Errorf("without effort:\ngot:  %#v\nwant: %#v", got, want)
	}

	effort := "xhigh"
	gotWithEffort := h.BuildArgv(agent.HarnessSpec{
		Model:  "gpt-5",
		Effort: &effort,
		Prompt: "hi",
	})
	wantWithEffort := []string{"codex", "--model", "gpt-5", "--config", `model_reasoning_effort="xhigh"`, "--", "hi"}
	if !slices.Equal(gotWithEffort, wantWithEffort) {
		t.Errorf("with effort:\ngot:  %#v\nwant: %#v", gotWithEffort, wantWithEffort)
	}

	special := `a"b\c<>&`
	gotSpecial := h.BuildArgv(agent.HarnessSpec{
		Model:  "gpt-5",
		Effort: &special,
		Prompt: "hi",
	})
	wantSpecial := []string{"codex", "--model", "gpt-5", "--config", `model_reasoning_effort="a\"b\\c<>&"`, "--", "hi"}
	if !slices.Equal(gotSpecial, wantSpecial) {
		t.Errorf("with special effort:\ngot:  %#v\nwant: %#v", gotSpecial, wantSpecial)
	}
}
