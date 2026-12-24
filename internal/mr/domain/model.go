package domain

import (
	"strconv"
	"strings"
)

type ForgeKind string

const (
	ForgeGitLab ForgeKind = "gitlab"
	ForgeGitHub ForgeKind = "github"
)

const (
	gitlabHostPrefix = "https://gitlab.com/"
	mrPathSeparator  = "/-/merge_requests/"
	githubHostPrefix = "https://github.com/"
	invalidMrRefMsg  = "Expected https://gitlab.com/<group>/<project>/-/merge_requests/<iid> or https://github.com/<owner>/<repo>/pull/<number>"
)

// MrRef is a validated GitLab merge request or GitHub pull request reference.
type MrRef struct {
	Forge   ForgeKind
	URL     string
	Project string // GitLab full path (<group>/.../<project>) or GitHub <owner>/<repo>
	IID     int64
}

// ParseMrRef validates a gitlab.com merge request URL or github.com pull request URL
// without RE2 negative lookahead:
//   - GitLab: https://gitlab.com/<group>/<project>/-/merge_requests/<iid> (>=2 project segments)
//   - GitHub: https://github.com/<owner>/<repo>/pull/<number> (exact 2 project segments)
//   - iid/number matches ^[1-9][0-9]{0,9}$ parsed as int64
//   - each segment matches ^[A-Za-z0-9_.-]+$, none "." or ".."
func ParseMrRef(raw string) (MrRef, error) {
	if rest, ok := strings.CutPrefix(raw, gitlabHostPrefix); ok {
		parts := strings.Split(rest, mrPathSeparator)
		if len(parts) != 2 || !isValidProjectPath(parts[0]) || !isValidIID(parts[1]) {
			return MrRef{}, NewError(ErrInvalidArgument, invalidMrRefMsg)
		}
		iid, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return MrRef{}, NewError(ErrInvalidArgument, invalidMrRefMsg)
		}
		return MrRef{Forge: ForgeGitLab, URL: raw, Project: parts[0], IID: iid}, nil
	}
	if rest, ok := strings.CutPrefix(raw, githubHostPrefix); ok {
		segs := strings.Split(rest, "/")
		if len(segs) != 4 || segs[2] != "pull" || !isValidSegment(segs[0]) || !isValidSegment(segs[1]) || !isValidIID(segs[3]) {
			return MrRef{}, NewError(ErrInvalidArgument, invalidMrRefMsg)
		}
		iid, err := strconv.ParseInt(segs[3], 10, 64)
		if err != nil {
			return MrRef{}, NewError(ErrInvalidArgument, invalidMrRefMsg)
		}
		return MrRef{Forge: ForgeGitHub, URL: raw, Project: segs[0] + "/" + segs[1], IID: iid}, nil
	}
	return MrRef{}, NewError(ErrInvalidArgument, invalidMrRefMsg)
}

func isValidProjectPath(project string) bool {
	segments := strings.Split(project, "/")
	if len(segments) < 2 {
		return false
	}
	for _, seg := range segments {
		if !isValidSegment(seg) {
			return false
		}
	}
	return true
}

func isValidSegment(seg string) bool {
	if seg == "" || seg == "." || seg == ".." {
		return false
	}
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		valid := (c >= 'A' && c <= 'Z') ||
			(c >= 'a' && c <= 'z') ||
			(c >= '0' && c <= '9') ||
			c == '_' || c == '.' || c == '-'
		if !valid {
			return false
		}
	}
	return true
}

func isValidIID(s string) bool {
	if len(s) < 1 || len(s) > 10 {
		return false
	}
	if s[0] < '1' || s[0] > '9' {
		return false
	}
	for i := 1; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

type MrState string

const (
	StateOpen   MrState = "open"
	StateClosed MrState = "closed"
	StateMerged MrState = "merged"
	StateLocked MrState = "locked"
)

func IsValidMrState(s MrState) bool {
	switch s {
	case StateOpen, StateClosed, StateMerged, StateLocked:
		return true
	default:
		return false
	}
}

type Verdict string

const (
	VerdictReady             Verdict = "READY"
	VerdictWaiting           Verdict = "WAITING"
	VerdictConflicts         Verdict = "CONFLICTS"
	VerdictUnresolvedThreads Verdict = "UNRESOLVED_THREADS"
	VerdictCIFailed          Verdict = "CI_FAILED"
	VerdictNotMergeable      Verdict = "NOT_MERGEABLE"
	VerdictMergedOrClosed    Verdict = "MERGED_OR_CLOSED"
)

func IsValidVerdict(v Verdict) bool {
	switch v {
	case VerdictReady,
		VerdictWaiting,
		VerdictConflicts,
		VerdictUnresolvedThreads,
		VerdictCIFailed,
		VerdictNotMergeable,
		VerdictMergedOrClosed:
		return true
	default:
		return false
	}
}

type FinalStatus string

const (
	FinalSuccess  FinalStatus = "success"
	FinalFailed   FinalStatus = "failed"
	FinalCanceled FinalStatus = "canceled"
	FinalManual   FinalStatus = "manual"
)

func IsFinalStatus(s string) bool {
	switch FinalStatus(s) {
	case FinalSuccess, FinalFailed, FinalCanceled, FinalManual:
		return true
	default:
		return false
	}
}

type ThreadStatus string

const (
	ThreadUnresolved ThreadStatus = "unresolved"
	ThreadResolved   ThreadStatus = "resolved"
)

type FailedCheck struct {
	Name     string `json:"name"`
	URL      string `json:"url"`
	Required *bool  `json:"required,omitempty"`
}

type Downstream struct {
	Job    string `json:"job"`
	Status string `json:"status"`
}

type PipelineDetail struct {
	ID         int64        `json:"id"`
	Downstream []Downstream `json:"downstream"` // never nil
}

type ChecksDetail struct {
	Total   int `json:"total"`
	Passed  int `json:"passed"`
	Failed  int `json:"failed"`
	Pending int `json:"pending"`
}

type CI struct {
	Status     string          `json:"status"`
	URL        string          `json:"url"`
	FinishedAt *string         `json:"finished_at"` // lenient Timestamp | null
	Failed     []FailedCheck   `json:"failed"`      // never nil
	Pipeline   *PipelineDetail `json:"pipeline,omitempty"`
	Checks     *ChecksDetail   `json:"checks,omitempty"`
}

type Reviews struct {
	Approved           bool     `json:"approved"`
	ApprovalsLeft      int      `json:"approvals_left"`
	ApprovedBy         []string `json:"approved_by"`          // never nil
	ChangesRequestedBy []string `json:"changes_requested_by"` // never nil
}

type MergeVerdict struct {
	Verdict Verdict `json:"verdict"`
	Reason  string  `json:"reason"`
}

type UnresolvedThread struct {
	Author   string
	Path     *string
	Line     *int
	Outdated *bool // GitHub only; nil on GitLab
	Body     string
	URL      string
}

type Note struct {
	ID         string        `json:"id"`
	Author     string        `json:"author"`
	Path       *string       `json:"path"`
	Body       string        `json:"body"`
	URL        string        `json:"url"`
	CreatedAt  string        `json:"created_at"`  // lenient Timestamp
	EditedAt   *string       `json:"edited_at"`   // lenient Timestamp | null
	ResolvedAt *string       `json:"resolved_at"` // lenient Timestamp | null
	Thread     *ThreadStatus `json:"thread"`      // "unresolved" | "resolved" | null
}

type MrSnapshot struct {
	Forge               ForgeKind
	Username            string
	State               MrState
	Draft               bool
	Head                string
	DetailedMergeStatus string
	MissingChecks       []string
	Conflicts           bool
	CI                  *CI
	CIKey               string // opaque key for watch baseline retry/new-run detection
	ProjectHasCI        bool
	Reviews             Reviews
	UnresolvedThreads   []UnresolvedThread
	Notes               []Note // non-system user notes, oldest first
}

type ThreadSummary struct {
	Author   string  `json:"author"`
	ByYou    bool    `json:"by_you"`
	Path     *string `json:"path"`
	Line     *int    `json:"line"`
	Outdated *bool   `json:"outdated,omitempty"`
	Snippet  string  `json:"snippet"`
	URL      string  `json:"url"`
}

type Comment struct {
	Author  string        `json:"author"`
	ByYou   bool          `json:"by_you"`
	Path    *string       `json:"path"`
	Thread  *ThreadStatus `json:"thread"`
	Snippet string        `json:"snippet"`
	URL     string        `json:"url"`
}

// Change is a sealed sum type ensuring exact per-variant JSON fields
// (so empty slices and draft:false are never dropped).
type Change interface {
	ChangeKind() string
}

type PushedChange struct {
	Kind string `json:"kind"` // "pushed"
	From string `json:"from"`
	To   string `json:"to"`
}

func (PushedChange) ChangeKind() string { return "pushed" }

type CIFinishedChange struct {
	Kind     string          `json:"kind"` // "ci_finished"
	Status   FinalStatus     `json:"status"`
	Failed   []FailedCheck   `json:"failed"` // never nil
	Pipeline *PipelineDetail `json:"pipeline,omitempty"`
	Checks   *ChecksDetail   `json:"checks,omitempty"`
}

func (CIFinishedChange) ChangeKind() string { return "ci_finished" }

type CommentsChange struct {
	Kind     string    `json:"kind"` // "comments"
	Comments []Comment `json:"comments"`
}

func (CommentsChange) ChangeKind() string { return "comments" }

type ChangesRequestedChange struct {
	Kind string   `json:"kind"` // "changes_requested"
	By   []string `json:"by"`   // never nil
}

func (ChangesRequestedChange) ChangeKind() string { return "changes_requested" }

type VerdictChange struct {
	Kind   string  `json:"kind"` // "verdict"
	From   Verdict `json:"from"`
	To     Verdict `json:"to"`
	Reason string  `json:"reason"`
}

func (VerdictChange) ChangeKind() string { return "verdict" }

type DraftChange struct {
	Kind  string `json:"kind"` // "draft"
	Draft bool   `json:"draft"`
}

func (DraftChange) ChangeKind() string { return "draft" }

type EndedChange struct {
	Kind  string  `json:"kind"`  // "ended"
	State MrState `json:"state"` // "merged" | "closed"
}

func (EndedChange) ChangeKind() string { return "ended" }

type InspectOutput struct {
	Forge             ForgeKind       `json:"forge"`
	URL               string          `json:"url"`
	State             MrState         `json:"state"`
	Draft             bool            `json:"draft"`
	Head              string          `json:"head"`
	Merge             MergeVerdict    `json:"merge"`
	CI                *CI             `json:"ci"` // nullable, never omitted
	Reviews           Reviews         `json:"reviews"`
	UnresolvedThreads []ThreadSummary `json:"unresolved_threads"` // never nil
	Since             string          `json:"since"`
	Hints             []string        `json:"hints"` // never nil
}

type WatchStatus string

const (
	WatchWoke     WatchStatus = "woke"
	WatchTimedOut WatchStatus = "timed_out"
)

type WatchOutput struct {
	Status  WatchStatus `json:"status"`
	URL     string      `json:"url"`
	Head    *string     `json:"head,omitempty"`    // present on woke, omitted on timed_out
	Changes []Change    `json:"changes,omitempty"` // present on woke, omitted on timed_out
	Since   string      `json:"since"`
	Hints   []string    `json:"hints"` // never nil
}
