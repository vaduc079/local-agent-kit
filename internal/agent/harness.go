package agent

import "github.com/vaduc079/local-agent-kit/internal/agent/domain"

type HarnessSpec struct {
	Model  string
	Effort *string
	Prompt string
}

type Harness interface {
	Name() domain.Harness
	BuildArgv(spec HarnessSpec) []string
}
