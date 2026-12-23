package domain

import "fmt"

// Decide computes the merge verdict from a snapshot, evaluating rules strictly top-to-bottom.
// CI outranks open threads so a pipeline failure shows while review is still open.
func Decide(mr MrSnapshot) MergeVerdict {
	status := mr.DetailedMergeStatus
	pipeline := mr.Pipeline

	if mr.State != StateOpened {
		return MergeVerdict{Verdict: VerdictMergedOrClosed, Reason: fmt.Sprintf("MR is %s", mr.State)}
	}
	if mr.Conflicts || status == "conflict" {
		return MergeVerdict{Verdict: VerdictConflicts, Reason: "merge conflicts with the target branch"}
	}

	if pipeline == nil && mr.ProjectHasPipelines {
		return MergeVerdict{Verdict: VerdictWaiting, Reason: "no pipeline for the head commit yet"}
	}
	if pipeline != nil && isPipelineFailed(pipeline.Status) {
		return MergeVerdict{
			Verdict: VerdictPipelineFailed,
			Reason:  fmt.Sprintf("%s %s", pipelineLabel(pipeline.ID), pipeline.Status),
		}
	}
	if pipeline != nil && pipeline.Status == string(FinalManual) {
		reason := fmt.Sprintf("pipeline %d waits on a manual job", pipeline.ID)
		if pipeline.ID == 0 {
			reason = "checks wait on a manual job"
		}
		return MergeVerdict{
			Verdict: VerdictNotMergeable,
			Reason:  reason,
		}
	}
	if pipeline != nil && !isPipelinePassed(pipeline.Status) {
		return MergeVerdict{
			Verdict: VerdictWaiting,
			Reason:  fmt.Sprintf("%s %s", pipelineLabel(pipeline.ID), pipeline.Status),
		}
	}

	if threads := len(mr.UnresolvedThreads); threads > 0 {
		return MergeVerdict{
			Verdict: VerdictUnresolvedThreads,
			Reason:  fmt.Sprintf("%d unresolved thread(s); expected while review is open, the next review resolves them", threads),
		}
	}

	if mr.Draft {
		return MergeVerdict{Verdict: VerdictNotMergeable, Reason: "MR is draft"}
	}
	if isMergeStatusPending(status) {
		return MergeVerdict{Verdict: VerdictWaiting, Reason: fmt.Sprintf("merge status %s", status)}
	}
	if status == "not_approved" {
		return MergeVerdict{
			Verdict: VerdictNotMergeable,
			Reason:  "merge status not_approved; only approval is pending",
		}
	}
	if status != "mergeable" {
		return MergeVerdict{Verdict: VerdictNotMergeable, Reason: fmt.Sprintf("merge status %s", status)}
	}

	if pipeline == nil {
		return MergeVerdict{Verdict: VerdictReady, Reason: "mergeable; project has no CI"}
	}
	return MergeVerdict{
		Verdict: VerdictReady,
		Reason:  fmt.Sprintf("mergeable; %s %s", pipelineLabel(pipeline.ID), pipeline.Status),
	}
}

func pipelineLabel(id int64) string {
	if id == 0 {
		return "checks"
	}
	return fmt.Sprintf("pipeline %d", id)
}

func isPipelinePassed(status string) bool {
	return status == "success" || status == "skipped"
}

func isPipelineFailed(status string) bool {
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
