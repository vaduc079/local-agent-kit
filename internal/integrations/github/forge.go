package github

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/vaduc079/local-agent-kit/internal/mr"
	"github.com/vaduc079/local-agent-kit/internal/mr/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

// Forge implements mr.Forge over a direct HTTP/2 GitHub GraphQL Client.
type Forge struct {
	client *Client
}

func NewForge(client *Client) *Forge {
	return &Forge{client: client}
}

func (f *Forge) Read(ctx context.Context, ref domain.MrRef, opts mr.ReadOptions) (*domain.MrSnapshot, error) {
	owner, repo, ok := splitOwnerRepo(ref.Project)
	if !ok {
		return nil, domain.NewError(domain.ErrInvalidArgument, "Expected https://github.com/<owner>/<repo>/pull/<number>")
	}

	read, err := f.client.PullRequest(ctx, owner, repo, ref.IID, opts.NotesAfter)
	if err != nil {
		return nil, toMrError(err)
	}

	conflicts := read.Mergeable == "CONFLICTING" || read.MergeStateStatus == "DIRTY"
	pipeline := toPipeline(read.CheckContexts, read.ChecksURL, ref.URL)
	projectHasPipelines := read.HasWorkflows || len(read.RequiredStatusCheckContexts) > 0 || len(read.CheckContexts) > 0

	return &domain.MrSnapshot{
		Username:            read.Username,
		State:               mapState(read.State),
		Draft:               read.Draft,
		Head:                read.HeadRefOid,
		DetailedMergeStatus: mapMergeStatus(conflicts, read.Mergeable, read.MergeStateStatus, read.ReviewDecision),
		Conflicts:           conflicts,
		Pipeline:            pipeline,
		ProjectHasPipelines: projectHasPipelines,
		Approvals:           mapApprovals(read.LatestOpinionatedReviews, read.ReviewDecision, read.RequiredApprovingReviewCount),
		UnresolvedThreads:   mapUnresolvedThreads(read.ReviewThreads),
		Notes:               mapNotes(read.Comments, read.Reviews, read.ReviewThreads),
	}, nil
}

func splitOwnerRepo(project string) (owner, repo string, ok bool) {
	owner, repo, ok = strings.Cut(project, "/")
	if !ok || owner == "" || repo == "" || strings.Contains(repo, "/") {
		return "", "", false
	}
	return owner, repo, true
}

func mapState(state string) domain.MrState {
	switch state {
	case "OPEN":
		return domain.StateOpened
	case "CLOSED":
		return domain.StateClosed
	case "MERGED":
		return domain.StateMerged
	default:
		return domain.MrState(strings.ToLower(state))
	}
}

func mapMergeStatus(conflicts bool, mergeable, mergeStateStatus, reviewDecision string) string {
	if conflicts {
		return "conflict"
	}
	if mergeable == "UNKNOWN" || mergeStateStatus == "UNKNOWN" {
		return "checking"
	}
	switch mergeStateStatus {
	case "CLEAN", "HAS_HOOKS", "UNSTABLE":
		return "mergeable"
	case "BEHIND":
		return "behind"
	case "BLOCKED":
		switch reviewDecision {
		case "REVIEW_REQUIRED":
			return "not_approved"
		case "CHANGES_REQUESTED":
			return "changes_requested"
		default:
			return "blocked"
		}
	case "":
		return "checking"
	default:
		return strings.ToLower(mergeStateStatus)
	}
}

func mapApprovals(reviews []GQLOpinionatedReview, reviewDecision string, requiredCount *int) domain.Approvals {
	approvedBy := make([]string, 0)
	seen := make(map[string]struct{})
	for _, r := range reviews {
		if r.State != "APPROVED" || r.Author == nil || r.Author.Login == "" {
			continue
		}
		if _, dup := seen[r.Author.Login]; dup {
			continue
		}
		seen[r.Author.Login] = struct{}{}
		approvedBy = append(approvedBy, r.Author.Login)
	}

	required := 0
	if requiredCount != nil && *requiredCount > 0 {
		required = *requiredCount
	}

	var approved bool
	switch reviewDecision {
	case "APPROVED":
		approved = true
	case "REVIEW_REQUIRED", "CHANGES_REQUESTED":
		approved = false
	default:
		approved = required == 0 || len(approvedBy) >= required
	}

	approvalsLeft := 0
	if !approved {
		if required > len(approvedBy) {
			approvalsLeft = required - len(approvedBy)
		}
		if reviewDecision == "REVIEW_REQUIRED" && approvalsLeft == 0 {
			approvalsLeft = 1
		}
	}

	return domain.Approvals{
		Approved:      approved,
		ApprovalsLeft: approvalsLeft,
		ApprovedBy:    approvedBy,
	}
}

func toPipeline(contexts []GQLCheckContext, checksURL, prURL string) *domain.Pipeline {
	if len(contexts) == 0 {
		return nil
	}

	url := checksURL
	if url == "" {
		url = prURL + "/checks"
	}

	var (
		seenChecks        int
		hasRunning        bool
		hasFailed         bool
		hasCanceled       bool
		hasManual         bool
		failedJobs        = make([]domain.Job, 0)
		maxWorkflowRunID  int64
		maxCheckSuiteID   int64
		maxCheckRunID     int64
		maxFinishedAt     *string
		maxFinishedMicros int64 = -1
	)

	updateFinished := func(ts *string) {
		if ts == nil || *ts == "" {
			return
		}
		us, err := shared.ParseTimestamp(*ts)
		if err != nil {
			return
		}
		if us > maxFinishedMicros {
			maxFinishedMicros = us
			s := *ts
			maxFinishedAt = &s
		}
	}

	for _, c := range contexts {
		switch c.TypeName {
		case "StatusContext":
			seenChecks++
			if c.UpdatedAt != nil && *c.UpdatedAt != "" {
				updateFinished(c.UpdatedAt)
			} else {
				updateFinished(c.CreatedAt)
			}
			switch c.State {
			case "PENDING", "EXPECTED":
				hasRunning = true
			case "FAILURE", "ERROR":
				hasFailed = true
				failedJobs = append(failedJobs, domain.Job{
					Name: c.Context,
					URL:  firstNonEmpty(c.TargetURL, nil, url),
				})
			}

		case "CheckRun":
			seenChecks++
			if c.CheckSuite != nil {
				if c.CheckSuite.WorkflowRun != nil && c.CheckSuite.WorkflowRun.DatabaseID != nil {
					maxWorkflowRunID = max(maxWorkflowRunID, *c.CheckSuite.WorkflowRun.DatabaseID)
				}
				if c.CheckSuite.DatabaseID != nil {
					maxCheckSuiteID = max(maxCheckSuiteID, *c.CheckSuite.DatabaseID)
				}
			}
			if c.DatabaseID != nil {
				maxCheckRunID = max(maxCheckRunID, *c.DatabaseID)
			}

			updateFinished(c.CompletedAt)

			if c.Status != "COMPLETED" {
				if c.Status == "WAITING" {
					hasManual = true
				} else {
					hasRunning = true
				}
				continue
			}

			conclusion := ""
			if c.Conclusion != nil {
				conclusion = *c.Conclusion
			}
			switch conclusion {
			case "FAILURE", "TIMED_OUT", "STARTUP_FAILURE":
				hasFailed = true
				failedJobs = append(failedJobs, domain.Job{
					Name: c.Name,
					URL:  firstNonEmpty(c.DetailsURL, c.URL, url),
				})
			case "CANCELLED":
				hasCanceled = true
			case "ACTION_REQUIRED":
				hasManual = true
			}
		}
	}

	if seenChecks == 0 {
		return nil
	}

	var (
		status     string
		finishedAt *string
	)
	switch {
	case hasRunning:
		status = "running"
	case hasFailed:
		status = "failed"
		finishedAt = maxFinishedAt
	case hasCanceled:
		status = "canceled"
		finishedAt = maxFinishedAt
	case hasManual:
		status = "manual"
		finishedAt = maxFinishedAt
	default:
		status = "success"
		finishedAt = maxFinishedAt
	}

	id := maxWorkflowRunID
	if id == 0 {
		id = maxCheckSuiteID
	}
	if id == 0 {
		id = maxCheckRunID
	}

	return &domain.Pipeline{
		ID:         id,
		Status:     status,
		URL:        url,
		FinishedAt: finishedAt,
		FailedJobs: failedJobs,
		Downstream: []domain.Downstream{},
	}
}

func mapUnresolvedThreads(threads []ReviewThreadRead) []domain.UnresolvedThread {
	out := make([]domain.UnresolvedThread, 0)
	for _, t := range threads {
		if t.IsResolved {
			continue
		}
		for _, c := range t.Comments {
			if c.State == "PENDING" {
				continue
			}
			out = append(out, domain.UnresolvedThread{
				Author: authorLogin(c.Author),
				Path:   choosePath(t.Path, c.Path),
				Body:   c.Body,
				URL:    c.URL,
			})
			break
		}
	}
	return out
}

func mapNotes(comments []GQLComment, reviews []GQLReview, threads []ReviewThreadRead) []domain.Note {
	type timedNote struct {
		note domain.Note
		us   int64
	}
	seen := make(map[string]struct{}, len(comments)+len(reviews))
	items := make([]timedNote, 0, len(comments)+len(reviews))

	add := func(n domain.Note) {
		if _, dup := seen[n.ID]; dup {
			return
		}
		seen[n.ID] = struct{}{}
		us, _ := shared.ParseTimestamp(n.CreatedAt)
		items = append(items, timedNote{note: n, us: us})
	}

	for _, c := range comments {
		add(domain.Note{
			ID:        c.ID,
			Author:    authorLogin(c.Author),
			Body:      c.Body,
			URL:       c.URL,
			CreatedAt: c.CreatedAt,
			EditedAt:  editedTimestamp(c.CreatedAt, c.LastEditedAt),
		})
	}

	for _, r := range reviews {
		if r.State == "PENDING" || strings.TrimSpace(r.Body) == "" {
			continue
		}
		createdAt := r.CreatedAt
		if r.SubmittedAt != nil && *r.SubmittedAt != "" {
			createdAt = *r.SubmittedAt
		}
		add(domain.Note{
			ID:        r.ID,
			Author:    authorLogin(r.Author),
			Body:      r.Body,
			URL:       r.URL,
			CreatedAt: createdAt,
			EditedAt:  editedTimestamp(createdAt, r.LastEditedAt),
		})
	}

	for _, t := range threads {
		ts := domain.ThreadUnresolved
		if t.IsResolved {
			ts = domain.ThreadResolved
		}
		for _, c := range t.Comments {
			if c.State == "PENDING" {
				continue
			}
			// Prefer publishedAt (when the review became visible) over createdAt (when the pending draft was started).
			createdAt := c.CreatedAt
			if c.PublishedAt != nil && *c.PublishedAt != "" {
				createdAt = *c.PublishedAt
			}
			threadStatus := ts
			add(domain.Note{
				ID:        c.ID,
				Author:    authorLogin(c.Author),
				Path:      choosePath(t.Path, c.Path),
				Body:      c.Body,
				URL:       c.URL,
				CreatedAt: createdAt,
				EditedAt:  editedTimestamp(createdAt, c.LastEditedAt),
				Thread:    &threadStatus,
			})
		}
	}

	slices.SortFunc(items, func(a, b timedNote) int {
		if c := cmp.Compare(a.us, b.us); c != 0 {
			return c
		}
		return cmp.Compare(a.note.ID, b.note.ID)
	})

	notes := make([]domain.Note, len(items))
	for i, it := range items {
		notes[i] = it.note
	}
	return notes
}

func authorLogin(a *GQLAuthor) string {
	if a == nil {
		return ""
	}
	return a.Login
}

func choosePath(primary, fallback *string) *string {
	if primary != nil && *primary != "" {
		p := *primary
		return &p
	}
	if fallback != nil && *fallback != "" {
		p := *fallback
		return &p
	}
	return nil
}

func editedTimestamp(createdAt string, lastEditedAt *string) *string {
	if lastEditedAt == nil || *lastEditedAt == "" {
		return nil
	}
	createdUs, err1 := shared.ParseTimestamp(createdAt)
	editedUs, err2 := shared.ParseTimestamp(*lastEditedAt)
	// Ignore pre-submission edits so noteTime does not rewind before publishedAt/submittedAt.
	if err1 != nil || err2 != nil || editedUs <= createdUs {
		return nil
	}
	s := *lastEditedAt
	return &s
}

func firstNonEmpty(a, b *string, fallback string) string {
	if a != nil && *a != "" {
		return *a
	}
	if b != nil && *b != "" {
		return *b
	}
	return fallback
}

func toMrError(err error) *domain.MrError {
	var ge *GitHubError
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
