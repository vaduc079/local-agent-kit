package gitlab

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/vaduc079/local-agent-kit/internal/mr/domain"
	"github.com/vaduc079/local-agent-kit/internal/shared"
)

const (
	DefaultBaseURL     = "https://gitlab.com"
	NotLoggedInMessage = "glab is not logged in to gitlab.com. Run `glab auth login --hostname gitlab.com`, " +
		"or fix or unset GITLAB_TOKEN, GITLAB_ACCESS_TOKEN or OAUTH_TOKEN if one is set."
	AnonymousThrottle  = "unauthenticated_traffic_per_ip"
	MaxNotePages       = 10
	MaxDiscussionPages = 10
	CommitParentsBatch = 8
	CommitCacheSize    = 1024

	maxResponseBytes = 16 << 20 // 16 MiB cap on HTTP response bodies
)

type ErrorKind string

const (
	KindNotFound    ErrorKind = "not_found"
	KindUnavailable ErrorKind = "unavailable"
	KindFailed      ErrorKind = "failed"
)

type GitLabError struct {
	Kind    ErrorKind
	Message string
}

func (e *GitLabError) Error() string {
	return e.Message
}

type commitCacheEntry struct {
	parents  []string
	notFound bool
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

func WithCacheSize(size int) ClientOption {
	return func(c *Client) {
		c.cache = NewLRU[string, commitCacheEntry](size)
	}
}

type Client struct {
	baseURL string
	http    *http.Client
	tokens  TokenProvider
	cache   *LRU[string, commitCacheEntry]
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
		cache:   NewLRU[string, commitCacheEntry](CommitCacheSize),
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// GraphQL fragments and queries matching GitLab's schema and complexity budget (115 of 250).
const (
	gqlPipelineFields = `id status sha ref path finishedAt
  jobs(retried: false) { nodes { name status kind allowFailure webPath downstreamPipeline { status } } }`
	gqlNoteFields = `id system body createdAt lastEditedAt resolvedAt url author { username } position { filePath }
  discussion { resolvable resolved }`
	gqlNotesFields       = `pageInfo { hasPreviousPage startCursor } nodes { ` + gqlNoteFields + ` }`
	gqlDiscussionsFields = `pageInfo { hasNextPage endCursor }
  nodes { resolvable resolved notes(first: 1) { nodes { body url author { username } position { filePath newLine oldLine } } } }`

	mrQuery = `query($project: ID!, $iid: String!) {
  currentUser { username }
  project(fullPath: $project) {
    pipelines(first: 1) { nodes { id } }
    mergeRequest(iid: $iid) {
      state draft detailedMergeStatus conflicts diffHeadSha approved approvalsLeft
      approvedBy { nodes { username } }
      reviewers { nodes { username mergeRequestInteraction { reviewState } } }
      headPipeline { ` + gqlPipelineFields + ` }
      pipelines(first: 100) { nodes { id sha ref } }
      notes(last: 100) { ` + gqlNotesFields + ` }
      discussions(first: 100) { ` + gqlDiscussionsFields + ` }
    }
  }
}`

	notesQuery = `query($project: ID!, $iid: String!, $before: String!) {
  project(fullPath: $project) { mergeRequest(iid: $iid) { notes(last: 100, before: $before) { ` + gqlNotesFields + ` } } }
}`

	pipelineQuery = `query($project: ID!, $iid: String!, $id: ID!) {
  project(fullPath: $project) { mergeRequest(iid: $iid) { pipelines(ids: [$id], first: 1) { nodes { ` + gqlPipelineFields + ` } } } }
}`

	discussionsQuery = `query($project: ID!, $iid: String!, $after: String!) {
  project(fullPath: $project) { mergeRequest(iid: $iid) { discussions(first: 100, after: $after) { ` + gqlDiscussionsFields + ` } } }
}`
)

// GraphQL response models.

type GQLJob struct {
	Name               string  `json:"name"`
	Status             *string `json:"status"`
	Kind               string  `json:"kind"`
	AllowFailure       bool    `json:"allowFailure"`
	WebPath            *string `json:"webPath"`
	DownstreamPipeline *struct {
		Status string `json:"status"`
	} `json:"downstreamPipeline"`
}

type GQLPipeline struct {
	ID         string  `json:"id"`
	Status     string  `json:"status"`
	SHA        string  `json:"sha"`
	Ref        *string `json:"ref"`
	Path       string  `json:"path"`
	FinishedAt *string `json:"finishedAt"`
	Jobs       struct {
		Nodes []GQLJob `json:"nodes"`
	} `json:"jobs"`
}

type GQLCandidate struct {
	ID  string  `json:"id"`
	SHA string  `json:"sha"`
	Ref *string `json:"ref"`
}

type GQLAuthor struct {
	Username string `json:"username"`
}

type GQLPosition struct {
	FilePath string `json:"filePath"`
	NewLine  *int   `json:"newLine"`
	OldLine  *int   `json:"oldLine"`
}

type GQLNote struct {
	ID           string       `json:"id"`
	System       bool         `json:"system"`
	Body         string       `json:"body"`
	CreatedAt    string       `json:"createdAt"`
	LastEditedAt *string      `json:"lastEditedAt"`
	ResolvedAt   *string      `json:"resolvedAt"`
	URL          string       `json:"url"`
	Author       *GQLAuthor   `json:"author"`
	Position     *GQLPosition `json:"position"`
	Discussion   *struct {
		Resolvable bool `json:"resolvable"`
		Resolved   bool `json:"resolved"`
	} `json:"discussion"`
}

type GQLDiscussionNote struct {
	Body     string       `json:"body"`
	URL      string       `json:"url"`
	Author   *GQLAuthor   `json:"author"`
	Position *GQLPosition `json:"position"`
}

type GQLDiscussion struct {
	Resolvable bool `json:"resolvable"`
	Resolved   bool `json:"resolved"`
	Notes      struct {
		Nodes []GQLDiscussionNote `json:"nodes"`
	} `json:"notes"`
}

type gqlNotesPage struct {
	PageInfo struct {
		HasPreviousPage bool    `json:"hasPreviousPage"`
		StartCursor     *string `json:"startCursor"`
	} `json:"pageInfo"`
	Nodes []GQLNote `json:"nodes"`
}

type gqlDiscussionsPage struct {
	PageInfo struct {
		HasNextPage bool    `json:"hasNextPage"`
		EndCursor   *string `json:"endCursor"`
	} `json:"pageInfo"`
	Nodes []GQLDiscussion `json:"nodes"`
}

type gqlMergeRequest struct {
	State               string  `json:"state"`
	Draft               bool    `json:"draft"`
	DetailedMergeStatus *string `json:"detailedMergeStatus"`
	Conflicts           bool    `json:"conflicts"`
	DiffHeadSha         *string `json:"diffHeadSha"`
	Approved            bool    `json:"approved"`
	ApprovalsLeft       *int    `json:"approvalsLeft"`
	ApprovedBy          *struct {
		Nodes []struct {
			Username string `json:"username"`
		} `json:"nodes"`
	} `json:"approvedBy"`
	Reviewers *struct {
		Nodes []struct {
			Username                string `json:"username"`
			MergeRequestInteraction *struct {
				ReviewState string `json:"reviewState"`
			} `json:"mergeRequestInteraction"`
		} `json:"nodes"`
	} `json:"reviewers"`
	HeadPipeline *GQLPipeline `json:"headPipeline"`
	Pipelines    *struct {
		Nodes []GQLCandidate `json:"nodes"`
	} `json:"pipelines"`
	Notes       *gqlNotesPage       `json:"notes"`
	Discussions *gqlDiscussionsPage `json:"discussions"`
}

type gqlMRResponse struct {
	CurrentUser *struct {
		Username string `json:"username"`
	} `json:"currentUser"`
	Project *struct {
		Pipelines struct {
			Nodes []struct {
				ID string `json:"id"`
			} `json:"nodes"`
		} `json:"pipelines"`
		MergeRequest *gqlMergeRequest `json:"mergeRequest"`
	} `json:"project"`
}

type gqlNotesResponse struct {
	Project *struct {
		MergeRequest *struct {
			Notes *gqlNotesPage `json:"notes"`
		} `json:"mergeRequest"`
	} `json:"project"`
}

type gqlPipelineResponse struct {
	Project *struct {
		MergeRequest *struct {
			Pipelines *struct {
				Nodes []GQLPipeline `json:"nodes"`
			} `json:"pipelines"`
		} `json:"mergeRequest"`
	} `json:"project"`
}

type gqlDiscussionsResponse struct {
	Project *struct {
		MergeRequest *struct {
			Discussions *gqlDiscussionsPage `json:"discussions"`
		} `json:"mergeRequest"`
	} `json:"project"`
}

// MergeRequestRead holds the fully paginated GraphQL read for one merge request.
type MergeRequestRead struct {
	Username            string
	ProjectHasPipelines bool
	State               domain.MrState
	Draft               bool
	DetailedMergeStatus string
	Conflicts           bool
	DiffHeadSha         string
	Approved            bool
	ApprovalsLeft       *int
	ApprovedBy          []string
	ChangesRequestedBy  []string
	HeadPipeline        *GQLPipeline
	Pipelines           []GQLCandidate
	Notes               []GQLNote       // oldest first
	Discussions         []GQLDiscussion // page order
}

// MergeRequest fetches a merge request and paginates notes (when notesAfter != "") and
// discussions in parallel.
func (c *Client) MergeRequest(ctx context.Context, project string, iid int64, notesAfter string) (*MergeRequestRead, error) {
	vars := map[string]string{
		"project": project,
		"iid":     strconv.FormatInt(iid, 10),
	}
	var data gqlMRResponse
	if err := c.graphql(ctx, "merge request", mrQuery, vars, &data); err != nil {
		return nil, err
	}
	if data.CurrentUser == nil {
		c.invalidateToken()
		return nil, &GitLabError{Kind: KindUnavailable, Message: NotLoggedInMessage}
	}
	if data.Project == nil || data.Project.MergeRequest == nil {
		return nil, notFoundErr(project, iid)
	}
	m := data.Project.MergeRequest
	state, ok := mapGitLabState(m.State)
	if !ok ||
		m.DetailedMergeStatus == nil ||
		m.ApprovedBy == nil ||
		m.Notes == nil ||
		m.Discussions == nil {
		return nil, undecodableErr("merge request", "missing required merge request fields")
	}
	if m.HeadPipeline != nil {
		if err := validatePipelineTimestamps(m.HeadPipeline); err != nil {
			return nil, undecodableErr("merge request", err.Error())
		}
	}
	if err := validateNotesTimestamps(m.Notes.Nodes); err != nil {
		return nil, undecodableErr("merge request", err.Error())
	}
	// Check diffHeadSha before running any pagination.
	if m.DiffHeadSha == nil {
		return nil, noHeadCommitErr(project, iid)
	}

	var cutoff int64
	if notesAfter != "" {
		var err error
		cutoff, err = shared.ParseTimestamp(notesAfter)
		if err != nil {
			return nil, &GitLabError{Kind: KindFailed, Message: fmt.Sprintf("invalid notesAfter timestamp: %v", err)}
		}
	}

	// Paginate older notes and remaining discussions in parallel.
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		notePages       = [][]GQLNote{m.Notes.Nodes}
		discussionPages = [][]GQLDiscussion{m.Discussions.Nodes}
		firstErr        error
		errOnce         sync.Once
		wg              sync.WaitGroup
	)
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
			pages, err := c.paginateNotes(pctx, project, iid, m.Notes, notesAfter, cutoff)
			if err != nil {
				recordErr(err)
				return
			}
			notePages = pages
		}()
	}

	if m.Discussions.PageInfo.HasNextPage {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pages, err := c.paginateDiscussions(pctx, project, iid, m.Discussions)
			if err != nil {
				recordErr(err)
				return
			}
			discussionPages = pages
		}()
	}

	wg.Wait()
	if firstErr != nil {
		return nil, firstErr
	}

	// Flatten notePages in reverse page order so notes are oldest first.
	totalNotes := 0
	for _, p := range notePages {
		totalNotes += len(p)
	}
	flatNotes := make([]GQLNote, 0, totalNotes)
	for i := len(notePages) - 1; i >= 0; i-- {
		flatNotes = append(flatNotes, notePages[i]...)
	}

	totalDisc := 0
	for _, p := range discussionPages {
		totalDisc += len(p)
	}
	flatDisc := make([]GQLDiscussion, 0, totalDisc)
	for _, p := range discussionPages {
		flatDisc = append(flatDisc, p...)
	}

	approvedBy := make([]string, 0, len(m.ApprovedBy.Nodes))
	for _, u := range m.ApprovedBy.Nodes {
		approvedBy = append(approvedBy, u.Username)
	}

	changesRequestedBy := make([]string, 0)
	if m.Reviewers != nil {
		for _, r := range m.Reviewers.Nodes {
			if r.Username != "" && r.MergeRequestInteraction != nil && r.MergeRequestInteraction.ReviewState == "REQUESTED_CHANGES" {
				changesRequestedBy = append(changesRequestedBy, r.Username)
			}
		}
	}

	var candidates []GQLCandidate
	if m.Pipelines != nil {
		candidates = m.Pipelines.Nodes
	} else {
		candidates = []GQLCandidate{}
	}

	return &MergeRequestRead{
		Username:            data.CurrentUser.Username,
		ProjectHasPipelines: len(data.Project.Pipelines.Nodes) > 0,
		State:               state,
		Draft:               m.Draft,
		DetailedMergeStatus: *m.DetailedMergeStatus,
		Conflicts:           m.Conflicts,
		DiffHeadSha:         *m.DiffHeadSha,
		Approved:            m.Approved,
		ApprovalsLeft:       m.ApprovalsLeft,
		ApprovedBy:          approvedBy,
		ChangesRequestedBy:  changesRequestedBy,
		HeadPipeline:        m.HeadPipeline,
		Pipelines:           candidates,
		Notes:               flatNotes,
		Discussions:         flatDisc,
	}, nil
}

func (c *Client) paginateNotes(
	ctx context.Context,
	project string,
	iid int64,
	firstPage *gqlNotesPage,
	notesAfter string,
	cutoff int64,
) ([][]GQLNote, error) {
	pages := [][]GQLNote{firstPage.Nodes}
	cur := firstPage
	iidStr := strconv.FormatInt(iid, 10)

	for !pageHasNoteBefore(cur.Nodes, cutoff) {
		if !cur.PageInfo.HasPreviousPage {
			break
		}
		if cur.PageInfo.StartCursor == nil {
			return nil, &GitLabError{Kind: KindFailed, Message: "A notes page has more results but no cursor."}
		}
		if len(pages) == MaxNotePages {
			return nil, &GitLabError{
				Kind:    KindFailed,
				Message: fmt.Sprintf("More than %d notes since %s.", MaxNotePages*100, notesAfter),
			}
		}
		var older gqlNotesResponse
		vars := map[string]string{
			"project": project,
			"iid":     iidStr,
			"before":  *cur.PageInfo.StartCursor,
		}
		if err := c.graphql(ctx, "notes page", notesQuery, vars, &older); err != nil {
			return nil, err
		}
		if older.Project == nil || older.Project.MergeRequest == nil {
			return nil, notFoundErr(project, iid)
		}
		if older.Project.MergeRequest.Notes == nil {
			return nil, undecodableErr("notes page", "missing notes field")
		}
		if err := validateNotesTimestamps(older.Project.MergeRequest.Notes.Nodes); err != nil {
			return nil, undecodableErr("notes page", err.Error())
		}
		cur = older.Project.MergeRequest.Notes
		pages = append(pages, cur.Nodes)
	}
	return pages, nil
}

func (c *Client) paginateDiscussions(
	ctx context.Context,
	project string,
	iid int64,
	firstPage *gqlDiscussionsPage,
) ([][]GQLDiscussion, error) {
	pages := [][]GQLDiscussion{firstPage.Nodes}
	cur := firstPage
	iidStr := strconv.FormatInt(iid, 10)

	for cur.PageInfo.HasNextPage {
		if cur.PageInfo.EndCursor == nil {
			return nil, &GitLabError{Kind: KindFailed, Message: "A discussions page has more results but no cursor."}
		}
		if len(pages) == MaxDiscussionPages {
			return nil, &GitLabError{
				Kind:    KindFailed,
				Message: fmt.Sprintf("More than %d discussions.", MaxDiscussionPages*100),
			}
		}
		var newer gqlDiscussionsResponse
		vars := map[string]string{
			"project": project,
			"iid":     iidStr,
			"after":   *cur.PageInfo.EndCursor,
		}
		if err := c.graphql(ctx, "discussions page", discussionsQuery, vars, &newer); err != nil {
			return nil, err
		}
		if newer.Project == nil || newer.Project.MergeRequest == nil {
			return nil, notFoundErr(project, iid)
		}
		if newer.Project.MergeRequest.Discussions == nil {
			return nil, undecodableErr("discussions page", "missing discussions field")
		}
		cur = newer.Project.MergeRequest.Discussions
		pages = append(pages, cur.Nodes)
	}
	return pages, nil
}

// Pipeline fetches one of the merge request's pipelines by global ID.
func (c *Client) Pipeline(ctx context.Context, project string, iid int64, id string) (*GQLPipeline, error) {
	var data gqlPipelineResponse
	vars := map[string]string{
		"project": project,
		"iid":     strconv.FormatInt(iid, 10),
		"id":      id,
	}
	if err := c.graphql(ctx, "pipeline", pipelineQuery, vars, &data); err != nil {
		return nil, err
	}
	if data.Project == nil ||
		data.Project.MergeRequest == nil ||
		data.Project.MergeRequest.Pipelines == nil ||
		len(data.Project.MergeRequest.Pipelines.Nodes) == 0 {
		return nil, &GitLabError{
			Kind:    KindFailed,
			Message: fmt.Sprintf("Pipeline %s of %s!%d is gone.", id, project, iid),
		}
	}
	p := data.Project.MergeRequest.Pipelines.Nodes[0]
	if err := validatePipelineTimestamps(&p); err != nil {
		return nil, undecodableErr("pipeline", err.Error())
	}
	return &p, nil
}

// CommitParents fetches a commit's parent SHAs through the REST API (with LRU caching).
// HTTP 404 is cached as a pruned commit and returned as KindNotFound.
func (c *Client) CommitParents(ctx context.Context, project, sha string) ([]string, error) {
	cacheKey := project + "\x00" + sha
	if entry, ok := c.cache.Get(cacheKey); ok {
		if entry.notFound {
			return nil, &GitLabError{Kind: KindNotFound, Message: fmt.Sprintf("404 Commit Not Found: %s", sha)}
		}
		out := make([]string, len(entry.parents))
		copy(out, entry.parents)
		return out, nil
	}

	escapedProject := url.PathEscape(project)
	escapedSHA := url.PathEscape(sha)
	rawURL := c.baseURL + "/api/v4/projects/" + escapedProject + "/repository/commits/" + escapedSHA

	body, _, err := c.doAuthedRequest(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		if ge, ok := err.(*GitLabError); ok && ge.Kind == KindNotFound {
			c.cache.Set(cacheKey, commitCacheEntry{notFound: true})
		}
		return nil, err
	}

	var commit struct {
		ParentIDs []string `json:"parent_ids"`
	}
	if err := json.Unmarshal(body, &commit); err != nil || commit.ParentIDs == nil {
		msg := "missing parent_ids"
		if err != nil {
			msg = err.Error()
		}
		return nil, undecodableErr("commit", msg)
	}

	stored := make([]string, len(commit.ParentIDs))
	copy(stored, commit.ParentIDs)
	c.cache.Set(cacheKey, commitCacheEntry{parents: stored})
	return commit.ParentIDs, nil
}

func (c *Client) graphql(ctx context.Context, what, query string, variables map[string]string, dst any) error {
	reqBody, err := json.Marshal(struct {
		Query     string            `json:"query"`
		Variables map[string]string `json:"variables"`
	}{
		Query:     query,
		Variables: variables,
	})
	if err != nil {
		return &GitLabError{Kind: KindFailed, Message: err.Error()}
	}

	body, statusCode, err := c.doAuthedRequest(ctx, http.MethodPost, c.baseURL+"/api/graphql", reqBody)
	if err != nil {
		return err
	}

	var env struct {
		Data   json.RawMessage `json:"data"`
		Errors []struct {
			Message string `json:"message"`
		} `json:"errors"`
	}
	if err := json.Unmarshal(body, &env); err != nil {
		return undecodableErr(what, err.Error())
	}
	if len(env.Errors) > 0 {
		msgs := make([]string, 0, len(env.Errors))
		for _, e := range env.Errors {
			if m := strings.TrimSpace(e.Message); m != "" {
				msgs = append(msgs, m)
			}
		}
		joined := strings.Join(msgs, "; ")
		if joined == "" {
			joined = "GraphQL error"
		}
		return &GitLabError{
			Kind:    KindFailed,
			Message: fmt.Sprintf("gitlab graphql failed (HTTP %d): %s", statusCode, joined),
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
		return Token{}, &GitLabError{Kind: KindUnavailable, Message: NotLoggedInMessage}
	}
	tok, err := c.tokens.Resolve(ctx)
	if err != nil {
		return Token{}, &GitLabError{Kind: KindFailed, Message: err.Error()}
	}
	if tok.Value == "" {
		return Token{}, &GitLabError{Kind: KindUnavailable, Message: NotLoggedInMessage}
	}
	return tok, nil
}

func (c *Client) doAuthedRequest(ctx context.Context, method, rawURL string, reqBody []byte) ([]byte, int, error) {
	tok, err := c.requireToken(ctx)
	if err != nil {
		return nil, 0, err
	}

	body, statusCode, err := c.sendJSONRequest(ctx, method, rawURL, reqBody, tok.Value)
	if statusCode != http.StatusUnauthorized {
		return body, statusCode, err
	}

	fresh, ok := c.refreshToken(ctx, tok.Value)
	if !ok {
		c.invalidateToken()
		return nil, statusCode, err
	}

	body, statusCode, err = c.sendJSONRequest(ctx, method, rawURL, reqBody, fresh.Value)
	if statusCode == http.StatusUnauthorized {
		c.invalidateToken()
	}
	return body, statusCode, err
}

func (c *Client) sendJSONRequest(ctx context.Context, method, rawURL string, reqBody []byte, token string) ([]byte, int, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		bodyReader = bytes.NewReader(reqBody)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bodyReader)
	if err != nil {
		return nil, 0, &GitLabError{Kind: KindFailed, Message: err.Error()}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return c.doHTTP(req)
}

func (c *Client) doHTTP(req *http.Request) ([]byte, int, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, &GitLabError{Kind: KindFailed, Message: err.Error()}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes+1))
	if err != nil {
		return nil, resp.StatusCode, &GitLabError{Kind: KindFailed, Message: err.Error()}
	}
	if len(body) > maxResponseBytes {
		return nil, resp.StatusCode, &GitLabError{Kind: KindFailed, Message: "gitlab api response exceeded 16 MiB limit"}
	}

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return body, resp.StatusCode, nil
	}

	detail := fmt.Sprintf("gitlab api failed (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(body)))
	rateLimitName := strings.TrimSpace(resp.Header.Get("Ratelimit-Name"))
	anonymousThrottle := resp.StatusCode == http.StatusTooManyRequests &&
		strings.EqualFold(rateLimitName, AnonymousThrottle)
	if resp.StatusCode == http.StatusUnauthorized || anonymousThrottle {
		return nil, resp.StatusCode, &GitLabError{Kind: KindUnavailable, Message: NotLoggedInMessage + " " + detail}
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, resp.StatusCode, &GitLabError{Kind: KindNotFound, Message: detail}
	}
	return nil, resp.StatusCode, &GitLabError{Kind: KindFailed, Message: detail}
}

func notFoundErr(project string, iid int64) *GitLabError {
	return &GitLabError{
		Kind:    KindNotFound,
		Message: fmt.Sprintf("No merge request %s!%d, or this login cannot see it.", project, iid),
	}
}

func noHeadCommitErr(project string, iid int64) *GitLabError {
	return &GitLabError{
		Kind:    KindFailed,
		Message: fmt.Sprintf("GitLab has no head commit for %s!%d; its source branch or source project may be gone.", project, iid),
	}
}

func undecodableErr(what, msg string) *GitLabError {
	return &GitLabError{
		Kind:    KindFailed,
		Message: fmt.Sprintf("undecodable %s response: %s", what, msg),
	}
}

func pageHasNoteBefore(notes []GQLNote, cutoff int64) bool {
	for _, n := range notes {
		us, err := shared.ParseTimestamp(n.CreatedAt)
		if err == nil && us < cutoff {
			return true
		}
	}
	return false
}

func validatePipelineTimestamps(p *GQLPipeline) error {
	if p.FinishedAt != nil {
		if _, err := shared.ParseTimestamp(*p.FinishedAt); err != nil {
			return err
		}
	}
	return nil
}

func validateNotesTimestamps(notes []GQLNote) error {
	for _, n := range notes {
		if err := validateTimestampFields(n.CreatedAt, n.LastEditedAt, n.ResolvedAt); err != nil {
			return err
		}
	}
	return nil
}

func (c *Client) invalidateToken() {
	if inv, ok := c.tokens.(interface{ Invalidate() }); ok {
		inv.Invalidate()
	}
}

func (c *Client) refreshToken(ctx context.Context, failedToken string) (Token, bool) {
	if r, ok := c.tokens.(interface {
		Refresh(context.Context, string) (Token, bool)
	}); ok {
		return r.Refresh(ctx, failedToken)
	}
	return Token{}, false
}

func mapGitLabState(raw string) (domain.MrState, bool) {
	switch raw {
	case "opened":
		return domain.StateOpen, true
	case "closed":
		return domain.StateClosed, true
	case "merged":
		return domain.StateMerged, true
	case "locked":
		return domain.StateLocked, true
	default:
		return "", false
	}
}

func validateTimestampFields(createdAt string, lastEditedAt, resolvedAt *string) error {
	if _, err := shared.ParseTimestamp(createdAt); err != nil {
		return err
	}
	if lastEditedAt != nil {
		if _, err := shared.ParseTimestamp(*lastEditedAt); err != nil {
			return err
		}
	}
	if resolvedAt != nil {
		if _, err := shared.ParseTimestamp(*resolvedAt); err != nil {
			return err
		}
	}
	return nil
}
