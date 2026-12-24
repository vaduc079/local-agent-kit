//go:build live

package github

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/vaduc079/local-agent-kit/internal/mr"
	"github.com/vaduc079/local-agent-kit/internal/mr/domain"
)

// Reads one real pull request through the caller's GitHub auth: LAK_LIVE_GITHUB_PR=<pull request URL>.
func TestLiveGitHubPR(t *testing.T) {
	rawURL := os.Getenv("LAK_LIVE_GITHUB_PR")
	if rawURL == "" {
		t.Skip("LAK_LIVE_GITHUB_PR is not set")
	}

	ref, err := domain.ParseMrRef(rawURL)
	if err != nil {
		t.Fatalf("ParseMrRef: %v", err)
	}
	if ref.Forge != domain.ForgeGitHub {
		t.Fatalf("expected GitHub PR URL, got forge=%s", ref.Forge)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	forge := NewForge(NewClient(NewDefaultTokenProvider(os.Getenv)))
	snap, err := forge.Read(ctx, ref, mr.ReadOptions{})
	if err != nil {
		t.Fatalf("forge.Read: %v", err)
	}

	if snap.State == "" || !domain.IsValidMrState(snap.State) {
		t.Fatalf("invalid or empty State: %q", snap.State)
	}
	if snap.Head == "" {
		t.Fatal("empty Head")
	}
	if snap.DetailedMergeStatus == "" {
		t.Fatal("empty DetailedMergeStatus")
	}

	shortHead := snap.Head
	if len(shortHead) > 8 {
		shortHead = shortHead[:8]
	}

	var ciStatus *string
	if snap.CI != nil {
		s := snap.CI.Status
		ciStatus = &s
	}

	// Redacted summary for the run log: no tokens, bodies, usernames, or URLs.
	summary := struct {
		State               domain.MrState `json:"state"`
		Draft               bool           `json:"draft"`
		Head                string         `json:"head"`
		DetailedMergeStatus string         `json:"detailed_merge_status"`
		Verdict             domain.Verdict `json:"verdict"`
		CI                  *string        `json:"ci"`
		ProjectHasCI        bool           `json:"project_has_ci"`
		ApprovalsLeft       int            `json:"approvals_left"`
		ChangesRequested    int            `json:"changes_requested"`
		UnresolvedThreads   int            `json:"unresolved_threads"`
		Notes               int            `json:"notes"`
	}{
		State:               snap.State,
		Draft:               snap.Draft,
		Head:                shortHead,
		DetailedMergeStatus: snap.DetailedMergeStatus,
		Verdict:             domain.Decide(*snap).Verdict,
		CI:                  ciStatus,
		ProjectHasCI:        snap.ProjectHasCI,
		ApprovalsLeft:       snap.Reviews.ApprovalsLeft,
		ChangesRequested:    len(snap.Reviews.ChangesRequestedBy),
		UnresolvedThreads:   len(snap.UnresolvedThreads),
		Notes:               len(snap.Notes),
	}

	encoded, err := json.Marshal(summary)
	if err != nil {
		t.Fatalf("json.Marshal summary: %v", err)
	}
	t.Log(string(encoded))
}
