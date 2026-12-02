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

/** A baseline of everything in this read, so a watch from it reports only what changes after it. */
export const baselineOf = (mr: MrSnapshot, notesThrough: Baseline["notes_through"] = null): Baseline => ({
  head: mr.head,
  pipeline:
    mr.pipeline === null
      ? null
      : { id: mr.pipeline.id, status: isFinal(mr.pipeline.status) ? mr.pipeline.status : null },
  conflicts: mr.conflicts || mr.detailed_merge_status === "conflict",
  mergeable: decide(mr).verdict === "READY",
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

  // A push clears what was reported for the old head's pipeline. A rerun pipeline that goes back to running
  // and finishes again in the same status is reported again.
  const reported = pushed ? null : baseline.pipeline
  const { pipeline } = mr
  const pipelineFinished =
    pipeline !== null &&
    isFinal(pipeline.status) &&
    !(reported?.id === pipeline.id && reported.status === pipeline.status)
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

  if (current.conflicts && !baseline.conflicts) changes.push({ kind: "conflicts" })
  if (current.mergeable && !baseline.mergeable) changes.push({ kind: "mergeable" })
  // Not kept in the baseline: a watch on an ended merge request returns at once instead of waiting for news
  // that cannot come.
  if (mr.state === "merged" || mr.state === "closed") changes.push({ kind: "ended", state: mr.state })

  // A read without a pipeline keeps the one already reported, so it does not report its final status again.
  const keepPipeline = !pushed && pipeline === null
  return { changes, next: keepPipeline ? { ...current, pipeline: baseline.pipeline } : current }
}
