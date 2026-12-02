import { describe, expect, it } from "@effect/vitest"
import { baselineOf, detectChanges } from "../../../src/merge-request/domain/changes.js"
import type { Baseline, MrSnapshot } from "../../../src/merge-request/domain/model.js"

const URL = "https://gitlab.com/group/project/-/merge_requests/42"

const BASE: MrSnapshot = {
  username: "me",
  state: "opened",
  draft: false,
  head: "aaa111",
  detailed_merge_status: "ci_still_running",
  conflicts: false,
  pipeline: { id: 10, status: "running", url: `${URL}/pipelines/10`, failed_jobs: [], downstream: [] },
  project_has_pipelines: true,
  approvals: { approved: true, approvals_left: 0, approved_by: ["someone"] },
  unresolved_threads: [],
  notes: [],
}

type Note = MrSnapshot["notes"][number]
const note = (id: string, created_at: string, more: Partial<Note> = {}): Note => ({
  id,
  author: "someone",
  path: "src/a.ts",
  body: `note ${id}`,
  url: `${URL}#note_${id}`,
  created_at,
  edited_at: null,
  resolved_at: null,
  thread: "unresolved",
  ...more,
})

const twice = (baseline: Baseline, mr: MrSnapshot) => {
  const first = detectChanges(baseline, mr)
  return { changes: first.changes, again: detectChanges(first.next, mr).changes }
}

const NOTE_1 = note("1", "2026-12-03T04:00:00Z")

const kindsOver = (reads: ReadonlyArray<MrSnapshot>) => {
  let baseline = baselineOf(reads[0]!)
  return reads.slice(1).flatMap((mr) => {
    const { changes, next } = detectChanges(baseline, mr)
    baseline = next
    return changes.map((c) => c.kind)
  })
}

describe("detectChanges", () => {
  it("reports nothing against the baseline of the same read, as a watch from inspect's cursor starts", () => {
    const mr = { ...BASE, notes: [NOTE_1], conflicts: true, pipeline: { ...BASE.pipeline!, status: "failed" } }
    expect(detectChanges(baselineOf(mr), mr).changes).toEqual([])
  })

  it("pushed fires once, from the old head to the new", () => {
    const { changes, again } = twice(baselineOf(BASE), { ...BASE, head: "bbb222", pipeline: null })
    expect(changes).toEqual([{ kind: "pushed", from: "aaa111", to: "bbb222" }])
    expect(again).toEqual([])
  })

  it("a push clears the pipeline baseline, so the new head's result is reported", () => {
    const failed = { ...BASE, pipeline: { ...BASE.pipeline!, status: "failed" } }
    const { changes } = twice(baselineOf(failed), { ...failed, head: "bbb222" })
    expect(changes.map((c) => c.kind)).toEqual(["pushed", "pipeline_finished"])
  })

  it("a push to a head with no pipeline yet clears the reported one from the next baseline", () => {
    const failed = { ...BASE, pipeline: { ...BASE.pipeline!, status: "failed" } }
    const { next } = detectChanges(baselineOf(failed), { ...failed, head: "bbb222", pipeline: null })
    expect(next.pipeline).toBeNull()
  })

  it.each(["success", "failed", "canceled", "manual"])("pipeline_finished fires once for %s", (status) => {
    const pipeline = {
      ...BASE.pipeline!,
      status,
      failed_jobs: [{ name: "test", url: `${URL}/jobs/1` }],
      downstream: [{ job: "deploy", status: "manual" }],
    }
    const { changes, again } = twice(baselineOf(BASE), { ...BASE, pipeline })
    expect(changes).toEqual([
      { kind: "pipeline_finished", status, failed_jobs: pipeline.failed_jobs, downstream: pipeline.downstream },
    ])
    expect(again).toEqual([])
  })

  it("a pipeline still running is not a change, and a new final status of the same pipeline is", () => {
    expect(
      detectChanges(baselineOf(BASE), { ...BASE, pipeline: { ...BASE.pipeline!, status: "pending" } }).changes,
    ).toEqual([])
    const failed = { ...BASE, pipeline: { ...BASE.pipeline!, status: "failed" } }
    const { changes } = twice(baselineOf(failed), { ...BASE, pipeline: { ...BASE.pipeline!, status: "success" } })
    expect(changes).toEqual([{ kind: "pipeline_finished", status: "success", failed_jobs: [], downstream: [] }])
  })

  it("a read without a pipeline keeps the reported status, so the same pipeline failing again is not news", () => {
    const failed = { ...BASE, pipeline: { ...BASE.pipeline!, status: "failed" } }
    expect(kindsOver([BASE, failed, { ...BASE, pipeline: null }, failed])).toEqual(["pipeline_finished"])
  })

  it("a retry of the same pipeline that runs and fails again is reported again", () => {
    const failed = { ...BASE, pipeline: { ...BASE.pipeline!, status: "failed" } }
    expect(kindsOver([BASE, failed, BASE, failed])).toEqual(["pipeline_finished", "pipeline_finished"])
  })

  it("comments reports new notes once, marking the reader's own as by_you", () => {
    const mine = note("2", "2026-12-03T04:01:00Z", { author: "me", path: null, thread: null })
    const { changes, again } = twice(baselineOf(BASE), { ...BASE, notes: [NOTE_1, mine] })
    expect(changes).toEqual([
      {
        kind: "comments",
        comments: [
          {
            author: "someone",
            by_you: false,
            path: "src/a.ts",
            thread: "unresolved",
            snippet: "note 1",
            url: NOTE_1.url,
          },
          { author: "me", by_you: true, path: null, thread: null, snippet: "note 2", url: mine.url },
        ],
      },
    ])
    expect(again).toEqual([])
  })

  it("an edit that only resolves the thread is not a comment, a later real edit is", () => {
    const baseline = baselineOf({ ...BASE, notes: [NOTE_1] })
    const resolvedAt = "2026-12-03T05:00:00Z"
    const resolved = { ...NOTE_1, edited_at: resolvedAt, resolved_at: resolvedAt, thread: "resolved" as const }
    expect(detectChanges(baseline, { ...BASE, notes: [resolved] }).changes).toEqual([])
    for (const spelling of ["2026-12-03T05:00:00.000Z", "2026-12-03T12:00:00+07:00"]) {
      const respelled = { ...resolved, resolved_at: spelling }
      expect(detectChanges(baseline, { ...BASE, notes: [respelled] }).changes).toEqual([])
    }

    const edited = { ...resolved, edited_at: "2026-12-03T05:00:01Z", body: "reworded" }
    const { changes, again } = twice(baseline, { ...BASE, notes: [edited] })
    expect(changes).toEqual([
      { kind: "comments", comments: [expect.objectContaining({ snippet: "reworded", url: NOTE_1.url })] },
    ])
    expect(again).toEqual([])
  })

  it("tells notes at the same second apart by id", () => {
    const baseline = baselineOf({ ...BASE, notes: [NOTE_1] })
    // Same instant, written with a fraction: times compare as instants, not strings.
    const sameSecond = note("3", "2026-12-03T04:00:00.000Z")
    const { changes, again } = twice(baseline, { ...BASE, notes: [NOTE_1, sameSecond] })
    expect(changes).toEqual([{ kind: "comments", comments: [expect.objectContaining({ url: sameSecond.url })] }])
    expect(again).toEqual([])
  })

  it("keeps the newest note time when a read no longer lists older notes", () => {
    const { next } = detectChanges(baselineOf({ ...BASE, notes: [NOTE_1] }), BASE)
    expect(detectChanges(next, { ...BASE, notes: [NOTE_1] }).changes).toEqual([])
  })

  it.each([
    { name: "the conflicts flag", mr: { ...BASE, conflicts: true } },
    { name: "a conflict merge status", mr: { ...BASE, detailed_merge_status: "conflict" } },
  ])("conflicts fires once on $name", ({ mr }) => {
    const { changes, again } = twice(baselineOf(BASE), mr)
    expect(changes).toEqual([{ kind: "conflicts" }])
    expect(again).toEqual([])
  })

  it("mergeable fires once when the verdict becomes READY", () => {
    const ready = { ...BASE, detailed_merge_status: "mergeable", pipeline: { ...BASE.pipeline!, status: "success" } }
    const { changes, again } = twice(baselineOf({ ...ready, detailed_merge_status: "not_approved" }), ready)
    expect(changes).toEqual([{ kind: "mergeable" }])
    expect(again).toEqual([])
  })

  it.each(["merged", "closed"] as const)("ended reports %s on every read, since nothing more can come", (state) => {
    const { changes, again } = twice(baselineOf(BASE), { ...BASE, state })
    expect(changes).toEqual([{ kind: "ended", state }])
    expect(again).toEqual([{ kind: "ended", state }])
  })
})
