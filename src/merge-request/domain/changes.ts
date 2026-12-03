import { Result, Schema } from "effect"
import { parseTimestamp } from "../../shared/time.js"
import { decide } from "./merge-verdict.js"
import { type Baseline, type Change, FinalStatus, type MrSnapshot } from "./model.js"

type Note = MrSnapshot["notes"][number]

const isFinal = (status: string): status is FinalStatus => Schema.is(FinalStatus)(status)
const SNIPPET_CHARS = 120

export const snippet = (body: string): string => body.slice(0, SNIPPET_CHARS)

// `MrSnapshot` and `Cursor` check every note and cursor time, so parsing cannot fail here.
const micros = (at: string): number => Result.getOrThrow(parseTimestamp(at))

// Resolving a thread sets its note's edit time to the resolve time; only a real edit makes the note news again.
const noteTime = (note: Note): string =>
  note.edited_at !== null && (note.resolved_at === null || micros(note.edited_at) !== micros(note.resolved_at))
    ? note.edited_at
    : note.created_at

// Forge times may share a second, so the ids at the newest time tell those notes apart.
const isAfter = (note: Note, through: Baseline["notes_through"]): boolean => {
  if (through === null) return true
  const at = micros(noteTime(note))
  return at > micros(through.at) || (at === micros(through.at) && !through.ids.includes(note.id))
}

const advance = (through: Baseline["notes_through"], notes: ReadonlyArray<Note>): Baseline["notes_through"] =>
  notes.reduce((acc, note) => {
    const at = noteTime(note)
    if (acc === null || micros(at) > micros(acc.at)) return { at, ids: [note.id] }
    if (micros(at) === micros(acc.at) && !acc.ids.includes(note.id)) return { at: acc.at, ids: [...acc.ids, note.id] }
    return acc
  }, through)

// A retry of the same pipeline can finish in the same status between two reads; only its finish time tells.
// Without both times (an old cursor, or a finish GitLab gave no time), the same id and status is the same result,
// and a known time later fills in the missing one, so the next retry is news.
const isNewFinish = (reported: Baseline["pipeline"], pipeline: NonNullable<MrSnapshot["pipeline"]>): boolean => {
  if (reported === null || reported.id !== pipeline.id || reported.status !== pipeline.status) return true
  if (reported.finished_at === null || pipeline.finished_at === null) return false
  return micros(pipeline.finished_at) > micros(reported.finished_at)
}

/** A baseline of everything in this read, so a watch from it reports only what changes after it. */
export const baselineOf = (mr: MrSnapshot, notesThrough: Baseline["notes_through"] = null): Baseline => ({
  head: mr.head,
  pipeline:
    mr.pipeline !== null && isFinal(mr.pipeline.status)
      ? { id: mr.pipeline.id, status: mr.pipeline.status, finished_at: mr.pipeline.finished_at }
      : null,
  verdict: decide(mr).verdict,
  draft: mr.draft,
  notes_through: advance(notesThrough, mr.notes),
})

export const detectChanges = (
  baseline: Baseline,
  mr: MrSnapshot,
): { readonly changes: ReadonlyArray<Change>; readonly next: Baseline } => {
  const current = baselineOf(mr, baseline.notes_through)
  const changes: Array<Change> = []

  const pushed = mr.head !== baseline.head
  if (pushed) changes.push({ kind: "pushed", from: baseline.head, to: mr.head })

  const reported = pushed ? null : baseline.pipeline
  const { pipeline } = mr
  const pipelineFinished = pipeline !== null && isFinal(pipeline.status) && isNewFinish(reported, pipeline)
  if (pipelineFinished)
    changes.push({
      kind: "pipeline_finished",
      status: pipeline.status,
      failed_jobs: pipeline.failed_jobs,
      downstream: pipeline.downstream,
    })

  const comments = mr.notes.filter((note) => isAfter(note, baseline.notes_through))
  if (comments.length > 0)
    changes.push({
      kind: "comments",
      comments: comments.map((note) => ({
        author: note.author,
        by_you: note.author === mr.username,
        path: note.path,
        thread: note.thread,
        snippet: snippet(note.body),
        url: note.url,
      })),
    })

  // A move into WAITING is kept but not reported: it settles on its own, and the verdict it settles on is the news.
  const { verdict, reason } = decide(mr)
  if (verdict !== baseline.verdict && verdict !== "WAITING")
    changes.push({ kind: "verdict", from: baseline.verdict, to: verdict, reason })
  // Leaving draft can keep the verdict (NOT_MERGEABLE while approval is pending), and the forge logs it as a system note.
  if (mr.draft !== baseline.draft) changes.push({ kind: "draft", draft: mr.draft })
  // Not kept in the baseline: a watch on an ended merge request returns at once instead of waiting for news
  // that cannot come.
  if (mr.state === "merged" || mr.state === "closed") changes.push({ kind: "ended", state: mr.state })

  const fillsTime = reported?.finished_at === null && current.pipeline !== null && current.pipeline.finished_at !== null
  const nextPipeline = pipelineFinished || fillsTime ? current.pipeline : reported
  return { changes, next: { ...current, pipeline: nextPipeline } }
}
