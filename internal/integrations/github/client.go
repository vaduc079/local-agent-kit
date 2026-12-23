package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/vaduc079/local-agent-kit/internal/shared"
)

const (
	DefaultBaseURL     = "https://api.github.com"
	NotLoggedInMessage = "gh is not logged in to github.com. Run `gh auth login --hostname github.com`, " +
		"or fix or unset GH_TOKEN or GITHUB_TOKEN if one is set."

	MaxCommentPages       = 10
	MaxReviewPages        = 10
	MaxThreadPages        = 10
	MaxThreadCommentPages = 10
	MaxCheckPages         = 10

	maxResponseBytes = 16 << 20 // 16 MiB cap on HTTP response bodies
)

type ErrorKind string

const (
	KindNotFound    ErrorKind = "not_found"
	KindUnavailable ErrorKind = "unavailable"
	KindFailed      ErrorKind = "failed"
)

type GitHubError struct {
	Kind    ErrorKind
	Message string
}

func (e *GitHubError) Error() string {
	return e.Message
}

type ClientOption func(*Client)

func WithBaseURL(baseURL string) ClientOption {
	return func(c *Client) {
		c.baseURL = strings.TrimRight(baseURL, "/")
	}
}

func WithHTTPClient(hc *http.Client) ClientOption {
	return func(c *Client) {
		if hc != nil {
			c.http = hc
		}
	}
}

type Client struct {
	baseURL string
	http    *http.Client
	tokens  TokenProvider
}

func NewClient(tokens TokenProvider, opts ...ClientOption) *Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 32
	transport.MaxIdleConnsPerHost = 16
	transport.IdleConnTimeout = 90 * time.Second
	transport.TLSHandshakeTimeout = 10 * time.Second
	transport.ResponseHeaderTimeout = 30 * time.Second
	transport.ForceAttemptHTTP2 = true

	c := &Client{
		baseURL: DefaultBaseURL,
		http:    &http.Client{Transport: transport, Timeout: 60 * time.Second},
		tokens:  tokens,
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

const (
	gqlCheckContextFields = `__typename
  ... on CheckRun {
    databaseId name status conclusion completedAt detailsUrl url
    checkSuite { databaseId workflowRun { databaseId url } }
  }
  ... on StatusContext {
    id context state targetUrl createdAt updatedAt
  }`
	gqlChecksFields         = `pageInfo { hasNextPage endCursor } nodes { ` + gqlCheckContextFields + ` }`
	gqlCommentFields        = `id body createdAt lastEditedAt url author { login }`
	gqlCommentsFields       = `pageInfo { hasPreviousPage startCursor } nodes { ` + gqlCommentFields + ` }`
	gqlReviewFields         = `id state body submittedAt createdAt lastEditedAt url author { login }`
	gqlReviewsFields        = `pageInfo { hasPreviousPage startCursor } nodes { ` + gqlReviewFields + ` }`
	gqlThreadCommentFields  = `id state body createdAt lastEditedAt url path author { login }`
	gqlThreadCommentsFields = `pageInfo { hasNextPage endCursor } nodes { ` + gqlThreadCommentFields + ` }`
	gqlThreadsFields        = `pageInfo { hasNextPage endCursor }
  nodes { id isResolved path comments(first: 100) { ` + gqlThreadCommentsFields + ` } }`

	prQuery = `query($owner: String!, $repo: String!, $number: Int!) {
  viewer { login }
  repository(owner: $owner, name: $repo) {
    workflows: object(expression: "HEAD:.github/workflows") { ... on Tree { entries { name } } }
    pullRequest(number: $number) {
      state isDraft headRefOid checksUrl mergeable mergeStateStatus reviewDecision
      baseRef { refUpdateRule { requiredApprovingReviewCount requiredStatusCheckContexts } }
      latestOpinionatedReviews(first: 100) { nodes { state author { login } } }
      statusCheckRollup { state contexts(first: 100) { ` + gqlChecksFields + ` } }
      comments(last: 100) { ` + gqlCommentsFields + ` }
      reviews(last: 100) { ` + gqlReviewsFields + ` }
      reviewThreads(first: 100) { ` + gqlThreadsFields + ` }
    }
  }
}`

	commentsQuery = `query($owner: String!, $repo: String!, $number: Int!, $before: String!) {
  repository(owner: $owner, name: $repo) { pullRequest(number: $number) { comments(last: 100, before: $before) { ` + gqlCommentsFields + ` } } }
}`

	reviewsQuery = `query($owner: String!, $repo: String!, $number: Int!, $before: String!) {
  repository(owner: $owner, name: $repo) { pullRequest(number: $number) { reviews(last: 100, before: $before) { ` + gqlReviewsFields + ` } } }
}`

	threadsQuery = `query($owner: String!, $repo: String!, $number: Int!, $after: String!) {
  repository(owner: $owner, name: $repo) { pullRequest(number: $number) { reviewThreads(first: 100, after: $after) { ` + gqlThreadsFields + ` } } }
}`

	threadCommentsQuery = `query($id: ID!, $after: String!) {
  node(id: $id) { ... on PullRequestReviewThread { comments(first: 100, after: $after) { ` + gqlThreadCommentsFields + ` } } }
}`

	checksQuery = `query($owner: String!, $repo: String!, $number: Int!, $after: String!) {
  repository(owner: $owner, name: $repo) { pullRequest(number: $number) { statusCheckRollup { contexts(first: 100, after: $after) { ` + gqlChecksFields + ` } } } }
}`
)

// GraphQL response models.

type GQLAuthor struct {
	Login string `json:"login"`
}

type GQLCheckContext struct {
	TypeName    string  `json:"__typename"`
	DatabaseID  *int64  `json:"databaseId"`
	Name        string  `json:"name"`
	Status      string  `json:"status"`
	Conclusion  *string `json:"conclusion"`
	CompletedAt *string `json:"completedAt"`
	DetailsURL  *string `json:"detailsUrl"`
	URL         *string `json:"url"`
	CheckSuite  *struct {
		DatabaseID  *int64 `json:"databaseId"`
		WorkflowRun *struct {
			DatabaseID *int64 `json:"databaseId"`
			URL        string `json:"url"`
		} `json:"workflowRun"`
	} `json:"checkSuite"`

	// StatusContext fields
	ID        string  `json:"id"`
	Context   string  `json:"context"`
	State     string  `json:"state"`
	TargetURL *string `json:"targetUrl"`
	CreatedAt *string `json:"createdAt"`
	UpdatedAt *string `json:"updatedAt"`
}

type gqlChecksPage struct {
	PageInfo struct {
		HasNextPage bool    `json:"hasNextPage"`
		EndCursor   *string `json:"endCursor"`
	} `json:"pageInfo"`
	Nodes []GQLCheckContext `json:"nodes"`
}

type GQLComment struct {
	ID           string     `json:"id"`
	Body         string     `json:"body"`
	CreatedAt    string     `json:"createdAt"`
	LastEditedAt *string    `json:"lastEditedAt"`
	URL          string     `json:"url"`
	Author       *GQLAuthor `json:"author"`
}

type gqlCommentsPage struct {
	PageInfo struct {
		HasPreviousPage bool    `json:"hasPreviousPage"`
		StartCursor     *string `json:"startCursor"`
	} `json:"pageInfo"`
	Nodes []GQLComment `json:"nodes"`
}

type GQLReview struct {
	ID           string     `json:"id"`
	State        string     `json:"state"`
	Body         string     `json:"body"`
	SubmittedAt  *string    `json:"submittedAt"`
	CreatedAt    string     `json:"createdAt"`
	LastEditedAt *string    `json:"lastEditedAt"`
	URL          string     `json:"url"`
	Author       *GQLAuthor `json:"author"`
}

type gqlReviewsPage struct {
	PageInfo struct {
		HasPreviousPage bool    `json:"hasPreviousPage"`
		StartCursor     *string `json:"startCursor"`
	} `json:"pageInfo"`
	Nodes []GQLReview `json:"nodes"`
}

type GQLThreadComment struct {
	ID           string     `json:"id"`
	State        string     `json:"state"`
	Body         string     `json:"body"`
	CreatedAt    string     `json:"createdAt"`
	LastEditedAt *string    `json:"lastEditedAt"`
	URL          string     `json:"url"`
	Path         *string    `json:"path"`
	Author       *GQLAuthor `json:"author"`
}

type gqlThreadCommentsPage struct {
	PageInfo struct {
		HasNextPage bool    `json:"hasNextPage"`
		EndCursor   *string `json:"endCursor"`
	} `json:"pageInfo"`
	Nodes []GQLThreadComment `json:"nodes"`
}

type GQLReviewThread struct {
	ID         string                 `json:"id"`
	IsResolved bool                   `json:"isResolved"`
	Path       *string                `json:"path"`
	Comments   *gqlThreadCommentsPage `json:"comments"`
}

type gqlThreadsPage struct {
	PageInfo struct {
		HasNextPage bool    `json:"hasNextPage"`
		EndCursor   *string `json:"endCursor"`
	} `json:"pageInfo"`
	Nodes []GQLReviewThread `json:"nodes"`
}

type GQLOpinionatedReview struct {
	State  string     `json:"state"`
	Author *GQLAuthor `json:"author"`
}

type gqlPullRequest struct {
	State            string  `json:"state"`
	IsDraft          bool    `json:"isDraft"`
	HeadRefOid       string  `json:"headRefOid"`
	ChecksURL        string  `json:"checksUrl"`
	Mergeable        string  `json:"mergeable"`
	MergeStateStatus string  `json:"mergeStateStatus"`
	ReviewDecision   *string `json:"reviewDecision"`
	BaseRef          *struct {
		RefUpdateRule *struct {
			RequiredApprovingReviewCount *int     `json:"requiredApprovingReviewCount"`
			RequiredStatusCheckContexts  []string `json:"requiredStatusCheckContexts"`
		} `json:"refUpdateRule"`
	} `json:"baseRef"`
	LatestOpinionatedReviews *struct {
		Nodes []GQLOpinionatedReview `json:"nodes"`
	} `json:"latestOpinionatedReviews"`
	StatusCheckRollup *struct {
		State    string         `json:"state"`
		Contexts *gqlChecksPage `json:"contexts"`
	} `json:"statusCheckRollup"`
	Comments      *gqlCommentsPage `json:"comments"`
	Reviews       *gqlReviewsPage  `json:"reviews"`
	ReviewThreads *gqlThreadsPage  `json:"reviewThreads"`
}

type gqlPRResponse struct {
	Viewer *struct {
		Login string `json:"login"`
	} `json:"viewer"`
	Repository *struct {
		Workflows *struct {
			Entries []struct {
				Name string `json:"name"`
			} `json:"entries"`
		} `json:"workflows"`
		PullRequest *gqlPullRequest `json:"pullRequest"`
	} `json:"repository"`
}

type gqlCommentsResponse struct {
	Repository *struct {
		PullRequest *struct {
			Comments *gqlCommentsPage `json:"comments"`
		} `json:"pullRequest"`
	} `json:"repository"`
}

type gqlReviewsResponse struct {
	Repository *struct {
		PullRequest *struct {
			Reviews *gqlReviewsPage `json:"reviews"`
		} `json:"pullRequest"`
	} `json:"repository"`
}

type gqlThreadsResponse struct {
	Repository *struct {
		PullRequest *struct {
			ReviewThreads *gqlThreadsPage `json:"reviewThreads"`
		} `json:"pullRequest"`
	} `json:"repository"`
}

type gqlThreadCommentsResponse struct {
	Node *struct {
		Comments *gqlThreadCommentsPage `json:"comments"`
	} `json:"node"`
}

type gqlChecksResponse struct {
	Repository *struct {
		PullRequest *struct {
			StatusCheckRollup *struct {
				Contexts *gqlChecksPage `json:"contexts"`
			} `json:"statusCheckRollup"`
		} `json:"pullRequest"`
	} `json:"repository"`
}

// ReviewThreadRead holds a review thread with all its paginated comments.
type ReviewThreadRead struct {
	ID         string
	IsResolved bool
	Path       *string
	Comments   []GQLThreadComment
}

// PullRequestRead holds the fully paginated GraphQL read for one GitHub pull request.
type PullRequestRead struct {
	Username                     string
	HasWorkflows                 bool
	State                        string
	Draft                        bool
	HeadRefOid                   string
	ChecksURL                    string
	Mergeable                    string
	MergeStateStatus             string
	ReviewDecision               string
	RequiredApprovingReviewCount *int
	RequiredStatusCheckContexts  []string
	LatestOpinionatedReviews     []GQLOpinionatedReview
	CheckContexts                []GQLCheckContext
	Comments                     []GQLComment       // oldest first
	Reviews                      []GQLReview        // oldest first
	ReviewThreads                []ReviewThreadRead // page order
}

// PullRequest fetches a pull request and paginates checks, review threads (plus per-thread comments),
// and (when notesAfter != "") comments and reviews in parallel.
func (c *Client) PullRequest(ctx context.Context, owner, repo string, number int64, notesAfter string) (*PullRequestRead, error) {
	vars := map[string]any{
		"owner":  owner,
		"repo":   repo,
		"number": number,
	}
	var data gqlPRResponse
	if err := c.graphql(ctx, "pull request", prQuery, vars, &data); err != nil {
		if ge, ok := err.(*GitHubError); ok && ge.Kind == KindNotFound {
			return nil, notFoundErr(owner, repo, number)
		}
		return nil, err
	}
	if data.Viewer == nil || data.Viewer.Login == "" {
		c.invalidateToken()
		return nil, &GitHubError{Kind: KindUnavailable, Message: NotLoggedInMessage}
	}
	if data.Repository == nil || data.Repository.PullRequest == nil {
		return nil, notFoundErr(owner, repo, number)
	}
	pr := data.Repository.PullRequest
	if !isValidPRState(pr.State) ||
		pr.LatestOpinionatedReviews == nil ||
		pr.Comments == nil ||
		pr.Reviews == nil ||
		pr.ReviewThreads == nil {
		return nil, undecodableErr("pull request", "missing required pull request fields")
	}
	if pr.HeadRefOid == "" {
		return nil, noHeadCommitErr(owner, repo, number)
	}
	if err := validateCommentsTimestamps(pr.Comments.Nodes); err != nil {
		return nil, undecodableErr("pull request", err.Error())
	}
	if err := validateReviewsTimestamps(pr.Reviews.Nodes); err != nil {
		return nil, undecodableErr("pull request", err.Error())
	}
	if err := validateThreadsTimestamps(pr.ReviewThreads.Nodes); err != nil {
		return nil, undecodableErr("pull request", err.Error())
	}
	if pr.StatusCheckRollup != nil && pr.StatusCheckRollup.Contexts != nil {
		if err := validateChecksTimestamps(pr.StatusCheckRollup.Contexts.Nodes); err != nil {
			return nil, undecodableErr("pull request", err.Error())
		}
	}

	var cutoff int64
	if notesAfter != "" {
		var err error
		cutoff, err = shared.ParseTimestamp(notesAfter)
		if err != nil {
			return nil, &GitHubError{Kind: KindFailed, Message: fmt.Sprintf("invalid notesAfter timestamp: %v", err)}
		}
	}

	pctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		commentPages = [][]GQLComment{pr.Comments.Nodes}
		reviewPages  = [][]GQLReview{pr.Reviews.Nodes}
		threadPages  = [][]GQLReviewThread{pr.ReviewThreads.Nodes}
		checkPages   [][]GQLCheckContext
		firstErr     error
		errOnce      sync.Once
		wg           sync.WaitGroup
	)
	if pr.StatusCheckRollup != nil && pr.StatusCheckRollup.Contexts != nil {
		checkPages = [][]GQLCheckContext{pr.StatusCheckRollup.Contexts.Nodes}
	}
	recordErr := func(err error) {
		errOnce.Do(func() {
			firstErr = err
			cancel()
		})
	}

	if notesAfter != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pages, err := c.paginateComments(pctx, owner, repo, number, pr.Comments, notesAfter, cutoff)
			if err != nil {
				recordErr(err)
				return
			}
			commentPages = pages
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			pages, err := c.paginateReviews(pctx, owner, repo, number, pr.Reviews, notesAfter, cutoff)
			if err != nil {
				recordErr(err)
				return
			}
			reviewPages = pages
		}()
	}

	if pr.ReviewThreads.PageInfo.HasNextPage {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pages, err := c.paginateThreads(pctx, owner, repo, number, pr.ReviewThreads)
			if err != nil {
				recordErr(err)
				return
			}
			threadPages = pages
		}()
	}

	if pr.StatusCheckRollup != nil && pr.StatusCheckRollup.Contexts != nil && pr.StatusCheckRollup.Contexts.PageInfo.HasNextPage {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pages, err := c.paginateChecks(pctx, owner, repo, number, pr.StatusCheckRollup.Contexts)
			if err != nil {
				recordErr(err)
				return
			}
			checkPages = pages
		}()
	}

	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}

	// Flatten comment & review pages in reverse page order (oldest first).
	flatComments := flattenReversed(commentPages)
	flatReviews := flattenReversed(reviewPages)
	flatChecks := flattenForward(checkPages)
	rawThreads := flattenForward(threadPages)

	// Paginate any thread that has more than 100 comments (concurrently).
	threads := make([]ReviewThreadRead, len(rawThreads))
	tctx, cancelThreads := context.WithCancel(ctx)
	defer cancelThreads()
	var (
		threadErr     error
		threadErrOnce sync.Once
		twg           sync.WaitGroup
	)
	for i, th := range rawThreads {
		var initial []GQLThreadComment
		if th.Comments != nil {
			initial = th.Comments.Nodes
		}
		threads[i] = ReviewThreadRead{
			ID:         th.ID,
			IsResolved: th.IsResolved,
			Path:       th.Path,
			Comments:   initial,
		}
		if th.Comments == nil || !th.Comments.PageInfo.HasNextPage {
			continue
		}
		twg.Add(1)
		go func(idx int, t GQLReviewThread) {
			defer twg.Done()
			all, err := c.paginateThreadComments(tctx, t.ID, t.Comments)
			if err != nil {
				threadErrOnce.Do(func() {
					threadErr = err
					cancelThreads()
				})
				return
			}
			threads[idx].Comments = all
		}(i, th)
	}
	twg.Wait()
	if threadErr != nil {
		return nil, threadErr
	}

	hasWorkflows := false
	if data.Repository.Workflows != nil {
		for _, entry := range data.Repository.Workflows.Entries {
			lower := strings.ToLower(entry.Name)
			if strings.HasSuffix(lower, ".yml") || strings.HasSuffix(lower, ".yaml") {
				hasWorkflows = true
				break
			}
		}
	}

	var reqApprovals *int
	var reqChecks []string
	if pr.BaseRef != nil && pr.BaseRef.RefUpdateRule != nil {
		reqApprovals = pr.BaseRef.RefUpdateRule.RequiredApprovingReviewCount
		reqChecks = pr.BaseRef.RefUpdateRule.RequiredStatusCheckContexts
	}

	reviewDecision := ""
	if pr.ReviewDecision != nil {
		reviewDecision = *pr.ReviewDecision
	}

	return &PullRequestRead{
		Username:                     data.Viewer.Login,
		HasWorkflows:                 hasWorkflows,
		State:                        pr.State,
		Draft:                        pr.IsDraft,
		HeadRefOid:                   pr.HeadRefOid,
		ChecksURL:                    pr.ChecksURL,
		Mergeable:                    pr.Mergeable,
		MergeStateStatus:             pr.MergeStateStatus,
		ReviewDecision:               reviewDecision,
		RequiredApprovingReviewCount: reqApprovals,
		RequiredStatusCheckContexts:  reqChecks,
		LatestOpinionatedReviews:     pr.LatestOpinionatedReviews.Nodes,
		CheckContexts:                flatChecks,
		Comments:                     flatComments,
		Reviews:                      flatReviews,
		ReviewThreads:                threads,
	}, nil
}

func (c *Client) paginateComments(
	ctx context.Context,
	owner, repo string,
	number int64,
	firstPage *gqlCommentsPage,
	notesAfter string,
	cutoff int64,
) ([][]GQLComment, error) {
	pages := [][]GQLComment{firstPage.Nodes}
	cur := firstPage

	for !commentsHasBefore(cur.Nodes, cutoff) {
		if !cur.PageInfo.HasPreviousPage {
			break
		}
		if cur.PageInfo.StartCursor == nil {
			return nil, &GitHubError{Kind: KindFailed, Message: "A comments page has more results but no cursor."}
		}
		if len(pages) == MaxCommentPages {
			return nil, &GitHubError{
				Kind:    KindFailed,
				Message: fmt.Sprintf("More than %d comments since %s.", MaxCommentPages*100, notesAfter),
			}
		}
		var older gqlCommentsResponse
		vars := map[string]any{
			"owner":  owner,
			"repo":   repo,
			"number": number,
			"before": *cur.PageInfo.StartCursor,
		}
		if err := c.graphql(ctx, "comments page", commentsQuery, vars, &older); err != nil {
			if ge, ok := err.(*GitHubError); ok && ge.Kind == KindNotFound {
				return nil, notFoundErr(owner, repo, number)
			}
			return nil, err
		}
		if older.Repository == nil || older.Repository.PullRequest == nil {
			return nil, notFoundErr(owner, repo, number)
		}
		if older.Repository.PullRequest.Comments == nil {
			return nil, undecodableErr("comments page", "missing comments field")
		}
		if err := validateCommentsTimestamps(older.Repository.PullRequest.Comments.Nodes); err != nil {
			return nil, undecodableErr("comments page", err.Error())
		}
		cur = older.Repository.PullRequest.Comments
		pages = append(pages, cur.Nodes)
	}
	return pages, nil
}

func (c *Client) paginateReviews(
	ctx context.Context,
	owner, repo string,
	number int64,
	firstPage *gqlReviewsPage,
	notesAfter string,
	cutoff int64,
) ([][]GQLReview, error) {
	pages := [][]GQLReview{firstPage.Nodes}
	cur := firstPage

	for !reviewsHasBefore(cur.Nodes, cutoff) {
		if !cur.PageInfo.HasPreviousPage {
			break
		}
		if cur.PageInfo.StartCursor == nil {
			return nil, &GitHubError{Kind: KindFailed, Message: "A reviews page has more results but no cursor."}
		}
		if len(pages) == MaxReviewPages {
			return nil, &GitHubError{
				Kind:    KindFailed,
				Message: fmt.Sprintf("More than %d reviews since %s.", MaxReviewPages*100, notesAfter),
			}
		}
		var older gqlReviewsResponse
		vars := map[string]any{
			"owner":  owner,
			"repo":   repo,
			"number": number,
			"before": *cur.PageInfo.StartCursor,
		}
		if err := c.graphql(ctx, "reviews page", reviewsQuery, vars, &older); err != nil {
			if ge, ok := err.(*GitHubError); ok && ge.Kind == KindNotFound {
				return nil, notFoundErr(owner, repo, number)
			}
			return nil, err
		}
		if older.Repository == nil || older.Repository.PullRequest == nil {
			return nil, notFoundErr(owner, repo, number)
		}
		if older.Repository.PullRequest.Reviews == nil {
			return nil, undecodableErr("reviews page", "missing reviews field")
		}
		if err := validateReviewsTimestamps(older.Repository.PullRequest.Reviews.Nodes); err != nil {
			return nil, undecodableErr("reviews page", err.Error())
		}
		cur = older.Repository.PullRequest.Reviews
		pages = append(pages, cur.Nodes)
	}
	return pages, nil
}

func (c *Client) paginateThreads(
	ctx context.Context,
	owner, repo string,
	number int64,
	firstPage *gqlThreadsPage,
) ([][]GQLReviewThread, error) {
	pages := [][]GQLReviewThread{firstPage.Nodes}
	cur := firstPage

	for cur.PageInfo.HasNextPage {
		if cur.PageInfo.EndCursor == nil {
			return nil, &GitHubError{Kind: KindFailed, Message: "A review threads page has more results but no cursor."}
		}
		if len(pages) == MaxThreadPages {
			return nil, &GitHubError{
				Kind:    KindFailed,
				Message: fmt.Sprintf("More than %d review threads.", MaxThreadPages*100),
			}
		}
		var newer gqlThreadsResponse
		vars := map[string]any{
			"owner":  owner,
			"repo":   repo,
			"number": number,
			"after":  *cur.PageInfo.EndCursor,
		}
		if err := c.graphql(ctx, "review threads page", threadsQuery, vars, &newer); err != nil {
			if ge, ok := err.(*GitHubError); ok && ge.Kind == KindNotFound {
				return nil, notFoundErr(owner, repo, number)
			}
			return nil, err
		}
		if newer.Repository == nil || newer.Repository.PullRequest == nil {
			return nil, notFoundErr(owner, repo, number)
		}
		if newer.Repository.PullRequest.ReviewThreads == nil {
			return nil, undecodableErr("review threads page", "missing reviewThreads field")
		}
		if err := validateThreadsTimestamps(newer.Repository.PullRequest.ReviewThreads.Nodes); err != nil {
			return nil, undecodableErr("review threads page", err.Error())
		}
		cur = newer.Repository.PullRequest.ReviewThreads
		pages = append(pages, cur.Nodes)
	}
	return pages, nil
}

func (c *Client) paginateThreadComments(
	ctx context.Context,
	threadID string,
	firstPage *gqlThreadCommentsPage,
) ([]GQLThreadComment, error) {
	pages := [][]GQLThreadComment{firstPage.Nodes}
	cur := firstPage

	for cur.PageInfo.HasNextPage {
		if cur.PageInfo.EndCursor == nil {
			return nil, &GitHubError{Kind: KindFailed, Message: "A thread comments page has more results but no cursor."}
		}
		if len(pages) == MaxThreadCommentPages {
			return nil, &GitHubError{
				Kind:    KindFailed,
				Message: fmt.Sprintf("More than %d comments in review thread %s.", MaxThreadCommentPages*100, threadID),
			}
		}
		var newer gqlThreadCommentsResponse
		vars := map[string]any{
			"id":    threadID,
			"after": *cur.PageInfo.EndCursor,
		}
		if err := c.graphql(ctx, "thread comments page", threadCommentsQuery, vars, &newer); err != nil {
			return nil, err
		}
		if newer.Node == nil || newer.Node.Comments == nil {
			return nil, undecodableErr("thread comments page", "missing comments field")
		}
		if err := validateThreadCommentsTimestamps(newer.Node.Comments.Nodes); err != nil {
			return nil, undecodableErr("thread comments page", err.Error())
		}
		cur = newer.Node.Comments
		pages = append(pages, cur.Nodes)
	}
	return flattenForward(pages), nil
}

func (c *Client) paginateChecks(
	ctx context.Context,
	owner, repo string,
	number int64,
	firstPage *gqlChecksPage,
) ([][]GQLCheckContext, error) {
	pages := [][]GQLCheckContext{firstPage.Nodes}
	cur := firstPage

	for cur.PageInfo.HasNextPage {
		if cur.PageInfo.EndCursor == nil {
			return nil, &GitHubError{Kind: KindFailed, Message: "A checks page has more results but no cursor."}
		}
		if len(pages) == MaxCheckPages {
			return nil, &GitHubError{
				Kind:    KindFailed,
				Message: fmt.Sprintf("More than %d status checks.", MaxCheckPages*100),
			}
		}
		var newer gqlChecksResponse
		vars := map[string]any{
			"owner":  owner,
			"repo":   repo,
			"number": number,
			"after":  *cur.PageInfo.EndCursor,
		}
		if err := c.graphql(ctx, "checks page", checksQuery, vars, &newer); err != nil {
			if ge, ok := err.(*GitHubError); ok && ge.Kind == KindNotFound {
				return nil, notFoundErr(owner, repo, number)
			}
			return nil, err
		}
		if newer.Repository == nil || newer.Repository.PullRequest == nil {
			return nil, notFoundErr(owner, repo, number)
		}
		if newer.Repository.PullRequest.StatusCheckRollup == nil || newer.Repository.PullRequest.StatusCheckRollup.Contexts == nil {
			return nil, undecodableErr("checks page", "missing statusCheckRollup.contexts field")
		}
		if err := validateChecksTimestamps(newer.Repository.PullRequest.StatusCheckRollup.Contexts.Nodes); err != nil {
			return nil, undecodableErr("checks page", err.Error())
		}
		cur = newer.Repository.PullRequest.StatusCheckRollup.Contexts
		pages = append(pages, cur.Nodes)
	}
	return pages, nil
}

func (c *Client) graphql(ctx context.Context, what, query string, variables map[string]any, dst any) error {
	reqBody, err := json.Marshal(struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}{
		Query:     query,
		Variables: variables,
	})
	if err != nil {
		return &GitHubError{Kind: KindFailed, Message: err.Error()}
	}

	body, statusCode, err := c.doAuthedRequest(ctx, http.MethodPost, c.baseURL+"/graphql", reqBody)
	if err != nil {
		return err
	}

	var env struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return undecodableErr(what, err.Error())
	}
	if len(env.Errors) > 0 {
		allNotFound := true
		msgs := make([]string, 0, len(env.Errors))
		for _, e := range env.Errors {
			if e.Type != "NOT_FOUND" {
				allNotFound = false
			}
			if m := strings.TrimSpace(e.Message); m != "" {
				msgs = append(msgs, m)
			}
		}
		joined := strings.Join(msgs, "; ")
		if joined == "" {
			joined = "GraphQL error"
		}
		if allNotFound {
			return &GitHubError{Kind: KindNotFound, Message: joined}
		}
		return &GitHubError{
			Kind:    KindFailed,
			Message: fmt.Sprintf("github graphql failed (HTTP %d): %s", statusCode, joined),
		}
	}
	trimmedData := bytes.TrimSpace(env.Data)
	if len(trimmedData) == 0 || bytes.Equal(trimmedData, []byte("null")) {
		return undecodableErr(what, "missing data field")
	}
	if err := json.Unmarshal(trimmedData, dst); err != nil {
		return undecodableErr(what, err.Error())
	}
	return nil
}

func (c *Client) requireToken(ctx context.Context) (Token, error) {
	if c.tokens == nil {
		return Token{}, &GitHubError{Kind: KindUnavailable, Message: NotLoggedInMessage}
	}
	tok, err := c.tokens.Resolve(ctx)
	if err != nil {
		return Token{}, &GitHubError{Kind: KindFailed, Message: err.Error()}
	}
	if tok.Value == "" {
		return Token{}, &GitHubError{Kind: KindUnavailable, Message: NotLoggedInMessage}
	}
	return tok, nil
}

func (c *Client) doAuthedRequest(ctx context.Context, method, rawURL string, reqBody []byte) ([]byte, int, error) {
	tok, err := c.requireToken(ctx)
	if err != nil {
		return nil, 0, err
	}

	var bodyReader io.Reader
	if reqBody != nil {
		bodyReader = bytes.NewReader(reqBody)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bodyReader)
	if err != nil {
		return nil, 0, &GitHubError{Kind: KindFailed, Message: err.Error()}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok.Value)
	req.Header.Set("User-Agent", "lak")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	body, statusCode, err := c.doHTTP(req)
	if statusCode == http.StatusUnauthorized {
		c.invalidateToken()
	}
	return body, statusCode, err
}

func (c *Client) doHTTP(req *http.Request) ([]byte, int, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, &GitHubError{Kind: KindFailed, Message: err.Error()}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, resp.StatusCode, &GitHubError{Kind: KindFailed, Message: err.Error()}
	}
	if len(body) > maxResponseBytes {
		return nil, resp.StatusCode, &GitHubError{Kind: KindFailed, Message: "github api response exceeded 16 MiB limit"}
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return body, resp.StatusCode, nil
	}

	detail := fmt.Sprintf("github api failed (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	if resp.StatusCode == http.StatusUnauthorized {
		return nil, resp.StatusCode, &GitHubError{Kind: KindUnavailable, Message: NotLoggedInMessage + " " + detail}
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, resp.StatusCode, &GitHubError{Kind: KindNotFound, Message: detail}
	}
	return nil, resp.StatusCode, &GitHubError{Kind: KindFailed, Message: detail}
}

func (c *Client) invalidateToken() {
	if inv, ok := c.tokens.(interface{ Invalidate() }); ok {
		inv.Invalidate()
	}
}

func isValidPRState(s string) bool {
	return s == "OPEN" || s == "CLOSED" || s == "MERGED"
}

func notFoundErr(owner, repo string, number int64) *GitHubError {
	return &GitHubError{
		Kind:    KindNotFound,
		Message: fmt.Sprintf("No pull request %s/%s#%d, or this login cannot see it.", owner, repo, number),
	}
}

func noHeadCommitErr(owner, repo string, number int64) *GitHubError {
	return &GitHubError{
		Kind:    KindFailed,
		Message: fmt.Sprintf("GitHub has no head commit for %s/%s#%d; its source branch or repository may be gone.", owner, repo, number),
	}
}

func undecodableErr(what, msg string) *GitHubError {
	return &GitHubError{
		Kind:    KindFailed,
		Message: fmt.Sprintf("undecodable %s response: %s", what, msg),
	}
}

func commentsHasBefore(nodes []GQLComment, cutoff int64) bool {
	for _, n := range nodes {
		us, err := shared.ParseTimestamp(n.CreatedAt)
		if err == nil && us < cutoff {
			return true
		}
	}
	return false
}

func reviewsHasBefore(nodes []GQLReview, cutoff int64) bool {
	for _, n := range nodes {
		at := n.CreatedAt
		if n.SubmittedAt != nil && *n.SubmittedAt != "" {
			at = *n.SubmittedAt
		}
		us, err := shared.ParseTimestamp(at)
		if err == nil && us < cutoff {
			return true
		}
	}
	return false
}

func validateCommentsTimestamps(nodes []GQLComment) error {
	for _, n := range nodes {
		if err := validateTimestampFields(n.CreatedAt, n.LastEditedAt); err != nil {
			return err
		}
	}
	return nil
}

func validateReviewsTimestamps(nodes []GQLReview) error {
	for _, n := range nodes {
		if err := validateTimestampFields(n.CreatedAt, n.LastEditedAt); err != nil {
			return err
		}
		if n.SubmittedAt != nil && *n.SubmittedAt != "" {
			if _, err := shared.ParseTimestamp(*n.SubmittedAt); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateThreadsTimestamps(nodes []GQLReviewThread) error {
	for _, t := range nodes {
		if t.Comments == nil {
			continue
		}
		if err := validateThreadCommentsTimestamps(t.Comments.Nodes); err != nil {
			return err
		}
	}
	return nil
}

func validateThreadCommentsTimestamps(nodes []GQLThreadComment) error {
	for _, n := range nodes {
		if err := validateTimestampFields(n.CreatedAt, n.LastEditedAt); err != nil {
			return err
		}
	}
	return nil
}

func validateChecksTimestamps(nodes []GQLCheckContext) error {
	for _, ctx := range nodes {
		for _, ts := range []*string{ctx.CompletedAt, ctx.CreatedAt, ctx.UpdatedAt} {
			if ts != nil && *ts != "" {
				if _, err := shared.ParseTimestamp(*ts); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func validateTimestampFields(createdAt string, lastEditedAt *string) error {
	if _, err := shared.ParseTimestamp(createdAt); err != nil {
		return err
	}
	if lastEditedAt != nil && *lastEditedAt != "" {
		if _, err := shared.ParseTimestamp(*lastEditedAt); err != nil {
			return err
		}
	}
	return nil
}

func flattenForward[T any](pages [][]T) []T {
	total := 0
	for _, p := range pages {
		total += len(p)
	}
	out := make([]T, 0, total)
	for _, p := range pages {
		out = append(out, p...)
	}
	return out
}

func flattenReversed[T any](pages [][]T) []T {
	total := 0
	for _, p := range pages {
		total += len(p)
	}
	out := make([]T, 0, total)
	for i := len(pages) - 1; i >= 0; i-- {
		out = append(out, pages[i]...)
	}
	return out
}
