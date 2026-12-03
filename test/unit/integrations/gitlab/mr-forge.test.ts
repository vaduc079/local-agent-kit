import { afterEach, describe, expect, vi } from "vitest"
import { it } from "@effect/vitest"
import { NodeServices } from "@effect/platform-node"
import { Effect, Layer, Schema } from "effect"
import { glabClientLayer } from "../../../../src/integrations/gitlab/GlabClient.js"
import { glabForgeLayer } from "../../../../src/integrations/gitlab/mr-forge.js"
import { baselineOf, detectChanges } from "../../../../src/merge-request/domain/changes.js"
import { MrRef, MrSnapshot } from "../../../../src/merge-request/domain/model.js"
import { Forge } from "../../../../src/merge-request/Forge.js"
import { type FakeResponse, installFakeRex } from "../../../support/fake-rex.js"

const forge = Layer.provide(glabForgeLayer, glabClientLayer).pipe(Layer.provide(NodeServices.layer))

const REF = Schema.decodeSync(MrRef)("https://gitlab.com/group/sub/project/-/merge_requests/7")
const HEAD = "a".repeat(40)
const WEB = "https://gitlab.com/group/sub/project"

/** A `glab api -i` reply: status line and headers, a blank line, then the body. */
const http = (status: string, body: unknown, exit = 0): FakeResponse => ({
  stdout: `HTTP/2.0 ${status}\nContent-Type: application/json\n\n${JSON.stringify(body)}`,
  exit,
})
const ok = (body: unknown) => http("200 OK", body)

const job = (name: string, extra: object = {}) => ({
  name,
  status: "SUCCESS",
  kind: "BUILD",
  allowFailure: false,
  webPath: `/group/sub/project/-/jobs/${name}`,
  downstreamPipeline: null,
  ...extra,
})

const pipeline = (id: number, sha: string, extra: object = {}) => ({
  id: `gid://gitlab/Ci::Pipeline/${id}`,
  status: "SUCCESS",
  sha,
  ref: "feature",
  path: `/group/sub/project/-/pipelines/${id}`,
  finishedAt: null,
  jobs: { nodes: [] },
  ...extra,
})

const candidate = (id: number, sha: string, ref = "feature") => ({ id: `gid://gitlab/Ci::Pipeline/${id}`, sha, ref })
const pipelineData = (p: object, project: object = {}) => ({
  data: { project: { mergeRequest: { pipelines: { nodes: [p] } }, ...project } },
})

const note = (id: number, createdAt: string, extra: object = {}) => ({
  id: `gid://gitlab/Note/${id}`,
  system: false,
  body: `note ${id}`,
  createdAt,
  lastEditedAt: createdAt,
  resolvedAt: null,
  url: `${WEB}/-/merge_requests/7#note_${id}`,
  author: { username: "alice" },
  position: null,
  discussion: { resolvable: false, resolved: false },
  ...extra,
})

const notesPage = (
  nodes: ReadonlyArray<object>,
  startCursor: string | null = null,
  hasPreviousPage = startCursor !== null,
) => ({ pageInfo: { hasPreviousPage, startCursor }, nodes })
const olderNotes = (page: object) => ({ data: { project: { mergeRequest: { notes: page } } } })

const thread = (body: string, resolved: boolean) => ({
  resolvable: true,
  resolved,
  notes: { nodes: [{ body, url: `${WEB}#${body}`, author: { username: "bob" }, position: null }] },
})
const discussionsPage = (
  nodes: ReadonlyArray<object>,
  endCursor: string | null = null,
  hasNextPage = endCursor !== null,
) => ({
  pageInfo: { hasNextPage, endCursor },
  nodes,
})

const mrData = (mr: object = {}, top: object = {}) => ({
  data: {
    currentUser: { username: "alice" },
    project: {
      pipelines: { nodes: [{ id: "gid://gitlab/Ci::Pipeline/1" }] },
      mergeRequest: {
        state: "opened",
        draft: false,
        detailedMergeStatus: "NOT_APPROVED",
        conflicts: false,
        diffHeadSha: HEAD,
        approved: false,
        approvalsLeft: 1,
        approvedBy: { nodes: [] },
        headPipeline: pipeline(100, HEAD),
        pipelines: { nodes: [] },
        notes: notesPage([]),
        discussions: { pageInfo: { hasNextPage: false, endCursor: null }, nodes: [] },
        ...mr,
      },
    },
    ...top,
  },
})

const read = (responses: ReadonlyArray<FakeResponse>, notesAfter?: string) =>
  Effect.gen(function* () {
    const fake = installFakeRex(responses, "glab")
    const result = yield* Effect.result((yield* Forge).read(REF, notesAfter))
    return { result, argv: fake.calls().map((c) => c.argv) }
  }).pipe(Effect.provide(forge))

const snapshotOf = (responses: ReadonlyArray<FakeResponse>, notesAfter?: string) =>
  read(responses, notesAfter).pipe(
    Effect.flatMap(({ result, argv }) =>
      result._tag === "Success" ? Effect.succeed({ snapshot: result.success, argv }) : Effect.die(result.failure),
    ),
  )

const errorOf = (responses: ReadonlyArray<FakeResponse>, notesAfter?: string) =>
  read(responses, notesAfter).pipe(
    Effect.flatMap(({ result, argv }) =>
      result._tag === "Failure" ? Effect.succeed({ error: result.failure, argv }) : Effect.die("expected a failure"),
    ),
  )

// Flag order is glab's business; what matters is each option's value and the REST operand after `--`.
const optionValues = (argv: ReadonlyArray<string>, flag: string) =>
  argv.flatMap((arg, i) => (arg === flag ? [argv[i + 1]] : []))
const operands = (argv: ReadonlyArray<string>) => argv.slice(argv.indexOf("--") + 1)
const expectGlabApi = (argv: ReadonlyArray<string>) => {
  expect(argv[0]).toBe("api")
  expect(optionValues(argv, "--hostname")).toEqual(["gitlab.com"])
  expect(argv).toContain("-i")
}

afterEach(() => vi.unstubAllEnvs())

describe("GitLab forge", () => {
  it.effect("maps one GraphQL read to a snapshot", () =>
    Effect.gen(function* () {
      const { snapshot, argv } = yield* snapshotOf([
        ok(
          mrData({
            draft: true,
            approved: true,
            approvalsLeft: null,
            approvedBy: { nodes: [{ username: "bob" }] },
            headPipeline: pipeline(100, HEAD, {
              status: "FAILED",
              finishedAt: "2026-11-01T09:00:00Z",
              jobs: {
                nodes: [
                  job("lint", { status: "FAILED", allowFailure: true }),
                  job("unit", { status: "FAILED" }),
                  job("deploy", { kind: "BRIDGE", status: "MANUAL", webPath: null }),
                  job("e2e", {
                    kind: "BRIDGE",
                    status: "FAILED",
                    webPath: null,
                    downstreamPipeline: { status: "FAILED" },
                  }),
                ],
              },
            }),
            notes: notesPage([
              note(1, "2026-11-01T10:00:00Z", { system: true, body: "added 1 commit" }),
              note(2, "2026-11-01T11:00:00Z", {
                lastEditedAt: "2026-11-01T12:00:00Z",
                resolvedAt: "2026-11-01T12:00:00Z",
                position: { filePath: "src/a.ts" },
                discussion: { resolvable: true, resolved: true },
              }),
              note(3, "2026-11-01T13:00:00Z", {
                author: { username: "bob" },
                discussion: { resolvable: true, resolved: false },
              }),
            ]),
            discussions: {
              pageInfo: { hasNextPage: false, endCursor: null },
              nodes: [
                {
                  resolvable: true,
                  resolved: true,
                  notes: { nodes: [{ body: "done", url: `${WEB}#2`, author: { username: "alice" }, position: null }] },
                },
                {
                  resolvable: true,
                  resolved: false,
                  notes: {
                    nodes: [
                      {
                        body: "please fix",
                        url: `${WEB}#3`,
                        author: { username: "bob" },
                        position: { filePath: "src/b.ts" },
                      },
                    ],
                  },
                },
                {
                  resolvable: false,
                  resolved: false,
                  notes: { nodes: [{ body: "fyi", url: `${WEB}#4`, author: null, position: null }] },
                },
              ],
            },
          }),
        ),
      ])

      expect(Schema.is(MrSnapshot)(snapshot)).toBe(true)
      expect(snapshot).toEqual({
        username: "alice",
        state: "opened",
        draft: true,
        head: HEAD,
        detailed_merge_status: "not_approved",
        conflicts: false,
        pipeline: {
          id: 100,
          status: "failed",
          url: `${WEB}/-/pipelines/100`,
          finished_at: "2026-11-01T09:00:00Z",
          failed_jobs: [
            { name: "unit", url: `${WEB}/-/jobs/unit` },
            { name: "e2e", url: `${WEB}/-/pipelines/100` },
          ],
          downstream: [
            { job: "deploy", status: "manual" },
            { job: "e2e", status: "failed" },
          ],
        },
        project_has_pipelines: true,
        approvals: { approved: true, approvals_left: 0, approved_by: ["bob"] },
        unresolved_threads: [{ author: "bob", path: "src/b.ts", body: "please fix", url: `${WEB}#3` }],
        notes: [
          {
            id: "2",
            author: "alice",
            path: "src/a.ts",
            body: "note 2",
            url: `${WEB}/-/merge_requests/7#note_2`,
            created_at: "2026-11-01T11:00:00Z",
            edited_at: "2026-11-01T12:00:00Z",
            resolved_at: "2026-11-01T12:00:00Z",
            thread: "resolved",
          },
          {
            id: "3",
            author: "bob",
            path: null,
            body: "note 3",
            url: `${WEB}/-/merge_requests/7#note_3`,
            created_at: "2026-11-01T13:00:00Z",
            edited_at: null,
            resolved_at: null,
            thread: "unresolved",
          },
        ],
      })
      expect(argv).toHaveLength(1)
      expectGlabApi(argv[0]!)
      expect(argv[0]).toContain("graphql")
      const query = optionValues(argv[0]!, "-f").find((v) => v?.startsWith("query="))
      expect(query).toMatch(/headPipeline\s*\{[^{}]*\bfinishedAt\b/u)
      expect(optionValues(argv[0]!, "-f")).toEqual(expect.arrayContaining(["project=group/sub/project", "iid=7"]))
    }),
  )

  it.effect(
    "without a head pipeline, picks the merged-results pipeline whose merge commit has the head as a parent",
    () =>
      Effect.gen(function* () {
        const mergeRef = "refs/merge-requests/7/merge"
        const { snapshot, argv } = yield* snapshotOf([
          ok(
            mrData({
              headPipeline: null,
              pipelines: {
                nodes: [
                  candidate(203, "c".repeat(40), mergeRef),
                  candidate(202, "d".repeat(40), mergeRef),
                  candidate(201, HEAD),
                ],
              },
            }),
          ),
          // GitLab pruned the first merge commit.
          http("404 Not Found", { message: "404 Commit Not Found" }, 1),
          ok({ id: "d".repeat(40), parent_ids: ["e".repeat(40), HEAD] }),
          ok(pipelineData(pipeline(202, "d".repeat(40), { ref: mergeRef, status: "RUNNING" }))),
        ])
        expect(snapshot.pipeline).toMatchObject({ id: 202, status: "running" })
        expect(argv).toHaveLength(4)
        for (const call of argv.slice(1, 3)) expectGlabApi(call)
        expect(argv.slice(1, 3).map(operands)).toEqual([
          [`projects/group%2Fsub%2Fproject/repository/commits/${"c".repeat(40)}`],
          [`projects/group%2Fsub%2Fproject/repository/commits/${"d".repeat(40)}`],
        ])
        expect(optionValues(argv[3]!, "-f")).toEqual(
          expect.arrayContaining(["iid=7", "id=gid://gitlab/Ci::Pipeline/202"]),
        )
      }),
  )

  const parents = (...ids: ReadonlyArray<string>) => ok({ parent_ids: ids })
  const OTHER = "e".repeat(40)
  const MERGE = "c".repeat(40)
  it.effect.each([
    {
      name: "a merge-train pipeline whose merge commit has the head as a parent",
      candidates: [candidate(301, MERGE, "refs/merge-requests/7/train")],
      replies: [parents(OTHER, HEAD), ok(pipelineData(pipeline(301, MERGE)))],
      expected: 301,
      calls: 3,
    },
    {
      name: "no merge-ref pipeline whose merge commit omits the head",
      candidates: [candidate(302, MERGE, "refs/merge-requests/7/merge")],
      replies: [parents(OTHER, "f".repeat(40))],
      expected: null,
      calls: 2,
    },
    {
      name: "no merge-ref pipeline of another merge request",
      candidates: [candidate(303, MERGE, "refs/merge-requests/8/merge")],
      replies: [parents(OTHER, HEAD)],
      expected: null,
      calls: 1,
    },
    { name: "no pipeline from an empty list", candidates: [], replies: [], expected: null, calls: 1 },
    {
      name: "a later pipeline on the head commit itself, past a stale branch pipeline",
      candidates: [candidate(305, "f".repeat(40)), candidate(304, HEAD)],
      replies: [ok(pipelineData(pipeline(304, HEAD)))],
      expected: 304,
      calls: 2,
    },
  ])("without a head pipeline, selects $name", ({ candidates, replies, expected, calls }) =>
    Effect.gen(function* () {
      const { snapshot, argv } = yield* snapshotOf([
        ok(mrData({ headPipeline: null, pipelines: { nodes: candidates } })),
        ...replies,
      ])
      expect(snapshot.pipeline?.id ?? null).toBe(expected)
      expect(argv).toHaveLength(calls)
    }),
  )

  it.effect.each([
    { name: "the pipeline at rank 100", rank: 100, expected: 5100, calls: 2 },
    { name: "no pipeline at rank 101", rank: 101, expected: null, calls: 1 },
  ])("without a head pipeline, the first 100 candidates give $name", ({ rank, expected, calls }) =>
    Effect.gen(function* () {
      const nodes = Array.from({ length: 101 }, (_, i) =>
        candidate(5000 + i + 1, i + 1 === rank ? HEAD : "f".repeat(40)),
      )
      const { snapshot, argv } = yield* snapshotOf([
        {
          ...ok(mrData({ headPipeline: null, pipelines: { nodes: "$WINDOW" } })),
          window: { match: String.raw`pipelines\s*\(\s*first\s*:\s*(\d+)\s*\)\s*\{\s*nodes\s*\{[^}]*\bsha\b`, nodes },
        },
        ok(pipelineData(pipeline(5000 + rank, HEAD))),
      ])
      expect(snapshot.pipeline?.id ?? null).toBe(expected)
      expect(argv).toHaveLength(calls)
    }),
  )

  it.effect("a fallback pipeline from the source fork is read by its global ID through the merge request", () =>
    Effect.gen(function* () {
      const forkPipeline = pipeline(602, HEAD, {
        status: "FAILED",
        path: "/fork/project/-/pipelines/602",
        jobs: { nodes: [job("unit", { status: "FAILED", webPath: "/fork/project/-/jobs/9" })] },
      })
      const { snapshot, argv } = yield* snapshotOf([
        ok(mrData({ headPipeline: null, pipelines: { nodes: [{ ...candidate(602, HEAD), iid: "33" }] } })),
        // The target project's pipeline 33 is another pipeline: a lookup by IID there would read it.
        ok(pipelineData(forkPipeline, { pipeline: pipeline(999, "f".repeat(40)) })),
      ])
      expect(optionValues(argv[1]!, "-f")).toEqual(
        expect.arrayContaining(["project=group/sub/project", "iid=7", "id=gid://gitlab/Ci::Pipeline/602"]),
      )
      const query = optionValues(argv[1]!, "-f").find((v) => v?.startsWith("query="))
      expect(query).toMatch(/pipelines\s*\([^)]*\bids\s*:\s*\[\s*\$\s*id\s*\][^)]*\)/u)
      expect(query).toMatch(/\$\s*id\s*:\s*ID\s*!/u)
      expect(snapshot.pipeline).toEqual({
        id: 602,
        status: "failed",
        url: "https://gitlab.com/fork/project/-/pipelines/602",
        finished_at: null,
        failed_jobs: [{ name: "unit", url: "https://gitlab.com/fork/project/-/jobs/9" }],
        downstream: [],
      })
    }),
  )

  it.effect("a fallback pipeline that GitLab no longer returns is FORGE_ERROR", () =>
    Effect.gen(function* () {
      const { error } = yield* errorOf([
        ok(mrData({ headPipeline: null, pipelines: { nodes: [candidate(602, HEAD)] } })),
        ok({ data: { project: { mergeRequest: { pipelines: { nodes: [] } } } } }),
      ])
      expect(error.code).toBe("FORGE_ERROR")
    }),
  )

  it.effect("a merged merge request whose source fork is gone has a null pipeline list", () =>
    Effect.gen(function* () {
      const { snapshot } = yield* snapshotOf([ok(mrData({ state: "merged", headPipeline: null, pipelines: null }))])
      expect(snapshot.state).toBe("merged")
      expect(snapshot.pipeline).toBeNull()
    }),
  )

  it.effect("a merge request with no head commit is FORGE_ERROR naming it", () =>
    Effect.gen(function* () {
      const { error, argv } = yield* errorOf([
        ok(mrData({ diffHeadSha: null, discussions: discussionsPage([], "next") })),
      ])
      expect(error.code).toBe("FORGE_ERROR")
      expect(error.message).toContain("no head commit for group/sub/project!7")
      expect(argv).toHaveLength(1)
    }),
  )

  it.effect("has no pipeline when none tests the head, and reports whether the project runs CI", () =>
    Effect.gen(function* () {
      const body = mrData({ headPipeline: pipeline(100, "f".repeat(40)) })
      body.data.project.pipelines.nodes = []
      const { snapshot } = yield* snapshotOf([ok(body)])
      expect(snapshot.pipeline).toBeNull()
      expect(snapshot.project_has_pipelines).toBe(false)
    }),
  )

  it.effect("with notesAfter, pages notes back through the first page holding a note created before it", () =>
    Effect.gen(function* () {
      const { snapshot, argv } = yield* snapshotOf(
        [
          ok(mrData({ notes: notesPage([note(5, "2026-11-03T00:00:00Z")], "cursor-2") })),
          ok({
            data: { project: { mergeRequest: { notes: notesPage([note(4, "2026-11-02T00:00:00Z")], "cursor-1") } } },
          }),
          ok({
            data: { project: { mergeRequest: { notes: notesPage([note(3, "2026-11-01T00:00:00Z")], "cursor-0") } } },
          }),
        ],
        "2026-11-01T12:00:00Z",
      )
      expect(snapshot.notes.map((n) => n.id)).toEqual(["3", "4", "5"])
      expect(argv).toHaveLength(3)
      expect(argv[1]).toContain("before=cursor-2")
      expect(argv[2]).toContain("before=cursor-1")
    }),
  )

  it.effect.each([
    { name: "at the same time as the cutoff", newestPageStart: "2026-11-02T00:00:00Z" },
    { name: "after the cutoff, written with more precision", newestPageStart: "2026-11-02T00:00:00.5Z" },
  ])("with notesAfter, reads the previous page when the newest page starts $name", ({ newestPageStart }) =>
    Effect.gen(function* () {
      const { snapshot, argv } = yield* snapshotOf(
        [
          ok(mrData({ notes: notesPage([note(6, newestPageStart), note(7, "2026-11-03T00:00:00Z")], "cursor-1") })),
          ok(olderNotes(notesPage([note(4, "2026-11-01T00:00:00Z"), note(5, "2026-11-02T00:00:00Z")], "cursor-0"))),
        ],
        "2026-11-02T00:00:00Z",
      )
      expect(argv).toHaveLength(2)
      expect(snapshot.notes.map((n) => n.id)).toEqual(["4", "5", "6", "7"])
    }),
  )

  it.effect("an edit to an older note on the last page read is news; resolving its thread alone is not", () =>
    Effect.gen(function* () {
      const cutoff = "2026-11-02T00:00:00Z"
      const { snapshot } = yield* snapshotOf(
        [
          ok(mrData({ notes: notesPage([note(5, "2026-11-03T00:00:00Z")], "cursor-1") })),
          ok(
            olderNotes(
              notesPage([
                note(3, "2026-11-01T00:00:00Z", {
                  lastEditedAt: "2026-11-02T06:00:00Z",
                  resolvedAt: "2026-11-02T06:00:00Z",
                  discussion: { resolvable: true, resolved: true },
                }),
                note(4, "2026-11-01T01:00:00Z", { lastEditedAt: "2026-11-02T07:00:00Z" }),
              ]),
            ),
          ),
        ],
        cutoff,
      )
      const { changes } = detectChanges({ ...baselineOf(snapshot), notes_through: { at: cutoff, ids: [] } }, snapshot)
      const comments = changes.flatMap((c) => (c.kind === "comments" ? c.comments : []))
      expect(comments.map((c) => c.snippet)).toEqual(["note 4", "note 5"])
    }),
  )

  it.effect("reads every discussions page", () =>
    Effect.gen(function* () {
      const { snapshot, argv } = yield* snapshotOf([
        ok(mrData({ discussions: discussionsPage([thread("first", true)], "after-1") })),
        ok({ data: { project: { mergeRequest: { discussions: discussionsPage([thread("second", false)]) } } } }),
      ])
      expect(snapshot.unresolved_threads.map((t) => t.body)).toEqual(["second"])
      expect(optionValues(argv[1]!, "-f")).toContain("after=after-1")
    }),
  )

  it.effect("without notesAfter, reads only the newest notes page", () =>
    Effect.gen(function* () {
      const { snapshot, argv } = yield* snapshotOf([
        ok(mrData({ notes: notesPage([note(5, "2026-11-03T00:00:00Z")], "cursor-2") })),
      ])
      expect(snapshot.notes.map((n) => n.id)).toEqual(["5"])
      expect(argv).toHaveLength(1)
    }),
  )
})

describe("GitLab forge errors", () => {
  it.effect("glab missing is FORGE_UNAVAILABLE", () =>
    Effect.gen(function* () {
      const error = yield* Effect.gen(function* () {
        vi.stubEnv("PATH", "/nonexistent")
        return yield* Effect.flip((yield* Forge).read(REF))
      }).pipe(Effect.provide(forge))
      expect(error.code).toBe("FORGE_UNAVAILABLE")
    }),
  )

  it.effect.each([
    {
      name: "a rejected token (HTTP 401)",
      reply: http("401 Unauthorized", { errors: [{ message: "Invalid token" }] }, 1),
    },
    {
      name: "an anonymous request throttled (HTTP 429)",
      reply: {
        stdout:
          "HTTP/2.0 429 Too Many Requests\nRatelimit-Name: unauthenticated_traffic_per_ip\n\n" +
          JSON.stringify({ message: "Retry later" }),
        exit: 1,
        stderr: "glab: HTTP 429\nglab: rate limited by unauthenticated_traffic_per_ip, retry after 48m52s",
      },
    },
    { name: "an anonymous read with no current user", reply: ok(mrData({}, { currentUser: null })) },
  ])("$name is FORGE_UNAVAILABLE with a login hint", ({ reply }) =>
    Effect.gen(function* () {
      const { error } = yield* errorOf([reply])
      expect(error.code).toBe("FORGE_UNAVAILABLE")
      expect(error.message).toContain("glab auth login --hostname gitlab.com")
      expect(error.message).toMatch(/fix or unset/iu)
      for (const name of ["GITLAB_TOKEN", "GITLAB_ACCESS_TOKEN", "OAUTH_TOKEN"]) {
        expect(error.message).toContain(name)
      }
    }),
  )

  it.effect("a logged-in request throttled (HTTP 429) is FORGE_ERROR", () =>
    Effect.gen(function* () {
      const { error } = yield* errorOf([
        {
          stdout:
            "HTTP/2.0 429 Too Many Requests\nRatelimit-Name: throttle_authenticated_api\n\n" +
            "Unauthenticated traffic has a separate limit. Retry later.",
          stderr: "glab: HTTP 429",
          exit: 1,
        },
      ])
      expect(error.code).toBe("FORGE_ERROR")
    }),
  )

  it.effect.each([
    {
      name: "a null merge request",
      reply: ok({
        data: { currentUser: { username: "alice" }, project: { pipelines: { nodes: [] }, mergeRequest: null } },
      }),
    },
    { name: "a null project", reply: ok({ data: { currentUser: { username: "alice" }, project: null } }) },
    { name: "an HTTP 404", reply: http("404 Not Found", { message: "404 Project Not Found" }, 1) },
  ])("$name is NOT_FOUND", ({ reply }) =>
    Effect.gen(function* () {
      const { error } = yield* errorOf([reply])
      expect(error.code).toBe("NOT_FOUND")
    }),
  )

  it.effect("a commit read failing other than 404 is FORGE_ERROR", () =>
    Effect.gen(function* () {
      const { error } = yield* errorOf([
        ok(
          mrData({
            headPipeline: null,
            pipelines: { nodes: [candidate(401, "c".repeat(40), "refs/merge-requests/7/merge")] },
          }),
        ),
        http("403 Forbidden", { message: "403 Forbidden" }, 1),
      ])
      expect(error.code).toBe("FORGE_ERROR")
    }),
  )

  const newerNotes = notesPage([note(9, "2026-11-05T00:00:00Z")], "cursor")
  it.effect.each([
    {
      name: "notes newer than the cutoff run past the page cap",
      replies: [ok(mrData({ notes: newerNotes })), ok(olderNotes(newerNotes))],
      calls: 10,
    },
    {
      name: "a notes page has more results but no cursor",
      replies: [ok(mrData({ notes: notesPage([note(9, "2026-11-05T00:00:00Z")], null, true) }))],
      calls: 1,
    },
    {
      name: "discussions run past the page cap",
      replies: [
        ok(mrData({ discussions: discussionsPage([], "next") })),
        ok({ data: { project: { mergeRequest: { discussions: discussionsPage([], "next") } } } }),
      ],
      calls: 10,
    },
    {
      name: "a discussions page has more results but no cursor",
      replies: [ok(mrData({ discussions: discussionsPage([], null, true) }))],
      calls: 1,
    },
  ])("FORGE_ERROR when $name", ({ replies, calls }) =>
    Effect.gen(function* () {
      const { error, argv } = yield* errorOf(replies, "2026-11-01T00:00:00Z")
      expect(error.code).toBe("FORGE_ERROR")
      expect(argv).toHaveLength(calls)
    }),
  )

  it.effect("a GraphQL error is FORGE_ERROR with GitLab's message, and so is a server error", () =>
    Effect.gen(function* () {
      // A field error nulls the field and adds an `errors` entry; glab then exits 1 and prints the message.
      const message = "Merge status is unavailable"
      const { error: graphqlError } = yield* errorOf([
        {
          ...http("200 OK", { ...mrData({ detailedMergeStatus: null }), errors: [{ message }] }, 1),
          stderr: `glab: ${message}\n`,
        },
      ])
      const { error: serverError } = yield* errorOf([http("502 Bad Gateway", { message: "bad gateway" }, 1)])
      expect([graphqlError.code, serverError.code]).toEqual(["FORGE_ERROR", "FORGE_ERROR"])
      expect(graphqlError.message).toContain(message)
    }),
  )
})
