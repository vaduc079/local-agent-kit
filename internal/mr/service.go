package mr

import (
	"context"
	"slices"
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

	reviews := snap.Reviews
	if reviews.ApprovedBy == nil {
		reviews.ApprovedBy = []string{}
	}
	if len(reviews.ChangesRequestedBy) == 0 {
		reviews.ChangesRequestedBy = []string{}
	} else {
		cp := make([]string, len(reviews.ChangesRequestedBy))
		copy(cp, reviews.ChangesRequestedBy)
		slices.Sort(cp)
		reviews.ChangesRequestedBy = slices.Compact(cp)
	}

	var ci *domain.CI
	if snap.CI != nil {
		c := *snap.CI
		if c.Failed == nil {
			c.Failed = []domain.FailedCheck{}
		}
		if c.Pipeline != nil {
			p := *c.Pipeline
			if p.Downstream == nil {
				p.Downstream = []domain.Downstream{}
			}
			c.Pipeline = &p
		}
		if c.Checks != nil {
			ch := *c.Checks
			c.Checks = &ch
		}
		ci = &c
	}

	threads := make([]domain.ThreadSummary, 0, len(snap.UnresolvedThreads))
	for _, t := range snap.UnresolvedThreads {
		threads = append(threads, domain.ThreadSummary{
			Author:   t.Author,
			ByYou:    t.Author == snap.Username,
			Path:     t.Path,
			Line:     t.Line,
			Outdated: t.Outdated,
			Snippet:  domain.Snippet(t.Body),
			URL:      t.URL,
		})
	}

	forge := snap.Forge
	if forge == "" {
		forge = ref.Forge
	}
	ended := snap.State == domain.StateMerged || snap.State == domain.StateClosed
	return domain.InspectOutput{
		Forge:             forge,
		URL:               ref.URL,
		State:             snap.State,
		Draft:             snap.Draft,
		Head:              snap.Head,
		Merge:             domain.Decide(*snap),
		CI:                ci,
		Reviews:           reviews,
		UnresolvedThreads: threads,
		Since:             since,
		Hints:             domain.RenderHints(domain.InspectSteps(ref.URL, since, ended)),
	}, nil
}
