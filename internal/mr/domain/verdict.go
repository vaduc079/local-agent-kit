package domain

import (
	"fmt"
	"strings"
)

// Decide computes the merge verdict from a snapshot, evaluating rules strictly top-to-bottom.
// CI outranks open threads so a CI failure shows while review is still open.
func Decide(mr MrSnapshot) MergeVerdict {
	status := mr.DetailedMergeStatus
	ci := mr.CI

	if mr.State != StateOpen {
		return MergeVerdict{Verdict: VerdictMergedOrClosed, Reason: string(mr.State)}
	}
	if mr.Conflicts || status == "conflict" {
		return MergeVerdict{Verdict: VerdictConflicts, Reason: "merge conflicts with the target branch"}
	}

	if ci == nil && mr.ProjectHasCI {
		return MergeVerdict{Verdict: VerdictWaiting, Reason: "no CI for the head commit yet"}
	}
	if ci != nil && isCIFailed(ci.Status) {
		return MergeVerdict{Verdict: VerdictCIFailed, Reason: failedCIReason(ci)}
	}
	if ci != nil && ci.Status == string(FinalManual) {
		return MergeVerdict{Verdict: VerdictNotMergeable, Reason: manualCIReason(ci)}
	}
	if ci != nil && !isCIPassed(ci.Status) {
		return MergeVerdict{Verdict: VerdictWaiting, Reason: pendingCIReason(ci)}
	}

	if threads := len(mr.UnresolvedThreads); threads > 0 {
		return MergeVerdict{
			Verdict: VerdictUnresolvedThreads,
			Reason:  fmt.Sprintf("%d unresolved thread(s); expected while review is open, the next review resolves them", threads),
		}
	}

	if mr.Draft {
		return MergeVerdict{Verdict: VerdictNotMergeable, Reason: "draft"}
	}
	if isMergeStatusPending(status) {
		return MergeVerdict{Verdict: VerdictWaiting, Reason: fmt.Sprintf("merge status %s", status)}
	}
	if status == "changes_requested" || status == "requested_changes" {
		reqBy := sortedUnique(mr.Reviews.ChangesRequestedBy)
		if len(reqBy) > 0 {
			return MergeVerdict{
				Verdict: VerdictNotMergeable,
				Reason:  fmt.Sprintf("changes requested by %s", joinCapped(reqBy, 3)),
			}
		}
		return MergeVerdict{Verdict: VerdictNotMergeable, Reason: "changes requested"}
	}
	if status == "not_approved" {
		return MergeVerdict{Verdict: VerdictNotMergeable, Reason: "approval required"}
	}
	if status == "behind" || status == "need_rebase" {
		return MergeVerdict{Verdict: VerdictNotMergeable, Reason: "branch is behind target branch"}
	}
	if status == "missing_checks" && len(mr.MissingChecks) > 0 {
		return MergeVerdict{
			Verdict: VerdictNotMergeable,
			Reason:  fmt.Sprintf("missing required checks: %s", joinCapped(mr.MissingChecks, 3)),
		}
	}
	if status != "mergeable" {
		return MergeVerdict{Verdict: VerdictNotMergeable, Reason: fmt.Sprintf("merge status %s", status)}
	}

	if ci == nil {
		return MergeVerdict{Verdict: VerdictReady, Reason: "mergeable; project has no CI"}
	}
	return MergeVerdict{Verdict: VerdictReady, Reason: readyCIReason(ci)}
}

func isCIPassed(status string) bool {
	return status == "success" || status == "skipped"
}

func isCIFailed(status string) bool {
	return status == "failed" || status == "canceled"
}

// The forge is still computing these merge statuses; they settle on their own.
func isMergeStatusPending(status string) bool {
	switch status {
	case "unchecked", "checking", "preparing", "approvals_syncing", "ci_still_running":
		return true
	default:
		return false
	}
}

func failedCIReason(ci *CI) string {
	if ci.Pipeline != nil {
		return fmt.Sprintf("pipeline %d %s", ci.Pipeline.ID, ci.Status)
	}
	if ci.Status == string(FinalCanceled) {
		return "checks canceled"
	}
	var reqNames, allNames []string
	for _, f := range ci.Failed {
		allNames = append(allNames, f.Name)
		if f.Required != nil && *f.Required {
			reqNames = append(reqNames, f.Name)
		}
	}
	if len(reqNames) > 0 {
		return fmt.Sprintf("%d required check(s) failed: %s", len(reqNames), joinCapped(reqNames, 3))
	}
	if len(allNames) > 0 {
		return fmt.Sprintf("%d check(s) failed: %s", len(allNames), joinCapped(allNames, 3))
	}
	return "checks " + ci.Status
}

func manualCIReason(ci *CI) string {
	if ci.Pipeline != nil {
		return fmt.Sprintf("pipeline %d waits on a manual job", ci.Pipeline.ID)
	}
	return "checks wait on manual approval"
}

func pendingCIReason(ci *CI) string {
	if ci.Pipeline != nil {
		return fmt.Sprintf("pipeline %d %s", ci.Pipeline.ID, ci.Status)
	}
	if ci.Checks != nil && ci.Checks.Pending > 0 {
		return fmt.Sprintf("%d check(s) pending", ci.Checks.Pending)
	}
	return "checks " + ci.Status
}

func readyCIReason(ci *CI) string {
	if ci.Pipeline != nil {
		return fmt.Sprintf("mergeable; pipeline %d %s", ci.Pipeline.ID, ci.Status)
	}
	optionalFailed := 0
	for _, f := range ci.Failed {
		if f.Required != nil && !*f.Required {
			optionalFailed++
		}
	}
	if optionalFailed > 0 {
		return fmt.Sprintf("mergeable; checks passed (%d optional failed)", optionalFailed)
	}
	return "mergeable; checks " + ci.Status
}

func joinCapped(items []string, limit int) string {
	if len(items) <= limit {
		return strings.Join(items, ", ")
	}
	return fmt.Sprintf("%s (+%d more)", strings.Join(items[:limit], ", "), len(items)-limit)
}
