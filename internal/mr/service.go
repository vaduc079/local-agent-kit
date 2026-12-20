package mr

import (
	"context"
	"time"

	"github.com/vaduc079/local-agent-kit/internal/mr/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

const (
	DefaultTimeout  = 2 * time.Hour
	DefaultInterval = 60 * time.Second
	MinInterval     = 10 * time.Second
	FailureBudget   = 3
)

type WatchInput struct {
	Ref      domain.MrRef
	Since    *domain.Baseline // decoded cursor, or nil
	Timeout  time.Duration    // default 2h
	Interval time.Duration    // default 60s, min 10s
}

type Service struct {
	forge Forge
	clock shared.Clock
}

func NewService(forge Forge, clock shared.Clock) *Service {
	return &Service{forge: forge, clock: clock}
}

func (s *Service) Inspect(ctx context.Context, ref domain.MrRef) (domain.InspectOutput, error) {
	snap, err := s.forge.Read(ctx, ref, ReadOptions{})
	if err != nil {
		return domain.InspectOutput{}, err
	}

	since, err := domain.EncodeCursor(domain.BaselineOf(*snap, nil))
	if err != nil {
		return domain.InspectOutput{}, err
	}

	approvals := snap.Approvals
	if approvals.ApprovedBy == nil {
		approvals.ApprovedBy = []string{}
	}

	var pipeline *domain.Pipeline
	if snap.Pipeline != nil {
		p := *snap.Pipeline
		if p.FailedJobs == nil {
			p.FailedJobs = []domain.Job{}
		}
		if p.Downstream == nil {
			p.Downstream = []domain.Downstream{}
		}
		pipeline = &p
	}

	threads := make([]domain.ThreadSummary, 0, len(snap.UnresolvedThreads))
	for _, t := range snap.UnresolvedThreads {
		threads = append(threads, domain.ThreadSummary{
			Author:  t.Author,
			ByYou:   t.Author == snap.Username,
			Path:    t.Path,
			Snippet: domain.Snippet(t.Body),
			URL:     t.URL,
		})
	}

	ended := snap.State == domain.StateMerged || snap.State == domain.StateClosed
	return domain.InspectOutput{
		URL:               ref.URL,
		State:             snap.State,
		Draft:             snap.Draft,
		Head:              snap.Head,
		Merge:             domain.Decide(*snap),
		Pipeline:          pipeline,
		Approvals:         approvals,
		UnresolvedThreads: threads,
		Since:             since,
		Hints:             domain.RenderHints(domain.InspectSteps(ref.URL, since, ended)),
	}, nil
}
