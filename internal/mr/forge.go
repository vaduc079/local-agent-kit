package mr

import (
	"context"

	"github.com/vaduc079/local-agent-kit/internal/mr/domain"
)

type ReadOptions struct {
	NotesAfter string // optional cursor timestamp for backward note pagination
}

type Forge interface {
	Read(ctx context.Context, ref domain.MrRef, opts ReadOptions) (*domain.MrSnapshot, error)
}
