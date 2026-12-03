import { describe, expect, it } from "@effect/vitest"
import { decide } from "../../../src/merge-request/domain/merge-verdict.js"
import type { MrSnapshot } from "../../../src/merge-request/domain/model.js"

const READY: MrSnapshot = {
  username: "me",
  state: "opened",
  draft: false,
  head: "abc123",
  detailed_merge_status: "mergeable",
  conflicts: false,
  pipeline: {
    id: 1,
    status: "success",
    url: "https://gitlab.com/p/1",
    finished_at: "2026-12-03T03:00:00Z",
    failed_jobs: [],
    downstream: [],
  },
  project_has_pipelines: true,
  approvals: { approved: true, approvals_left: 0, approved_by: ["someone"] },
  unresolved_threads: [],
  notes: [],
}

const pipeline = (status: string) => ({ ...READY.pipeline!, status })
const threads = (n: number) =>
  Array.from({ length: n }, (_, i) => ({ author: "someone", path: null, body: "why?", url: `#note_${i}` }))
const verdictOf = (overrides: Partial<MrSnapshot>) => decide({ ...READY, ...overrides })

describe("decide", () => {
  it("ready needs a passing pipeline, no threads, and a mergeable status", () => {
    expect(verdictOf({}).verdict).toBe("READY")
    expect(verdictOf({ pipeline: pipeline("skipped") }).verdict).toBe("READY")
  })

  it("a project with no pipelines counts as no CI, not as waiting", () => {
    const result = verdictOf({ pipeline: null, project_has_pipelines: false })
    expect(result.verdict).toBe("READY")
    expect(result.reason).toMatch(/no CI/u)
    expect(verdictOf({ pipeline: null, project_has_pipelines: true }).verdict).toBe("WAITING")
  })

  it.each([
    [{ state: "merged" }, "MERGED_OR_CLOSED"],
    [{ state: "closed", conflicts: true }, "MERGED_OR_CLOSED"],
    [{ conflicts: true }, "CONFLICTS"],
    [{ detailed_merge_status: "conflict" }, "CONFLICTS"],
    [{ pipeline: pipeline("failed") }, "PIPELINE_FAILED"],
    [{ pipeline: pipeline("canceled") }, "PIPELINE_FAILED"],
    [{ pipeline: pipeline("running") }, "WAITING"],
    [{ pipeline: pipeline("manual") }, "NOT_MERGEABLE"],
  ] as const)("%o is %s", (overrides, verdict) => {
    expect(verdictOf(overrides).verdict).toBe(verdict)
  })

  it.each(["unchecked", "checking", "preparing", "approvals_syncing", "ci_still_running"])(
    "merge status %s is still being computed, so it waits",
    (status) => {
      expect(verdictOf({ detailed_merge_status: status })).toEqual({
        verdict: "WAITING",
        reason: `merge status ${status}`,
      })
    },
  )

  it("reasons say when a blocker only means review or approval is pending", () => {
    expect(verdictOf({ unresolved_threads: threads(2) })).toEqual({
      verdict: "UNRESOLVED_THREADS",
      reason: "2 unresolved thread(s); expected while review is open, the next review resolves them",
    })
    expect(verdictOf({ detailed_merge_status: "not_approved" })).toEqual({
      verdict: "NOT_MERGEABLE",
      reason: "merge status not_approved; only approval is pending",
    })
    expect(verdictOf({ draft: true })).toEqual({ verdict: "NOT_MERGEABLE", reason: "MR is draft" })
    expect(verdictOf({ detailed_merge_status: "blocked_status" })).toEqual({
      verdict: "NOT_MERGEABLE",
      reason: "merge status blocked_status",
    })
  })

  it("conflicts outrank CI, and CI is reported while review threads are open", () => {
    expect(verdictOf({ conflicts: true, pipeline: pipeline("running") }).verdict).toBe("CONFLICTS")
    expect(verdictOf({ unresolved_threads: threads(1), pipeline: pipeline("running") }).verdict).toBe("WAITING")
    expect(verdictOf({ unresolved_threads: threads(1), pipeline: pipeline("failed") }).verdict).toBe("PIPELINE_FAILED")
    expect(verdictOf({ unresolved_threads: threads(1), pipeline: null }).verdict).toBe("WAITING")
    expect(verdictOf({ unresolved_threads: threads(1), pipeline: pipeline("manual") }).verdict).toBe("NOT_MERGEABLE")
    expect(verdictOf({ unresolved_threads: threads(1) }).verdict).toBe("UNRESOLVED_THREADS")
  })
})
