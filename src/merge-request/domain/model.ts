import { Duration, Effect, Schema, SchemaTransformation } from "effect"
import { Timestamp } from "../../shared/time.js"

const NonEmpty = Schema.String.check(Schema.isNonEmpty())
const Hints = Schema.Array(Schema.String)

// glab sends its token to the host it queries, so a URL from untrusted text must not pick the host.
// `.` and `..` segments are rejected: the URL would name a different project than the path the forge reads.
const MR_URL =
  /^https:\/\/gitlab\.com\/((?:(?!\.\.?\/)[\w.-]+\/)+(?!\.\.?\/)[\w.-]+)\/-\/merge_requests\/([1-9][0-9]{0,9})$/u

export const MrRef = Schema.String.check(
  Schema.isPattern(MR_URL, {
    message: "Expected https://gitlab.com/<group>/<project>/-/merge_requests/<iid>",
  }),
)
  .annotate({ description: "The merge request URL: https://gitlab.com/<group>/<project>/-/merge_requests/<iid>." })
  .pipe(
    Schema.decodeTo(
      Schema.Struct({ url: Schema.String, project: Schema.String, iid: Schema.Int }),
      SchemaTransformation.transform({
        decode: (url: string) => {
          const [, project, iid] = MR_URL.exec(url) as unknown as [string, string, string]
          return { url, project, iid: Number(iid) }
        },
        encode: (ref: { readonly url: string }) => ref.url,
      }),
    ),
  )
export type MrRef = typeof MrRef.Type

// Forge values are lower case (`opened`, `failed`, `not_approved`); an adapter lower-cases upper-case enums.
const Job = Schema.Struct({ name: Schema.String, url: Schema.String })
const Downstream = Schema.Struct({
  job: Schema.String,
  /** The downstream pipeline's status, or the bridge job's own when it started none (a manual bridge). */
  status: Schema.String,
})

const Pipeline = Schema.Struct({
  id: Schema.Int,
  status: Schema.String,
  url: Schema.String,
  /** Forge-reported finish time, when available. */
  finished_at: Schema.NullOr(Timestamp),
  /** Failed jobs, without `allow_failure` ones. */
  failed_jobs: Schema.Array(Job),
  downstream: Schema.Array(Downstream),
})

const Approvals = Schema.Struct({
  approved: Schema.Boolean,
  approvals_left: Schema.Int,
  approved_by: Schema.Array(Schema.String),
})

const MrState = Schema.Literals(["opened", "closed", "merged", "locked"])

const Thread = Schema.Struct({
  author: Schema.String,
  path: Schema.NullOr(Schema.String),
  body: Schema.String,
  url: Schema.String,
})

/** A user (non-system) note. Times are the forge's ISO 8601 strings, never the local clock. */
const Note = Schema.Struct({
  id: Schema.String,
  author: Schema.String,
  path: Schema.NullOr(Schema.String),
  body: Schema.String,
  url: Schema.String,
  created_at: Timestamp,
  /** Resolving a thread also sets this, to `resolved_at`. */
  edited_at: Schema.NullOr(Timestamp),
  resolved_at: Schema.NullOr(Timestamp),
  thread: Schema.NullOr(Schema.Literals(["unresolved", "resolved"])),
})

export const MrSnapshot = Schema.Struct({
  username: Schema.String,
  state: MrState,
  draft: Schema.Boolean,
  head: Schema.String,
  detailed_merge_status: Schema.String,
  conflicts: Schema.Boolean,
  /** The pipeline that tests the head, or null when none does yet. */
  pipeline: Schema.NullOr(Pipeline),
  /** With `pipeline` null: whether the project runs CI at all, so a missing pipeline means "not yet". */
  project_has_pipelines: Schema.Boolean,
  approvals: Approvals,
  unresolved_threads: Schema.Array(Thread),
  /**
   * User notes, oldest first. With `notesAfter` (the cursor's `notes_through.at`), every note created or edited
   * after it, up to the forge's page cap: past the cap the read fails `FORGE_ERROR` rather than return a partial
   * list. Without it, the newest page only.
   */
  notes: Schema.Array(Note),
})
export type MrSnapshot = typeof MrSnapshot.Type

const Verdict = Schema.Literals([
  "READY",
  "WAITING",
  "CONFLICTS",
  "UNRESOLVED_THREADS",
  "PIPELINE_FAILED",
  "NOT_MERGEABLE",
  "MERGED_OR_CLOSED",
])

const MergeVerdict = Schema.Struct({ verdict: Verdict, reason: Schema.String })
export type MergeVerdict = typeof MergeVerdict.Type

export const FinalStatus = Schema.Literals(["success", "failed", "canceled", "manual"])
export type FinalStatus = typeof FinalStatus.Type

const Baseline = Schema.Struct({
  head: Schema.String,
  pipeline: Schema.NullOr(
    Schema.Struct({
      id: Schema.Int,
      // Null only in cursors from before a running pipeline stopped clearing the reported status.
      status: Schema.NullOr(FinalStatus),
      finished_at: Schema.NullOr(Timestamp).pipe(Schema.withDecodingDefaultKey(Effect.succeed(null))),
    }),
  ),
  verdict: Verdict,
  // Missing only in cursors from before draft was kept: at most one extra wake, on a draft merge request.
  draft: Schema.Boolean.pipe(Schema.withDecodingDefaultKey(Effect.succeed(false))),
  /** The newest note time seen, and the ids of the notes at that time. */
  notes_through: Schema.NullOr(Schema.Struct({ at: Timestamp, ids: Schema.Array(Schema.String) })),
})
export type Baseline = typeof Baseline.Type

// Cursors from before the verdict was kept hold `conflicts` and `mergeable` instead.
const { verdict: _verdict, draft: _draft, ...sharedFields } = Baseline.fields
const LegacyBaseline = Schema.Struct({
  ...sharedFields,
  verdict: Schema.optionalKey(Schema.Never),
  draft: Schema.optionalKey(Schema.Never),
  conflicts: Schema.Boolean,
  mergeable: Schema.Boolean,
})
const WireFields = Schema.Union([Baseline, LegacyBaseline])
const WireBaseline = WireFields.pipe(
  Schema.decodeTo(
    Schema.toType(Baseline),
    SchemaTransformation.transform({
      decode: (wire: typeof WireFields.Type): Baseline => {
        if (!("conflicts" in wire)) return wire
        const { conflicts, mergeable, ...rest } = wire
        return { ...rest, draft: false, verdict: conflicts ? "CONFLICTS" : mergeable ? "READY" : "WAITING" }
      },
      encode: (baseline: Baseline): typeof WireFields.Type => baseline,
    }),
  ),
)

/** The wire cursor: `v1.<base64url JSON of the baseline>`. Callers treat it as opaque. */
export const Cursor = Schema.String.check(
  Schema.isPattern(/^v1\.[\w-]+$/u, { message: "Expected a cursor from lak mr" }),
)
  .pipe(
    Schema.decodeTo(
      Schema.StringFromBase64Url,
      SchemaTransformation.transform({ decode: (s: string) => s.slice(3), encode: (s: string) => `v1.${s}` }),
    ),
    Schema.decodeTo(Schema.fromJsonString(WireBaseline)),
  )
  .annotate({ description: "A `since` value that `lak mr inspect` or `lak mr watch` printed." })

const Comment = Schema.Struct({
  author: Schema.String,
  by_you: Schema.Boolean,
  path: Schema.NullOr(Schema.String),
  thread: Schema.NullOr(Schema.Literals(["unresolved", "resolved"])),
  snippet: Schema.String,
  url: Schema.String,
})

const Change = Schema.Union([
  Schema.Struct({ kind: Schema.Literal("pushed"), from: Schema.String, to: Schema.String }),
  Schema.Struct({
    kind: Schema.Literal("pipeline_finished"),
    status: FinalStatus,
    failed_jobs: Schema.Array(Job),
    downstream: Schema.Array(Downstream),
  }),
  Schema.Struct({ kind: Schema.Literal("comments"), comments: Schema.Array(Comment) }),
  Schema.Struct({ kind: Schema.Literal("verdict"), from: Verdict, to: Verdict, reason: Schema.String }),
  Schema.Struct({ kind: Schema.Literal("draft"), draft: Schema.Boolean }),
  Schema.Struct({ kind: Schema.Literal("ended"), state: Schema.Literals(["merged", "closed"]) }),
])
export type Change = typeof Change.Type

export const InspectInput = Schema.Struct({ url: MrRef })
export type InspectInput = typeof InspectInput.Type

export const InspectOutput = Schema.Struct({
  url: Schema.String,
  state: MrState,
  draft: Schema.Boolean,
  head: Schema.String,
  merge: MergeVerdict,
  pipeline: Schema.NullOr(Pipeline),
  approvals: Approvals,
  unresolved_threads: Schema.Array(
    Schema.Struct({
      author: Schema.String,
      by_you: Schema.Boolean,
      path: Schema.NullOr(Schema.String),
      snippet: Schema.String,
      url: Schema.String,
    }),
  ),
  since: NonEmpty,
  hints: Hints,
})
export type InspectOutput = typeof InspectOutput.Type

// Largest unit first: encoding takes the first exact fit.
const UNIT_MS = { d: 86_400_000, h: 3_600_000, m: 60_000, s: 1000, ms: 1 } as const

const DurationArg = Schema.String.check(Schema.isPattern(/^[1-9][0-9]{0,9}(ms|s|m|h|d)$/u)).pipe(
  Schema.decodeTo(
    Schema.Duration,
    SchemaTransformation.transform({
      decode: (s: string) => {
        const [, n, unit] = /^(\d+)(ms|s|m|h|d)$/u.exec(s) as unknown as [string, string, keyof typeof UNIT_MS]
        return Duration.millis(Number(n) * UNIT_MS[unit])
      },
      encode: (d: Duration.Duration) => {
        const total = Duration.toMillis(d)
        const exact = Object.entries(UNIT_MS).find(([, f]) => total % f === 0)
        return exact === undefined ? `${total}ms` : `${total / exact[1]}${exact[0]}`
      },
    }),
  ),
)

const MIN_INTERVAL = Duration.seconds(10)

export const WatchInput = Schema.Struct({
  url: MrRef,
  since: Schema.optionalKey(Cursor),
  timeout: DurationArg.annotate({ description: "How long to wait before timing out. Defaults to 2h." }).pipe(
    Schema.withDecodingDefaultKey(Effect.succeed("2h")),
  ),
  // The minimum keeps a typo from hammering the forge's API.
  interval: DurationArg.check(
    Schema.makeFilter((d: Duration.Duration) => Duration.isGreaterThanOrEqualTo(d, MIN_INTERVAL), {
      message: "Expected an interval of at least 10s",
    }),
  )
    .annotate({ description: "How often to poll; at least 10s. Defaults to 60s." })
    .pipe(Schema.withDecodingDefaultKey(Effect.succeed("60s"))),
})
export type WatchInput = typeof WatchInput.Type

export const WatchOutput = Schema.Union([
  Schema.Struct({
    status: Schema.Literal("woke"),
    url: Schema.String,
    head: Schema.String,
    changes: Schema.Array(Change),
    since: NonEmpty,
    hints: Hints,
  }),
  Schema.Struct({ status: Schema.Literal("timed_out"), url: Schema.String, since: NonEmpty, hints: Hints }),
])
export type WatchOutput = typeof WatchOutput.Type
