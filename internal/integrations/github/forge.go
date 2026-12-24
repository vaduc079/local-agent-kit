package github

import (
	"cmp"
	"context"
	"errors"
	"fmt"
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
	ci, ciKey, missingChecks := toCI(read.CheckContexts, read.RequiredStatusCheckContexts, read.ChecksURL, ref.URL)
	projectHasCI := read.HasWorkflows || len(read.RequiredStatusCheckContexts) > 0 || len(read.CheckContexts) > 0

	return &domain.MrSnapshot{
		Forge:               domain.ForgeGitHub,
		Username:            read.Username,
		State:               mapState(read.State),
		Draft:               read.Draft,
		Head:                read.HeadRefOid,
		DetailedMergeStatus: mapMergeStatus(conflicts, read.Mergeable, read.MergeStateStatus, read.ReviewDecision, missingChecks),
		MissingChecks:       missingChecks,
		Conflicts:           conflicts,
		CI:                  ci,
		CIKey:               ciKey,
		ProjectHasCI:        projectHasCI,
		Reviews:             mapReviews(read.LatestOpinionatedReviews, read.ReviewDecision, read.RequiredApprovingReviewCount),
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
		return domain.StateOpen
	case "CLOSED":
		return domain.StateClosed
	case "MERGED":
		return domain.StateMerged
	default:
		return domain.MrState(strings.ToLower(state))
	}
}

func mapMergeStatus(conflicts bool, mergeable, mergeStateStatus, reviewDecision string, missingChecks []string) string {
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
		case "CHANGES_REQUESTED":
			return "changes_requested"
		case "REVIEW_REQUIRED":
			return "not_approved"
		}
		if len(missingChecks) > 0 {
			return "missing_checks"
		}
		return "blocked"
	case "":
		return "checking"
	default:
		return strings.ToLower(mergeStateStatus)
	}
}

func mapReviews(reviews []GQLOpinionatedReview, reviewDecision string, requiredCount *int) domain.Reviews {
	approvedBy := make([]string, 0)
	changesRequestedBy := make([]string, 0)
	seenApproved := make(map[string]struct{})
	seenChanges := make(map[string]struct{})
	for _, r := range reviews {
		if r.Author == nil || r.Author.Login == "" {
			continue
		}
		switch r.State {
		case "APPROVED":
			if _, dup := seenApproved[r.Author.Login]; !dup {
				seenApproved[r.Author.Login] = struct{}{}
				approvedBy = append(approvedBy, r.Author.Login)
			}
		case "CHANGES_REQUESTED":
			if _, dup := seenChanges[r.Author.Login]; !dup {
				seenChanges[r.Author.Login] = struct{}{}
				changesRequestedBy = append(changesRequestedBy, r.Author.Login)
			}
		}
	}
	slices.Sort(changesRequestedBy)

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

	return domain.Reviews{
		Approved:           approved,
		ApprovalsLeft:      approvalsLeft,
		ApprovedBy:         approvedBy,
		ChangesRequestedBy: changesRequestedBy,
	}
}

type checkBucket struct {
	count             int
	hasRunning        bool
	hasFailed         bool
	hasCanceled       bool
	hasManual         bool
	maxCheckID        int64
	maxFinishedAt     *string
	maxFinishedMicros int64
}

func (b *checkBucket) updateFinished(ts *string) {
	if ts == nil || *ts == "" {
		return
	}
	us, err := shared.ParseTimestamp(*ts)
	if err != nil {
		return
	}
	if us > b.maxFinishedMicros {
		b.maxFinishedMicros = us
		s := *ts
		b.maxFinishedAt = &s
	}
}

func (b *checkBucket) aggregate() (string, *string) {
	switch {
	case b.hasRunning:
		return "running", nil
	case b.hasFailed:
		return "failed", b.maxFinishedAt
	case b.hasCanceled:
		return "canceled", b.maxFinishedAt
	case b.hasManual:
		return "manual", b.maxFinishedAt
	default:
		return "success", b.maxFinishedAt
	}
}

func toCI(contexts []GQLCheckContext, requiredContexts []string, checksURL, prURL string) (*domain.CI, string, []string) {
	requiredSet := make(map[string]struct{}, len(requiredContexts))
	for _, name := range requiredContexts {
		if name != "" {
			requiredSet[name] = struct{}{}
		}
	}
	hasRequiredRules := len(requiredSet) > 0
	if !hasRequiredRules {
		for _, c := range contexts {
			if (c.TypeName == "CheckRun" || c.TypeName == "StatusContext") && c.IsRequired {
				hasRequiredRules = true
				break
			}
		}
	}

	url := checksURL
	if url == "" {
		url = prURL + "/checks"
	}

	all := checkBucket{maxFinishedMicros: -1}
	req := checkBucket{maxFinishedMicros: -1}
	var (
		passedCount  int
		failedCount  int
		pendingCount int
		failed       = make([]domain.FailedCheck, 0)
		seenNames    = make(map[string]struct{}, len(contexts))
	)

	recordOutcome := func(name string, id int64, isReq bool, outcome string, ts *string, failURL string) {
		seenNames[name] = struct{}{}
		all.count++
		if id > all.maxCheckID {
			all.maxCheckID = id
		}
		all.updateFinished(ts)
		if isReq {
			req.count++
			if id > req.maxCheckID {
				req.maxCheckID = id
			}
			req.updateFinished(ts)
		}

		switch outcome {
		case "running":
			pendingCount++
			all.hasRunning = true
			if isReq {
				req.hasRunning = true
			}
		case "manual":
			pendingCount++
			all.hasManual = true
			if isReq {
				req.hasManual = true
			}
		case "failed":
			failedCount++
			all.hasFailed = true
			if isReq {
				req.hasFailed = true
			}
			var reqPtr *bool
			if hasRequiredRules {
				v := isReq
				reqPtr = &v
			}
			failed = append(failed, domain.FailedCheck{Name: name, URL: failURL, Required: reqPtr})
		case "canceled":
			failedCount++
			all.hasCanceled = true
			if isReq {
				req.hasCanceled = true
			}
		default:
			passedCount++
		}
	}

	for _, c := range contexts {
		switch c.TypeName {
		case "StatusContext":
			_, listed := requiredSet[c.Context]
			isReq := c.IsRequired || listed
			ts := c.UpdatedAt
			if ts == nil || *ts == "" {
				ts = c.CreatedAt
			}
			outcome := "passed"
			switch c.State {
			case "PENDING", "EXPECTED":
				outcome = "running"
			case "FAILURE", "ERROR":
				outcome = "failed"
			}
			recordOutcome(c.Context, 0, isReq, outcome, ts, firstNonEmpty(c.TargetURL, nil, url))

		case "CheckRun":
			_, listed := requiredSet[c.Name]
			isReq := c.IsRequired || listed
			var id int64
			if c.DatabaseID != nil {
				id = *c.DatabaseID
			}
			outcome := "passed"
			if c.Status != "COMPLETED" {
				if c.Status == "WAITING" {
					outcome = "manual"
				} else {
					outcome = "running"
				}
			} else if c.Conclusion != nil {
				switch *c.Conclusion {
				case "FAILURE", "TIMED_OUT", "STARTUP_FAILURE":
					outcome = "failed"
				case "CANCELLED":
					outcome = "canceled"
				case "ACTION_REQUIRED":
					outcome = "manual"
				}
			}
			recordOutcome(c.Name, id, isReq, outcome, c.CompletedAt, firstNonEmpty(c.DetailsURL, c.URL, url))
		}
	}

	missingChecks := make([]string, 0)
	seenMissing := make(map[string]struct{})
	for _, name := range requiredContexts {
		if name == "" {
			continue
		}
		if _, ok := seenNames[name]; ok {
			continue
		}
		if _, dup := seenMissing[name]; dup {
			continue
		}
		seenMissing[name] = struct{}{}
		missingChecks = append(missingChecks, name)
	}

	if all.count == 0 {
		return nil, "", missingChecks
	}

	// When branch protection defines required checks, never let optional checks gate CI status or
	// fire ci_finished before any required check has reported.
	var (
		status     string
		finishedAt *string
		ciKey      string
	)
	switch {
	case hasRequiredRules && req.count == 0:
		status = "skipped"
		ciKey = "0:0"
	case hasRequiredRules:
		status, finishedAt = req.aggregate()
		ciKey = fmt.Sprintf("%d:%d", req.maxCheckID, req.count)
	default:
		status, finishedAt = all.aggregate()
		ciKey = fmt.Sprintf("%d:%d", all.maxCheckID, all.count)
	}

	return &domain.CI{
		Status:     status,
		URL:        url,
		FinishedAt: finishedAt,
		Failed:     failed,
		Checks: &domain.ChecksDetail{
			Total:   all.count,
			Passed:  passedCount,
			Failed:  failedCount,
			Pending: pendingCount,
		},
	}, ciKey, missingChecks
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
			outdated := t.IsOutdated
			out = append(out, domain.UnresolvedThread{
				Author:   authorLogin(c.Author),
				Path:     choosePath(t.Path, c.Path),
				Line:     chooseLine(t.Line, t.OriginalLine),
				Outdated: &outdated,
				Body:     c.Body,
				URL:      c.URL,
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

func chooseLine(primary, fallback *int) *int {
	if primary != nil {
		v := *primary
		return &v
	}
	if fallback != nil {
		v := *fallback
		return &v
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
