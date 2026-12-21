package claude

import (
	"github.com/vaduc079/local-agent-kit/internal/agent"
	"github.com/vaduc079/local-agent-kit/internal/agent/domain"
)

type Harness struct{}

func NewHarness() Harness {
	return Harness{}
}

func (Harness) Name() domain.Harness {
	return domain.HarnessClaude
}

func (Harness) BuildArgv(spec agent.HarnessSpec) []string {
	argv := []string{"claude", "--model", spec.Model}
	if spec.Effort != nil {
		argv = append(argv, "--effort", *spec.Effort)
	}
	return append(argv, "--", spec.Prompt)
}
