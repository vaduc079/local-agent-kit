package pi

import (
	"slices"
	"testing"

	"github.com/vaduc079/local-agent-kit/internal/agent"
	"github.com/vaduc079/local-agent-kit/internal/agent/domain"
)

func TestPiHarness(t *testing.T) {
	h := NewHarness()
	if h.Name() != domain.HarnessPi {
		t.Fatalf("Name() = %q, want %q", h.Name(), domain.HarnessPi)
	}

	got := h.BuildArgv(agent.HarnessSpec{
		Model:  "anthropic/claude-opus-5-5",
		Prompt: "hi",
	})
	want := []string{"pi", "--model", "anthropic/claude-opus-5-5", "--", "hi"}
	if !slices.Equal(got, want) {
		t.Errorf("without effort:\ngot:  %#v\nwant: %#v", got, want)
	}

	effort := "medium"
	cases := []struct {
		prompt string
		want   string
	}{
		{"--help", "--help"},
		{"-n --flag  x", "-n --flag  x"},
		{"@notes.txt", " @notes.txt"},
		{"@", " @"},
		{"  padded  ", "  padded  "},
		{"a normal prompt", "a normal prompt"},
	}
	for _, tc := range cases {
		got := h.BuildArgv(agent.HarnessSpec{
			Model:  "anthropic/claude-opus-5-5",
			Effort: &effort,
			Prompt: tc.prompt,
		})
		want := []string{"pi", "--model", "anthropic/claude-opus-5-5", "--thinking", "medium", "--", tc.want}
		if !slices.Equal(got, want) {
			t.Errorf("prompt %q:\ngot:  %#v\nwant: %#v", tc.prompt, got, want)
		}
	}
}
