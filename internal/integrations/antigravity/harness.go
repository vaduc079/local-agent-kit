package antigravity

import (
	"github.com/vaduc079/local-agent-kit/internal/agent"
	"github.com/vaduc079/local-agent-kit/internal/agent/domain"
)

type Harness struct{}

func NewHarness() Harness {
	return Harness{}
}

func (Harness) Name() domain.Harness {
	return domain.HarnessAgy
}

func (Harness) BuildArgv(spec agent.HarnessSpec) []string {
	// Bind values with `=` and omit `--`: agy rejects positional prompts
	// and pre-scans standalone `-h`/`--help`/`--version` tokens.
	argv := []string{"agy", "--model=" + spec.Model}
	if spec.Effort != nil {
		argv = append(argv, "--effort="+*spec.Effort)
	}
	return append(argv, "--prompt-interactive="+spec.Prompt)
}
