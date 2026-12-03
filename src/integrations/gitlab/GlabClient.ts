import { Context, Data, Effect, Layer, Result, Schema, Stream } from "effect"
import { parseTimestamp, Timestamp } from "../../shared/time.js"
import { ChildProcess } from "effect/process"
import { ChildProcessSpawner } from "effect/process/ChildProcessSpawner"

export class GlabError extends Data.TaggedError("GlabError")<{
  readonly kind: "not_found" | "unavailable" | "failed"
  readonly message: string
}> {}

const Job = Schema.Struct({
  name: Schema.String,
  status: Schema.NullOr(Schema.String),
  kind: Schema.String,
  allowFailure: Schema.Boolean,
  webPath: Schema.NullOr(Schema.String),
  downstreamPipeline: Schema.NullOr(Schema.Struct({ status: Schema.String })),
})

const Pipeline = Schema.Struct({
  id: Schema.String,
  status: Schema.String,
  sha: Schema.String,
  ref: Schema.NullOr(Schema.String),
  path: Schema.String,
  finishedAt: Schema.NullOr(Timestamp),
  jobs: Schema.Struct({ nodes: Schema.Array(Job) }),
})
export type GlabPipeline = typeof Pipeline.Type

const Candidate = Schema.Struct({ id: Schema.String, sha: Schema.String, ref: Schema.NullOr(Schema.String) })
export type GlabCandidate = typeof Candidate.Type

const Author = Schema.NullOr(Schema.Struct({ username: Schema.String }))
const Position = Schema.NullOr(Schema.Struct({ filePath: Schema.String }))

const Note = Schema.Struct({
  id: Schema.String,
  system: Schema.Boolean,
  body: Schema.String,
  createdAt: Timestamp,
  lastEditedAt: Schema.NullOr(Timestamp),
  resolvedAt: Schema.NullOr(Timestamp),
  url: Schema.String,
  author: Author,
  position: Position,
  discussion: Schema.NullOr(Schema.Struct({ resolvable: Schema.Boolean, resolved: Schema.Boolean })),
})

const Discussion = Schema.Struct({
  resolvable: Schema.Boolean,
  resolved: Schema.Boolean,
  notes: Schema.Struct({
    nodes: Schema.Array(Schema.Struct({ body: Schema.String, url: Schema.String, author: Author, position: Position })),
  }),
})

const NotesPage = Schema.Struct({
  pageInfo: Schema.Struct({ hasPreviousPage: Schema.Boolean, startCursor: Schema.NullOr(Schema.String) }),
  nodes: Schema.Array(Note),
})

const DiscussionsPage = Schema.Struct({
  pageInfo: Schema.Struct({ hasNextPage: Schema.Boolean, endCursor: Schema.NullOr(Schema.String) }),
  nodes: Schema.Array(Discussion),
})

const MergeRequest = Schema.Struct({
  state: Schema.Literals(["opened", "closed", "merged", "locked"]),
  draft: Schema.Boolean,
  detailedMergeStatus: Schema.String,
  conflicts: Schema.Boolean,
  diffHeadSha: Schema.NullOr(Schema.String),
  approved: Schema.Boolean,
  approvalsLeft: Schema.NullOr(Schema.Int),
  approvedBy: Schema.Struct({ nodes: Schema.Array(Schema.Struct({ username: Schema.String })) }),
  headPipeline: Schema.NullOr(Pipeline),
  // Null when the source project (a fork) is gone.
  pipelines: Schema.NullOr(Schema.Struct({ nodes: Schema.Array(Candidate) })),
  notes: NotesPage,
  discussions: DiscussionsPage,
})

const MrResponse = Schema.Struct({
  currentUser: Schema.NullOr(Schema.Struct({ username: Schema.String })),
  project: Schema.NullOr(
    Schema.Struct({
      pipelines: Schema.Struct({ nodes: Schema.Array(Schema.Struct({ id: Schema.String })) }),
      mergeRequest: Schema.NullOr(MergeRequest),
    }),
  ),
})

const pageResponse = <S extends Schema.Top>(page: S) =>
  Schema.Struct({
    project: Schema.NullOr(Schema.Struct({ mergeRequest: Schema.NullOr(page) })),
  })
const NotesResponse = pageResponse(Schema.Struct({ notes: NotesPage }))
const PipelineResponse = pageResponse(
  Schema.Struct({ pipelines: Schema.NullOr(Schema.Struct({ nodes: Schema.Array(Pipeline) })) }),
)
const DiscussionsResponse = pageResponse(Schema.Struct({ discussions: DiscussionsPage }))

const Commit = Schema.Struct({ parent_ids: Schema.Array(Schema.String) })

const PIPELINE = `id status sha ref path finishedAt
  jobs(retried: false) { nodes { name status kind allowFailure webPath downstreamPipeline { status } } }`
const NOTE = `id system body createdAt lastEditedAt resolvedAt url author { username } position { filePath }
  discussion { resolvable resolved }`
const NOTES = `pageInfo { hasPreviousPage startCursor } nodes { ${NOTE} }`
const DISCUSSIONS = `pageInfo { hasNextPage endCursor }
  nodes { resolvable resolved notes(first: 1) { nodes { body url author { username } position { filePath } } } }`

// GitLab lists the merge request's pipelines from merge request events first, then the rest, each group by ID
// descending; the first candidate that tests the head wins. 100 candidates match the REST fallback's window; without
// jobs they keep the query complexity at 115 of 250.
const MR_QUERY = `query($project: ID!, $iid: String!) {
  currentUser { username }
  project(fullPath: $project) {
    pipelines(first: 1) { nodes { id } }
    mergeRequest(iid: $iid) {
      state draft detailedMergeStatus conflicts diffHeadSha approved approvalsLeft
      approvedBy { nodes { username } }
      headPipeline { ${PIPELINE} }
      pipelines(first: 100) { nodes { id sha ref } }
      notes(last: 100) { ${NOTES} }
      discussions(first: 100) { ${DISCUSSIONS} }
    }
  }
}`

const NOTES_QUERY = `query($project: ID!, $iid: String!, $before: String!) {
  project(fullPath: $project) { mergeRequest(iid: $iid) { notes(last: 100, before: $before) { ${NOTES} } } }
}`

// Through the merge request's own pipelines, by global ID: a fork's pipeline is not in the target project.
const PIPELINE_QUERY = `query($project: ID!, $iid: String!, $id: ID!) {
  project(fullPath: $project) { mergeRequest(iid: $iid) { pipelines(ids: [$id], first: 1) { nodes { ${PIPELINE} } } } }
}`

const DISCUSSIONS_QUERY = `query($project: ID!, $iid: String!, $after: String!) {
  project(fullPath: $project) { mergeRequest(iid: $iid) { discussions(first: 100, after: $after) { ${DISCUSSIONS} } } }
}`

// Each extra page is one more `glab` call (about 2 s); the caps bound a read of a very long merge request, which
// then fails rather than return a partial read.
const MAX_NOTE_PAGES = 10
const MAX_DISCUSSION_PAGES = 10

type MergeRequestData = typeof MergeRequest.Type

interface MergeRequestRead {
  readonly username: string
  readonly projectHasPipelines: boolean
  /** `notes` oldest first. */
  readonly mergeRequest: Omit<MergeRequestData, "diffHeadSha" | "pipelines" | "notes" | "discussions"> & {
    readonly diffHeadSha: string
    readonly pipelines: ReadonlyArray<GlabCandidate>
    readonly notes: ReadonlyArray<typeof Note.Type>
    readonly discussions: ReadonlyArray<typeof Discussion.Type>
  }
}

export interface GlabClientShape {
  /**
   * One merge request on gitlab.com, with all its discussions. Without `notesAfter`, only the newest 100 notes;
   * with it, older note pages too, through the first page holding a note created before that time. Fails when
   * the notes or discussions run past the page caps.
   */
  readonly mergeRequest: (
    project: string,
    iid: number,
    notesAfter?: string,
  ) => Effect.Effect<MergeRequestRead, GlabError>
  /** One of the merge request's pipelines, by global ID. */
  readonly pipeline: (project: string, iid: number, id: string) => Effect.Effect<GlabPipeline, GlabError>
  /** A commit's parent SHAs, through the REST API: GraphQL gives only the first parent. */
  readonly commitParents: (project: string, sha: string) => Effect.Effect<ReadonlyArray<string>, GlabError>
}

export class GlabClient extends Context.Service<GlabClient, GlabClientShape>()("lak/integrations/gitlab/GlabClient") {}

const failed = (message: string): GlabError => new GlabError({ kind: "failed", message })
// glab prefers a token from the environment over the stored login, so an invalid one must be fixed or unset too.
const NOT_LOGGED_IN =
  "glab is not logged in to gitlab.com. Run `glab auth login --hostname gitlab.com`, " +
  "or fix or unset GITLAB_TOKEN, GITLAB_ACCESS_TOKEN or OAUTH_TOKEN if one is set."
const ANONYMOUS_THROTTLE = "unauthenticated_traffic_per_ip"
const RATE_LIMIT_NAME = /^ratelimit-name:\s*(\S+)\s*$/imu
const notFound = (project: string, iid: number): GlabError =>
  new GlabError({ kind: "not_found", message: `No merge request ${project}!${iid}, or this login cannot see it.` })

// `-i` puts the HTTP status line and headers before the body, so errors map on the status, not glab's wording.
const HTTP_STATUS = /^HTTP\/[\d.]+ (\d{3})/u

const text = <E>(bytes: Stream.Stream<Uint8Array, E>) => Stream.mkString(Stream.decodeText(bytes))

const decode =
  <S extends Schema.Constraint>(what: string, schema: S) =>
  (body: string): Effect.Effect<S["Type"], GlabError, S["DecodingServices"]> =>
    Schema.decodeEffect(Schema.fromJsonString(schema))(body).pipe(
      Effect.mapError((e) => failed(`undecodable ${what} response: ${e.message}`)),
    )

export const glabClientLayer: Layer.Layer<GlabClient, never, ChildProcessSpawner> = Layer.effect(
  GlabClient,
  Effect.gen(function* () {
    const spawner = yield* ChildProcessSpawner

    const api = (args: ReadonlyArray<string>): Effect.Effect<string, GlabError> =>
      Effect.scoped(
        Effect.gen(function* () {
          const handle = yield* spawner.spawn(
            ChildProcess.make("glab", ["api", "--hostname", "gitlab.com", "-i", ...args], { stdin: "ignore" }),
          )
          const [stdout, stderr, exit] = yield* Effect.all(
            [text(handle.stdout), text(handle.stderr), Effect.result(handle.exitCode)],
            { concurrency: "unbounded" },
          )
          const status = Number(HTTP_STATUS.exec(stdout)?.[1] ?? 0)
          const body = stdout
            .split(/\r?\n\r?\n/u)
            .slice(1)
            .join("\n\n")
          const ok = Result.isSuccess(exit) && exit.success === 0 && status >= 200 && status < 300
          if (ok) return body
          const detail = `glab api failed (HTTP ${status || "none"}): ${stderr.trim() || body}`
          // gitlab.com rate-limits anonymous traffic per IP, so without a login a shared IP may get 429, not 401.
          const header = stdout.split(/\r?\n\r?\n/u)[0] ?? ""
          const anonymousThrottle = status === 429 && RATE_LIMIT_NAME.exec(header)?.[1] === ANONYMOUS_THROTTLE
          if (status === 401 || anonymousThrottle) {
            return yield* new GlabError({ kind: "unavailable", message: `${NOT_LOGGED_IN} ${detail}` })
          }
          if (status === 404) return yield* new GlabError({ kind: "not_found", message: detail })
          return yield* failed(detail)
        }),
      ).pipe(
        Effect.catchTag("PlatformError", (e) =>
          Effect.fail(
            e.reason._tag === "NotFound"
              ? new GlabError({ kind: "unavailable", message: "glab is not installed or not on PATH." })
              : failed(e.message),
          ),
        ),
      )

    const graphql = <A, I>(
      what: string,
      schema: Schema.Codec<A, I>,
      query: string,
      variables: Readonly<Record<string, string>>,
    ): Effect.Effect<A, GlabError> =>
      api([
        "graphql",
        "-f",
        `query=${query}`,
        ...Object.entries(variables).flatMap(([k, v]) => ["-f", `${k}=${v}`]),
      ]).pipe(
        Effect.flatMap(decode(what, Schema.Struct({ data: schema }))),
        Effect.map(({ data }) => data),
      )

    return GlabClient.of({
      mergeRequest: (project, iid, notesAfter) =>
        Effect.gen(function* () {
          const vars = { project, iid: String(iid) }
          const data = yield* graphql("merge request", MrResponse, MR_QUERY, vars)
          // An anonymous request still succeeds, with no current user: glab has no login for gitlab.com.
          if (data.currentUser === null) {
            return yield* new GlabError({ kind: "unavailable", message: NOT_LOGGED_IN })
          }
          const mr = data.project?.mergeRequest
          if (mr === null || mr === undefined) return yield* notFound(project, iid)
          const head = mr.diffHeadSha
          if (head === null) {
            return yield* failed(
              `GitLab has no head commit for ${project}!${iid}; its source branch or source project may be gone.`,
            )
          }

          const notePages = [mr.notes.nodes]
          if (notesAfter !== undefined) {
            // Forge callers pass a validated cursor time.
            const cutoff = Result.getOrThrow(parseTimestamp(notesAfter))
            let notes = mr.notes
            // Same-time notes may straddle pages, so only a note created strictly before the cutoff ends the scan.
            while (!notes.nodes.some((n) => Result.getOrThrow(parseTimestamp(n.createdAt)) < cutoff)) {
              if (!notes.pageInfo.hasPreviousPage) break
              if (notes.pageInfo.startCursor === null)
                return yield* failed("A notes page has more results but no cursor.")
              if (notePages.length === MAX_NOTE_PAGES) {
                return yield* failed(`More than ${MAX_NOTE_PAGES * 100} notes since ${notesAfter}.`)
              }
              const older = yield* graphql("notes page", NotesResponse, NOTES_QUERY, {
                ...vars,
                before: notes.pageInfo.startCursor,
              })
              const olderMr = older.project?.mergeRequest
              if (olderMr === null || olderMr === undefined) return yield* notFound(project, iid)
              notes = olderMr.notes
              notePages.push(notes.nodes)
            }
          }

          let discussions = mr.discussions
          const discussionPages = [discussions.nodes]
          while (discussions.pageInfo.hasNextPage) {
            if (discussions.pageInfo.endCursor === null) {
              return yield* failed("A discussions page has more results but no cursor.")
            }
            if (discussionPages.length === MAX_DISCUSSION_PAGES) {
              return yield* failed(`More than ${MAX_DISCUSSION_PAGES * 100} discussions.`)
            }
            const newer = yield* graphql("discussions page", DiscussionsResponse, DISCUSSIONS_QUERY, {
              ...vars,
              after: discussions.pageInfo.endCursor,
            })
            const newerMr = newer.project?.mergeRequest
            if (newerMr === null || newerMr === undefined) return yield* notFound(project, iid)
            discussions = newerMr.discussions
            discussionPages.push(discussions.nodes)
          }

          return {
            username: data.currentUser.username,
            projectHasPipelines: (data.project?.pipelines.nodes.length ?? 0) > 0,
            mergeRequest: {
              ...mr,
              diffHeadSha: head,
              pipelines: mr.pipelines?.nodes ?? [],
              notes: notePages.toReversed().flat(),
              discussions: discussionPages.flat(),
            },
          }
        }),

      pipeline: (project, iid, id) =>
        Effect.gen(function* () {
          const data = yield* graphql("pipeline", PipelineResponse, PIPELINE_QUERY, { project, iid: String(iid), id })
          const found = data.project?.mergeRequest?.pipelines?.nodes[0]
          if (found === undefined) return yield* failed(`Pipeline ${id} of ${project}!${iid} is gone.`)
          return found
        }),

      commitParents: (project, sha) =>
        api(["--", `projects/${encodeURIComponent(project)}/repository/commits/${encodeURIComponent(sha)}`]).pipe(
          Effect.flatMap(decode("commit", Commit)),
          Effect.map((c) => c.parent_ids),
        ),
    })
  }),
)
