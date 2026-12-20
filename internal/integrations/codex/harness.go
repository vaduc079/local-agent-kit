package codex

import (
	"github.com/vaduc079/local-agent-kit/internal/agent"
	"github.com/vaduc079/local-agent-kit/internal/agent/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

type Harness struct{}

func NewHarness() Harness {
	return Harness{}
}

func (Harness) Name() domain.Harness {
	return domain.HarnessCodex
}

func (Harness) BuildArgv(spec agent.HarnessSpec) []string {
	argv := []string{"codex", "--model", spec.Model}
	if spec.Effort != nil {
		// Codex parses `--config key=value` values as TOML, so JSON-quote the effort string without HTML escaping.
		quoted, _ := shared.MarshalJSONNoEscape(*spec.Effort)
		argv = append(argv, "--config", "model_reasoning_effort="+string(quoted))
	}
	return append(argv, "--", spec.Prompt)
}
