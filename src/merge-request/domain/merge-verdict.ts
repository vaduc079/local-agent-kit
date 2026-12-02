import type { MergeVerdict, MrSnapshot } from "./model.js"

const PIPELINE_PASSED = new Set(["success", "skipped"])
const PIPELINE_FAILED = new Set(["failed", "canceled"])
// The forge is still computing these merge statuses; they settle on their own.
const MERGE_STATUS_PENDING = new Set(["unchecked", "checking", "preparing", "approvals_syncing", "ci_still_running"])

const verdict = (name: MergeVerdict["verdict"], reason: string): MergeVerdict => ({ verdict: name, reason })

// CI outranks open threads, so a failure shows while review is still open.
export const decide = (mr: MrSnapshot): MergeVerdict => {
  const status = mr.detailed_merge_status
  const { pipeline } = mr

  if (mr.state !== "opened") return verdict("MERGED_OR_CLOSED", `MR is ${mr.state}`)
  if (mr.conflicts || status === "conflict") return verdict("CONFLICTS", "merge conflicts with the target branch")

  if (pipeline === null && mr.project_has_pipelines) return verdict("WAITING", "no pipeline for the head commit yet")
  if (pipeline !== null && PIPELINE_FAILED.has(pipeline.status))
    return verdict("PIPELINE_FAILED", `pipeline ${pipeline.id} ${pipeline.status}`)
  if (pipeline !== null && pipeline.status === "manual")
    return verdict("NOT_MERGEABLE", `pipeline ${pipeline.id} waits on a manual job`)
  if (pipeline !== null && !PIPELINE_PASSED.has(pipeline.status))
    return verdict("WAITING", `pipeline ${pipeline.id} ${pipeline.status}`)
  const threads = mr.unresolved_threads.length
  if (threads > 0)
    return verdict(
      "UNRESOLVED_THREADS",
      `${threads} unresolved thread(s); expected while review is open, the next review resolves them`,
    )

  if (mr.draft) return verdict("NOT_MERGEABLE", "MR is draft")
  if (MERGE_STATUS_PENDING.has(status)) return verdict("WAITING", `merge status ${status}`)
  if (status === "not_approved") return verdict("NOT_MERGEABLE", "merge status not_approved; only approval is pending")
  if (status !== "mergeable") return verdict("NOT_MERGEABLE", `merge status ${status}`)
  return verdict(
    "READY",
    pipeline === null ? "mergeable; project has no CI" : `mergeable; pipeline ${pipeline.id} ${pipeline.status}`,
  )
}
