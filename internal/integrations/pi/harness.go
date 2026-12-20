package pi

import (
	"strings"

	"github.com/vaduc079/local-agent-kit/internal/agent"
	"github.com/vaduc079/local-agent-kit/internal/agent/domain"
)

type Harness struct{}

func NewHarness() Harness {
	return Harness{}
}

func (Harness) Name() domain.Harness {
	return domain.HarnessPi
}

func (Harness) BuildArgv(spec agent.HarnessSpec) []string {
	argv := []string{"pi", "--model", spec.Model}
	if spec.Effort != nil {
		argv = append(argv, "--thinking", *spec.Effort)
	}
	prompt := spec.Prompt
	// pi treats arguments starting with `@` after `--` as file references and does not trim
	// messages, so a leading space delivers `@...` as a plain message.
	if strings.HasPrefix(prompt, "@") {
		prompt = " " + prompt
	}
	return append(argv, "--", prompt)
}
