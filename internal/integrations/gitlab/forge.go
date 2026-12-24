package gitlab

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/vaduc079/local-agent-kit/internal/mr"
	"github.com/vaduc079/local-agent-kit/internal/mr/domain"
)

const gitlabWebBase = "https://gitlab.com"

// Forge implements mr.Forge over a direct HTTP/2 GitLab Client.
type Forge struct {
	client *Client
}

func NewForge(client *Client) *Forge {
	return &Forge{client: client}
}

func (f *Forge) Read(ctx context.Context, ref domain.MrRef, opts mr.ReadOptions) (*domain.MrSnapshot, error) {
	read, err := f.client.MergeRequest(ctx, ref.Project, ref.IID, opts.NotesAfter)
	if err != nil {
		return nil, toMrError(err)
	}

	head := read.DiffHeadSha
	mergeRefs := map[string]bool{
		fmt.Sprintf("refs/merge-requests/%d/merge", ref.IID): true,
		fmt.Sprintf("refs/merge-requests/%d/train", ref.IID): true,
	}

	var selected *GQLPipeline
	if read.HeadPipeline != nil {
		ok, err := f.testsHead(ctx, ref.Project, head, mergeRefs, read.HeadPipeline.SHA, read.HeadPipeline.Ref)
		if err != nil {
			return nil, toMrError(err)
		}
		if ok {
			selected = read.HeadPipeline
		}
	}

	// `headPipeline` is sometimes null although a pipeline ran on the head; the MR's pipeline list has it.
	if selected == nil && read.State == domain.StateOpen {
		candidate, err := f.findMatchingCandidate(ctx, ref.Project, head, mergeRefs, read.Pipelines)
		if err != nil {
			return nil, toMrError(err)
		}
		if candidate != nil {
			p, err := f.client.Pipeline(ctx, ref.Project, ref.IID, candidate.ID)
			if err != nil {
				return nil, toMrError(err)
			}
			selected = p
		}
	}

	var (
		ci    *domain.CI
		ciKey string
	)
	if selected != nil {
		c, key, err := toCI(selected)
		if err != nil {
			return nil, toMrError(err)
		}
		ci = &c
		ciKey = key
	}

	approvalsLeft := 0
	if read.ApprovalsLeft != nil {
		approvalsLeft = *read.ApprovalsLeft
	}
	approvedBy := read.ApprovedBy
	if approvedBy == nil {
		approvedBy = []string{}
	}
	changesRequestedBy := read.ChangesRequestedBy
	if changesRequestedBy == nil {
		changesRequestedBy = []string{}
	}

	unresolvedThreads := make([]domain.UnresolvedThread, 0)
	for _, d := range read.Discussions {
		if !d.Resolvable || d.Resolved || len(d.Notes.Nodes) == 0 {
			continue
		}
		n := d.Notes.Nodes[0]
		author := ""
		if n.Author != nil {
			author = n.Author.Username
		}
		var path *string
		var line *int
		if n.Position != nil {
			p := n.Position.FilePath
			path = &p
			if n.Position.NewLine != nil {
				v := *n.Position.NewLine
				line = &v
			} else if n.Position.OldLine != nil {
				v := *n.Position.OldLine
				line = &v
			}
		}
		unresolvedThreads = append(unresolvedThreads, domain.UnresolvedThread{
			Author: author,
			Path:   path,
			Line:   line,
			Body:   n.Body,
			URL:    n.URL,
		})
	}

	notes := make([]domain.Note, 0, len(read.Notes))
	for _, n := range read.Notes {
		if n.System {
			continue
		}
		author := ""
		if n.Author != nil {
			author = n.Author.Username
		}
		var path *string
		if n.Position != nil {
			p := n.Position.FilePath
			path = &p
		}
		// GitLab sets `lastEditedAt` to `createdAt` on a note never edited (exact string equality).
		var editedAt *string
		if n.LastEditedAt != nil && *n.LastEditedAt != n.CreatedAt {
			s := *n.LastEditedAt
			editedAt = &s
		}
		var resolvedAt *string
		if n.ResolvedAt != nil {
			s := *n.ResolvedAt
			resolvedAt = &s
		}
		var thread *domain.ThreadStatus
		if n.Discussion != nil && n.Discussion.Resolvable {
			ts := domain.ThreadUnresolved
			if n.Discussion.Resolved {
				ts = domain.ThreadResolved
			}
			thread = &ts
		}
		notes = append(notes, domain.Note{
			ID:         gidNumber(n.ID),
			Author:     author,
			Path:       path,
			Body:       n.Body,
			URL:        n.URL,
			CreatedAt:  n.CreatedAt,
			EditedAt:   editedAt,
			ResolvedAt: resolvedAt,
			Thread:     thread,
		})
	}

	snapshot := &domain.MrSnapshot{
		Forge:               domain.ForgeGitLab,
		Username:            read.Username,
		State:               read.State,
		Draft:               read.Draft,
		Head:                head,
		DetailedMergeStatus: strings.ToLower(read.DetailedMergeStatus),
		Conflicts:           read.Conflicts,
		CI:                  ci,
		CIKey:               ciKey,
		ProjectHasCI:        read.ProjectHasPipelines,
		Reviews: domain.Reviews{
			Approved:           read.Approved,
			ApprovalsLeft:      approvalsLeft,
			ApprovedBy:         approvedBy,
			ChangesRequestedBy: changesRequestedBy,
		},
		UnresolvedThreads: unresolvedThreads,
		Notes:             notes,
	}
	return snapshot, nil
}

func (f *Forge) testsHead(ctx context.Context, project, head string, mergeRefs map[string]bool, sha string, ref *string) (bool, error) {
	if sha == head {
		return true, nil
	}
	if ref == nil || !mergeRefs[*ref] {
		return false, nil
	}
	parents, err := f.client.CommitParents(ctx, project, sha)
	if err != nil {
		// GitLab prunes old merge-ref commits; a missing one cannot test the head.
		if isGitLabNotFound(err) {
			return false, nil
		}
		return false, err
	}
	return slices.Contains(parents, head), nil
}

// findMatchingCandidate scans MR pipeline candidates in batches of CommitParentsBatch (8),
// fetching uncached merge-ref commitParents concurrently within each batch while inspecting
// results in strict ascending index order so the newest matching candidate always wins.
func (f *Forge) findMatchingCandidate(
	ctx context.Context,
	project, head string,
	mergeRefs map[string]bool,
	candidates []GQLCandidate,
) (*GQLCandidate, error) {
	for start := 0; start < len(candidates); start += CommitParentsBatch {
		end := min(start+CommitParentsBatch, len(candidates))
		batch := candidates[start:end]

		// Stop batch work at the first direct head-SHA match since nothing after it can win.
		limit := len(batch)
		for i, c := range batch {
			if c.SHA == head {
				limit = i + 1
				break
			}
		}

		parentsList := make([][]string, limit)
		errs := make([]error, limit)
		var wg sync.WaitGroup

		for i := 0; i < limit; i++ {
			c := batch[i]
			if c.SHA == head || c.Ref == nil || !mergeRefs[*c.Ref] {
				continue
			}
			wg.Add(1)
			go func(idx int, sha string) {
				defer wg.Done()
				parents, err := f.client.CommitParents(ctx, project, sha)
				parentsList[idx] = parents
				errs[idx] = err
			}(i, c.SHA)
		}
		wg.Wait()

		for i := 0; i < limit; i++ {
			c := batch[i]
			if c.SHA == head {
				found := c
				return &found, nil
			}
			if c.Ref == nil || !mergeRefs[*c.Ref] {
				continue
			}
			if errs[i] != nil {
				if isGitLabNotFound(errs[i]) {
					continue
				}
				return nil, errs[i]
			}
			if slices.Contains(parentsList[i], head) {
				found := c
				return &found, nil
			}
		}
	}
	return nil, nil
}

// gidNumber turns `gid://gitlab/Ci::Pipeline/123` into `123`.
func gidNumber(gid string) string {
	idx := strings.LastIndexByte(gid, '/')
	if idx == -1 {
		return gid
	}
	return gid[idx+1:]
}

func toCI(p *GQLPipeline) (domain.CI, string, error) {
	idStr := gidNumber(p.ID)
	id, err := strconv.ParseInt(idStr, 10, 64)
	if err != nil {
		return domain.CI{}, "", undecodableErr("pipeline", fmt.Sprintf("invalid pipeline id %q: %v", p.ID, err))
	}
	pipelineURL := gitlabWebBase + p.Path

	failed := make([]domain.FailedCheck, 0)
	downstream := make([]domain.Downstream, 0)
	for _, j := range p.Jobs.Nodes {
		if j.Status != nil && *j.Status == "FAILED" && !j.AllowFailure {
			jobURL := pipelineURL
			if j.WebPath != nil {
				jobURL = gitlabWebBase + *j.WebPath
			}
			failed = append(failed, domain.FailedCheck{Name: j.Name, URL: jobURL})
		}
		if j.Kind == "BRIDGE" {
			// A manual bridge has started no pipeline yet, so its own status stands in.
			status := "created"
			if j.DownstreamPipeline != nil && j.DownstreamPipeline.Status != "" {
				status = j.DownstreamPipeline.Status
			} else if j.Status != nil && *j.Status != "" {
				status = *j.Status
			}
			downstream = append(downstream, domain.Downstream{
				Job:    j.Name,
				Status: strings.ToLower(status),
			})
		}
	}

	var finishedAt *string
	if p.FinishedAt != nil {
		s := *p.FinishedAt
		finishedAt = &s
	}

	return domain.CI{
		Status:     strings.ToLower(p.Status),
		URL:        pipelineURL,
		FinishedAt: finishedAt,
		Failed:     failed,
		Pipeline: &domain.PipelineDetail{
			ID:         id,
			Downstream: downstream,
		},
	}, idStr, nil
}

func isGitLabNotFound(err error) bool {
	var ge *GitLabError
	return errors.As(err, &ge) && ge.Kind == KindNotFound
}

func toMrError(err error) *domain.MrError {
	var ge *GitLabError
	if errors.As(err, &ge) {
		switch ge.Kind {
		case KindNotFound:
			return domain.NewError(domain.ErrNotFound, ge.Message)
		case KindUnavailable:
			return domain.NewError(domain.ErrForgeUnavailable, ge.Message)
		default:
			return domain.NewError(domain.ErrForgeError, ge.Message)
		}
	}
	return domain.NewError(domain.ErrForgeError, err.Error())
}
