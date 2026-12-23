package mr

import (
	"context"
	"fmt"

	"github.com/vaduc079/local-agent-kit/internal/mr/domain"
)

type ReadOptions struct {
	NotesAfter string // optional cursor timestamp for backward note pagination
}

type Forge interface {
	Read(ctx context.Context, ref domain.MrRef, opts ReadOptions) (*domain.MrSnapshot, error)
}

// ForgeRouter dispatches Read calls to the forge implementation matching ref.Forge.
type ForgeRouter struct {
	forges map[domain.ForgeKind]Forge
}

func NewForgeRouter(forges map[domain.ForgeKind]Forge) *ForgeRouter {
	copied := make(map[domain.ForgeKind]Forge, len(forges))
	for k, v := range forges {
		if v != nil {
			copied[k] = v
		}
	}
	return &ForgeRouter{forges: copied}
}

func (r *ForgeRouter) Read(ctx context.Context, ref domain.MrRef, opts ReadOptions) (*domain.MrSnapshot, error) {
	fg, ok := r.forges[ref.Forge]
	if !ok {
		return nil, domain.NewError(domain.ErrInvalidArgument, fmt.Sprintf("unsupported forge: %s", ref.Forge))
	}
	return fg.Read(ctx, ref, opts)
}
