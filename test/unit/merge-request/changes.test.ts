import { describe, expect, it } from "@effect/vitest"
import { Schema } from "effect"
import { baselineOf, detectChanges } from "../../../src/merge-request/domain/changes.js"
import { type Baseline, type Change, Cursor, type MrSnapshot } from "../../../src/merge-request/domain/model.js"

const URL = "https://gitlab.com/group/project/-/merge_requests/42"

const BASE: MrSnapshot = {
  username: "me",
  state: "opened",
  draft: false,
  head: "aaa111",
  detailed_merge_status: "ci_still_running",
  conflicts: false,
  pipeline: {
    id: 10,
    status: "running",
    url: `${URL}/pipelines/10`,
    finished_at: null,
    failed_jobs: [],
    downstream: [],
  },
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

// A pipeline result also moves the verdict; tests of other kinds leave that change out.
const withoutVerdict = (changes: ReadonlyArray<Change>) => changes.filter((c) => c.kind !== "verdict")

// The change kinds of each read in turn, so a missed event cannot be hidden by a duplicate on another read.
const kindsPerRead = (from: Baseline, reads: ReadonlyArray<MrSnapshot>) => {
  let baseline = from
  return reads.map((mr) => {
    const { changes, next } = detectChanges(baseline, mr)
    baseline = next
    return withoutVerdict(changes).map((c) => c.kind)
  })
}

// The pipeline the baseline holds after the first n reads.
const pipelineAfter = (from: Baseline, reads: ReadonlyArray<MrSnapshot>, n: number) =>
  reads.slice(0, n).reduce((baseline, mr) => detectChanges(baseline, mr).next, from).pipeline

// Pipeline passed while the forge still checks the merge status: WAITING.
const PASSED: MrSnapshot = {
  ...BASE,
  detailed_merge_status: "checking",
  pipeline: { ...BASE.pipeline!, status: "success" },
}
const READY: MrSnapshot = { ...PASSED, detailed_merge_status: "mergeable" }

const T1 = "2026-12-03T04:00:00Z"
const T2 = "2026-12-03T05:00:00Z"
const failedAt = (finished_at: string | null, id = 10): MrSnapshot => ({
  ...BASE,
  pipeline: { ...BASE.pipeline!, id, status: "failed", finished_at },
})
const legacyCursor = (status: string | null): Baseline =>
  Schema.decodeUnknownSync(Cursor)(
    `v1.${Buffer.from(JSON.stringify({ ...baselineOf(BASE), pipeline: { id: 10, status } })).toString("base64url")}`,
  )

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
    expect(withoutVerdict(changes)).toEqual([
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

  const F = "pipeline_finished"
  it.each([
    {
      name: "a read without a pipeline keeps the reported finish, so the later finish is news",
      from: baselineOf(failedAt(T1)),
      reads: [{ ...BASE, pipeline: null }, failedAt(T2)],
      kinds: [[], [F]],
      kept: { reads: 1, pipeline: { id: 10, status: "failed", finished_at: T1 } },
    },
    {
      name: "a retry is reported once per finish, whether or not a read saw it running",
      from: baselineOf(BASE),
      reads: [failedAt(T1), BASE, failedAt(T1), failedAt(T2), failedAt(T2)],
      kinds: [[F], [], [], [F], []],
      kept: { reads: 2, pipeline: { id: 10, status: "failed", finished_at: T1 } },
    },
    {
      name: "a finish read without its time keeps the known time, so the later finish is news",
      from: baselineOf(failedAt(T1)),
      reads: [failedAt(null), failedAt(T2)],
      kinds: [[], [F]],
    },
    {
      name: "an older finish time does not rewind the reported one",
      from: baselineOf(failedAt(T2)),
      reads: [failedAt(T1), failedAt(T2)],
      kinds: [[], []],
    },
    {
      name: "a new pipeline on the same head is news at the same time",
      from: baselineOf(failedAt(T1)),
      reads: [failedAt(T1, 11)],
      kinds: [[F]],
    },
    {
      name: "a cursor from before finish times takes the next time silently, then reports a later one",
      from: legacyCursor("failed"),
      reads: [failedAt(T1), failedAt(T2)],
      kinds: [[], [F]],
    },
    {
      name: "a cursor with a null legacy status reports the next finish",
      from: legacyCursor(null),
      reads: [failedAt(T1)],
      kinds: [[F]],
    },
  ])("$name", ({ from, reads, kinds, kept }) => {
    expect(kindsPerRead(from, reads)).toEqual(kinds)
    if (kept) expect(pipelineAfter(from, reads, kept.reads)).toEqual(kept.pipeline)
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

  it("verdict fires once when a settled merge status leaves WAITING, with the verdict's reason", () => {
    const { changes, again } = twice(baselineOf(PASSED), { ...PASSED, detailed_merge_status: "not_approved" })
    expect(changes).toEqual([
      {
        kind: "verdict",
        from: "WAITING",
        to: "NOT_MERGEABLE",
        reason: "merge status not_approved; only approval is pending",
      },
    ])
    expect(again).toEqual([])
  })

  it("a move into WAITING is not reported but is kept, so the move back to READY is", () => {
    const { changes, next } = detectChanges(baselineOf(READY), PASSED)
    expect(changes).toEqual([])
    expect(detectChanges(next, READY).changes).toEqual([
      { kind: "verdict", from: "WAITING", to: "READY", reason: expect.any(String) },
    ])
  })

  it("a new reason under the same verdict, with draft unchanged, is not a change", () => {
    const blocked = { ...PASSED, detailed_merge_status: "blocked_status" }
    const notApproved = { ...PASSED, detailed_merge_status: "not_approved" }
    expect(detectChanges(baselineOf(notApproved), blocked).changes).toEqual([])
  })

  it("leaving draft wakes once even when the verdict stays NOT_MERGEABLE", () => {
    const notApproved = { ...PASSED, detailed_merge_status: "not_approved" }
    const { changes, again } = twice(baselineOf({ ...notApproved, draft: true }), notApproved)
    expect(changes).toEqual([{ kind: "draft", draft: false }])
    expect(again).toEqual([])
  })

  it("marking draft wakes with the verdict change it causes", () => {
    const { changes, again } = twice(baselineOf(READY), { ...READY, draft: true })
    expect(changes).toEqual([
      { kind: "verdict", from: "READY", to: "NOT_MERGEABLE", reason: "MR is draft" },
      { kind: "draft", draft: true },
    ])
    expect(again).toEqual([])
  })

  it.each([
    { name: "the conflicts flag", mr: { ...PASSED, conflicts: true }, to: "CONFLICTS" },
    { name: "a conflict merge status", mr: { ...PASSED, detailed_merge_status: "conflict" }, to: "CONFLICTS" },
  ])("$name arrives as a verdict change to $to", ({ mr, to }) => {
    expect(detectChanges(baselineOf(PASSED), mr).changes).toEqual([
      { kind: "verdict", from: "WAITING", to, reason: expect.any(String) },
    ])
  })

  it.each(["merged", "closed"] as const)("ended reports %s on every read, since nothing more can come", (state) => {
    const { changes, again } = twice(baselineOf(BASE), { ...BASE, state })
    expect(changes).toEqual([
      { kind: "verdict", from: "WAITING", to: "MERGED_OR_CLOSED", reason: `MR is ${state}` },
      { kind: "ended", state },
    ])
    expect(again).toEqual([{ kind: "ended", state }])
  })
})
