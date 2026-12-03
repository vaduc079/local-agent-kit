import { NodeServices } from "@effect/platform-node"
import { describe, expect, it } from "@effect/vitest"
import { Console, type Duration, Effect, Exit, Layer, Result, Schema, Sink, Stdio } from "effect"
import { TestClock } from "effect/testing"
import { agentError } from "../../../src/agent/domain/errors.js"
import { rootCommand } from "../../../src/app/root-command.js"
import { MrError } from "../../../src/merge-request/domain/errors.js"
import { Cursor, type MrSnapshot, WatchInput } from "../../../src/merge-request/domain/model.js"
import { Forge } from "../../../src/merge-request/Forge.js"
import { mergeRequestsLayer } from "../../../src/merge-request/MergeRequests.js"
import { runCli } from "../../../src/shared/cli.js"
import { makeFakeForge } from "../../support/fake-forge.js"

type FakeForge = ReturnType<typeof makeFakeForge>

const URL = "https://gitlab.com/group/sub/project/-/merge_requests/42"

const SNAPSHOT: MrSnapshot = {
  username: "me",
  state: "opened",
  draft: false,
  head: "a1b2c3d4e5f6",
  detailed_merge_status: "not_approved",
  conflicts: false,
  pipeline: {
    id: 4242,
    status: "failed",
    url: "https://gitlab.com/group/sub/project/-/pipelines/4242",
    finished_at: "2026-12-03T03:00:00Z",
    failed_jobs: [{ name: "test:e2e", url: "https://gitlab.com/group/sub/project/-/jobs/1" }],
    downstream: [{ job: "deploy", status: "manual" }],
  },
  project_has_pipelines: true,
  approvals: { approved: false, approvals_left: 1, approved_by: [] },
  unresolved_threads: [
    { author: "someone", path: "src/a.ts", body: "Why not reuse the helper?", url: `${URL}#note_123` },
    { author: "me", path: null, body: "x".repeat(500), url: `${URL}#note_124` },
  ],
  notes: [
    {
      id: "125",
      author: "someone",
      path: "src/a.ts",
      body: "Why not reuse the helper?",
      url: `${URL}#note_125`,
      created_at: "2026-12-03T04:00:00Z",
      edited_at: null,
      resolved_at: null,
      thread: "unresolved",
    },
  ],
}

const b64 = (value: unknown) => Buffer.from(JSON.stringify(value)).toString("base64url")

const NO_RUNTIME = Result.fail(agentError({ code: "RUNTIME_NOT_DETECTED" }, "no runtime"))

const lak = (args: ReadonlyArray<string>, fake: FakeForge = makeFakeForge([SNAPSHOT])) =>
  Effect.gen(function* () {
    const out = { stdout: "", stderr: "" }
    const sink = (key: keyof typeof out) => () =>
      Sink.forEach((chunk: string | Uint8Array) => Effect.sync(() => (out[key] += String(chunk))))
    const exit = yield* runCli(rootCommand(NO_RUNTIME, {}, fake.layer), args).pipe(
      Effect.provide(
        Layer.merge(NodeServices.layer, Stdio.layerTest({ stdout: sink("stdout"), stderr: sink("stderr") })),
      ),
      // Help writes through Console, not Stdio.
      Effect.provideService(Console.Console, {
        ...console,
        log: (...a: ReadonlyArray<unknown>) => (out.stdout += `${a.join(" ")}\n`),
        error: (...a: ReadonlyArray<unknown>) => (out.stderr += `${a.join(" ")}\n`),
      }),
    )
    return { exit, ...out, calls: fake.calls }
  })

const blockedForge = () => {
  const state = { interrupted: false }
  const forge = Layer.succeed(Forge, {
    read: () => Effect.never.pipe(Effect.onInterrupt(() => Effect.sync(() => (state.interrupted = true)))),
  })
  return { fake: { layer: Layer.provide(mergeRequestsLayer, forge), calls: [] }, state }
}

describe("lak mr", () => {
  it.effect("inspect reads the merge request and prints the snapshot with a watch hint", () =>
    Effect.gen(function* () {
      const { exit, stdout, stderr, calls } = yield* lak(["mr", "inspect", URL])
      expect({ exit, stderr }).toEqual({ exit: 0, stderr: "" })
      expect(calls).toEqual([{ ref: { url: URL, project: "group/sub/project", iid: 42 }, notesAfter: undefined }])
      const out = JSON.parse(stdout)
      expect(out).toEqual({
        url: URL,
        state: "opened",
        draft: false,
        head: "a1b2c3d4e5f6",
        merge: { verdict: "PIPELINE_FAILED", reason: "pipeline 4242 failed" },
        pipeline: SNAPSHOT.pipeline,
        approvals: SNAPSHOT.approvals,
        unresolved_threads: [
          {
            author: "someone",
            by_you: false,
            path: "src/a.ts",
            snippet: "Why not reuse the helper?",
            url: `${URL}#note_123`,
          },
          { author: "me", by_you: true, path: null, snippet: expect.any(String), url: `${URL}#note_124` },
        ],
        since: expect.any(String),
        hints: [
          "To wait for the next change, you can run this in the background:",
          `lak mr watch ${URL} --since ${out.since}`,
        ],
      })
      expect(out.unresolved_threads[1].snippet.length).toBeLessThan(500)
      expect(yield* Schema.decodeUnknownEffect(Cursor)(out.since)).toEqual({
        head: "a1b2c3d4e5f6",
        pipeline: { id: 4242, status: "failed", finished_at: "2026-12-03T03:00:00Z" },
        verdict: "PIPELINE_FAILED",
        draft: false,
        notes_through: { at: "2026-12-03T04:00:00Z", ids: ["125"] },
      })
      // The watch command decodes its flags with this schema before polling.
      const watch = yield* Schema.decodeUnknownEffect(WatchInput)({ url: URL, since: out.since })
      expect(watch.since?.head).toBe("a1b2c3d4e5f6")
    }),
  )

  it.effect("inspect of a merged merge request gives no hint to wait", () =>
    Effect.gen(function* () {
      const { exit, stdout } = yield* lak(["mr", "inspect", URL], makeFakeForge([{ ...SNAPSHOT, state: "merged" }]))
      const out = JSON.parse(stdout)
      expect(exit).toBe(0)
      expect(out.merge.verdict).toBe("MERGED_OR_CLOSED")
      expect(out.hints).toEqual(["It is merged or closed, so nothing more will change."])
    }),
  )

  it.effect.each([
    { name: "another host", args: ["mr", "inspect", "https://example.com/group/project/-/merge_requests/42"] },
    {
      name: "a gitlab.com URL that is not a merge request",
      args: ["mr", "inspect", "https://gitlab.com/group/project"],
    },
    { name: "plain http", args: ["mr", "inspect", "http://gitlab.com/group/project/-/merge_requests/42"] },
    { name: "a trailing path", args: ["mr", "inspect", `${URL}/diffs`] },
    { name: "a query string", args: ["mr", "inspect", `${URL}?tab=notes`] },
    { name: "a fragment", args: ["mr", "inspect", `${URL}#note_42`] },
    {
      name: "a .. segment",
      args: ["mr", "inspect", "https://gitlab.com/group/../project/-/merge_requests/42"],
    },
    { name: "a . segment", args: ["mr", "inspect", "https://gitlab.com/group/./project/-/merge_requests/42"] },
    { name: "a .. project segment", args: ["mr", "inspect", "https://gitlab.com/group/../-/merge_requests/42"] },
    { name: "an invalid timeout", args: ["mr", "watch", URL, "--timeout", "0s"] },
    { name: "a bad URL to watch", args: ["mr", "watch", "group/project!42"] },
    { name: "an interval under 10s", args: ["mr", "watch", URL, "--interval", "5s"] },
    { name: "a malformed cursor", args: ["mr", "watch", URL, "--since", "v1.not-a-cursor"] },
    { name: "a cursor of the wrong shape", args: ["mr", "watch", URL, "--since", `v1.${b64({ head: 1 })}`] },
    {
      name: "a cursor with neither a verdict nor both legacy flags",
      args: [
        "mr",
        "watch",
        URL,
        "--since",
        `v1.${b64({ head: "a", pipeline: null, conflicts: false, notes_through: null })}`,
      ],
    },
    {
      name: "a cursor with an invalid verdict and both legacy flags",
      args: [
        "mr",
        "watch",
        URL,
        "--since",
        `v1.${b64({ head: "a", pipeline: null, verdict: "INVALID", conflicts: false, mergeable: false, notes_through: null })}`,
      ],
    },
    {
      name: "a cursor with both legacy flags and draft",
      args: [
        "mr",
        "watch",
        URL,
        "--since",
        `v1.${b64({ head: "a", pipeline: null, conflicts: false, mergeable: false, draft: true, notes_through: null })}`,
      ],
    },
    {
      name: "a cursor with a bad note time",
      args: [
        "mr",
        "watch",
        URL,
        "--since",
        `v1.${b64({ head: "a", pipeline: null, verdict: "WAITING", notes_through: { at: "yesterday", ids: [] } })}`,
      ],
    },
    {
      name: "a cursor with a non-boolean draft",
      args: [
        "mr",
        "watch",
        URL,
        "--since",
        `v1.${b64({ head: "a", pipeline: null, verdict: "WAITING", draft: "yes", notes_through: null })}`,
      ],
    },
  ])("$name is INVALID_ARGUMENT, exit 2, without reading the forge", ({ args }) =>
    lak(args).pipe(
      Effect.map(({ exit, stdout, stderr, calls }) => {
        expect({ exit, stdout, calls }).toEqual({ exit: 2, stdout: "", calls: [] })
        expect(JSON.parse(stderr)).toEqual({ code: "INVALID_ARGUMENT", message: expect.any(String), hints: [] })
      }),
    ),
  )

  it.effect.each([
    { code: "NOT_FOUND", exit: 1 },
    { code: "FORGE_UNAVAILABLE", exit: 4 },
  ] as const)("a forge $code exits $exit with its payload on stderr", ({ code, exit: expected }) =>
    lak(["merge-request", "inspect", URL], makeFakeForge([new MrError({ code, message: "from the forge" })])).pipe(
      Effect.map(({ exit, stdout, stderr }) => {
        expect({ exit, stdout }).toEqual({ exit: expected, stdout: "" })
        expect(JSON.parse(stderr)).toEqual({ code, message: "from the forge", hints: [] })
      }),
    ),
  )

  it.effect.each([
    { args: ["mr", "--help"], names: ["inspect", "watch"] },
    { args: ["merge-request", "--help"], names: ["inspect", "watch"] },
    { args: ["mr", "inspect", "--help"], names: ["<url>"] },
    { args: ["mr", "watch", "--help"], names: ["<url>", "--since", "--timeout", "--interval"] },
  ])("$args prints help and exits 0", ({ args, names }) =>
    lak(args).pipe(
      Effect.map(({ exit, stdout, stderr }) => {
        expect({ exit, stderr }).toEqual({ exit: 0, stderr: "" })
        for (const name of names) expect(stdout).toContain(name)
      }),
    ),
  )

  describe("watch", () => {
    const NEW_NOTE: MrSnapshot["notes"][number] = {
      ...SNAPSHOT.notes[0]!,
      id: "126",
      body: "Please add a test.",
      url: `${URL}#note_126`,
      created_at: "2026-12-03T05:00:00Z",
    }
    const PASSED = { ...SNAPSHOT.pipeline!, status: "success", failed_jobs: [] }
    const READY: MrSnapshot = {
      ...SNAPSHOT,
      detailed_merge_status: "mergeable",
      pipeline: PASSED,
      approvals: { approved: true, approvals_left: 0, approved_by: ["someone"] },
      unresolved_threads: [],
    }
    const unavailable = new MrError({ code: "FORGE_UNAVAILABLE", message: "not logged in" })
    const notFound = new MrError({ code: "NOT_FOUND", message: "no such merge request" })
    const badGateway = new MrError({ code: "FORGE_ERROR", message: "bad gateway" })
    const rateLimited = new MrError({ code: "FORGE_ERROR", message: "rate limited" })

    const start = (args: ReadonlyArray<string>, fake: FakeForge) =>
      Effect.gen(function* () {
        const fiber = yield* lak(["mr", "watch", URL, ...args], fake).pipe(Effect.forkChild)
        const after = (d: Duration.Input) =>
          Effect.gen(function* () {
            yield* TestClock.adjust(d)
            const exit = fiber.pollUnsafe()
            if (exit === undefined) return undefined
            if (!Exit.isSuccess(exit)) return expect.unreachable(`lak failed: ${String(exit)}`)
            return exit.value
          })
        return { calls: fake.calls, after }
      })

    const watchFor = (args: ReadonlyArray<string>, fake: FakeForge, d: Duration.Input) =>
      Effect.gen(function* () {
        const result = yield* (yield* start(args, fake)).after(d)
        if (result === undefined) return expect.unreachable("watch was still running")
        return result
      })

    it.effect.each([
      {
        name: "pushed",
        before: SNAPSHOT,
        after: { ...SNAPSHOT, head: "f6e5d4c3b2a1", pipeline: null },
        kinds: ["pushed"],
      },
      {
        name: "pipeline_finished",
        before: { ...SNAPSHOT, pipeline: { ...PASSED, status: "running", finished_at: null } },
        after: { ...SNAPSHOT, pipeline: PASSED },
        kinds: ["pipeline_finished", "verdict"],
      },
      {
        name: "verdict",
        before: { ...READY, detailed_merge_status: "not_approved" },
        after: READY,
        kinds: ["verdict"],
      },
      {
        name: "ended",
        before: SNAPSHOT,
        after: { ...SNAPSHOT, state: "merged" as const },
        kinds: ["verdict", "ended"],
      },
    ])("a $name change after the first read wakes the watch", ({ before, after, kinds }) =>
      Effect.gen(function* () {
        const { exit, stdout, stderr, calls } = yield* watchFor([], makeFakeForge([before, after]), "60 seconds")
        expect({ exit, stderr, polls: calls.length }).toEqual({ exit: 0, stderr: "", polls: 2 })
        const out = JSON.parse(stdout)
        expect(out.changes.map((c: { kind: string }) => c.kind)).toEqual(kinds)
        expect(out).toMatchObject({ status: "woke", url: URL, head: after.head })
      }),
    )

    it.effect("a wake prints the changes, a cursor of the new read, and inspect-then-watch hints", () =>
      Effect.gen(function* () {
        const after = { ...SNAPSHOT, notes: [...SNAPSHOT.notes, NEW_NOTE] }
        const { exit, stdout, stderr, calls } = yield* watchFor([], makeFakeForge([SNAPSHOT, after]), "60 seconds")
        expect({ exit, stderr, polls: calls.length }).toEqual({ exit: 0, stderr: "", polls: 2 })
        const out = JSON.parse(stdout)
        expect(out).toEqual({
          status: "woke",
          url: URL,
          head: SNAPSHOT.head,
          changes: [
            {
              kind: "comments",
              comments: [
                {
                  author: "someone",
                  by_you: false,
                  path: "src/a.ts",
                  thread: "unresolved",
                  snippet: "Please add a test.",
                  url: `${URL}#note_126`,
                },
              ],
            },
          ],
          since: expect.any(String),
          hints: [
            "To see its current state, you can run:",
            `lak mr inspect ${URL}`,
            "To wait for the next change, you can run this in the background:",
            `lak mr watch ${URL} --since ${out.since}`,
          ],
        })
        expect((yield* Schema.decodeUnknownEffect(Cursor)(out.since)).notes_through).toEqual({
          at: "2026-12-03T05:00:00Z",
          ids: ["126"],
        })
      }),
    )

    it.effect("without --since, an already merged merge request wakes on the first read with no wait hint", () =>
      Effect.gen(function* () {
        const { exit, stdout, calls } = yield* watchFor(
          [],
          makeFakeForge([{ ...SNAPSHOT, state: "merged" }]),
          "1 second",
        )
        const out = JSON.parse(stdout)
        expect({ exit, polls: calls.length, changes: out.changes }).toEqual({
          exit: 0,
          polls: 1,
          changes: [{ kind: "ended", state: "merged" }],
        })
        expect(out.hints).toEqual([
          "It is merged or closed, so nothing more will change.",
          "To see its current state, you can run:",
          `lak mr inspect ${URL}`,
        ])
      }),
    )

    it.effect("an edit that only resolves a thread does not wake the watch", () =>
      Effect.gen(function* () {
        const resolved = {
          ...SNAPSHOT.notes[0]!,
          edited_at: "2026-12-03T05:00:00Z",
          resolved_at: "2026-12-03T05:00:00Z",
          thread: "resolved" as const,
        }
        const { exit, calls } = yield* watchFor(
          ["--timeout", "5m"],
          makeFakeForge([SNAPSHOT, { ...SNAPSHOT, notes: [resolved] }]),
          "5 minutes",
        )
        expect({ exit, readResolved: calls.length > 1 }).toEqual({ exit: 3, readResolved: true })
      }),
    )

    it.effect("--since reports changes against the cursor and asks only for notes after its time", () =>
      Effect.gen(function* () {
        const since = yield* Schema.encodeEffect(Cursor)({
          head: "f6e5d4c3b2a1",
          pipeline: null,
          verdict: "WAITING",
          draft: false,
          notes_through: { at: "2026-12-03T04:00:00Z", ids: ["125"] },
        })
        const { exit, stdout, calls } = yield* watchFor(["--since", since], makeFakeForge([SNAPSHOT]), "1 second")
        expect({ exit, notesAfter: calls.map((c) => c.notesAfter) }).toEqual({
          exit: 0,
          notesAfter: ["2026-12-03T04:00:00Z"],
        })
        expect(JSON.parse(stdout).changes.map((c: { kind: string }) => c.kind)).toEqual([
          "pushed",
          "pipeline_finished",
          "verdict",
        ])
      }),
    )

    it.effect("a timeout prints timed_out with the last cursor and a keep-waiting hint, and exits 3", () =>
      Effect.gen(function* () {
        const { after } = yield* start(["--timeout", "5m"], makeFakeForge([SNAPSHOT]))
        expect(yield* after("299 seconds")).toBeUndefined()
        const result = yield* after("1 second")
        if (result === undefined) return expect.unreachable("watch was still running")
        expect({ exit: result.exit, stderr: result.stderr }).toEqual({ exit: 3, stderr: "" })
        const out = JSON.parse(result.stdout)
        expect(out).toEqual({
          status: "timed_out",
          url: URL,
          since: expect.any(String),
          hints: [
            "Nothing changed yet. To keep waiting, you can run this in the background:",
            `lak mr watch ${URL} --since ${out.since}`,
          ],
        })
        expect((yield* Schema.decodeUnknownEffect(Cursor)(out.since)).head).toBe(SNAPSHOT.head)
      }),
    )

    it.effect("three failed reads in a row end the watch with the third error", () =>
      Effect.gen(function* () {
        const reads = [SNAPSHOT, unavailable, badGateway, rateLimited]
        const { after, calls } = yield* start([], makeFakeForge(reads))
        expect(yield* after("179 seconds")).toBeUndefined()
        const result = yield* after("1 second")
        if (result === undefined) return expect.unreachable("watch was still running")
        expect({ exit: result.exit, stdout: result.stdout, polls: calls.length }).toEqual({
          exit: 1,
          stdout: "",
          polls: 4,
        })
        expect(JSON.parse(result.stderr)).toEqual({ code: "FORGE_ERROR", message: "rate limited", hints: [] })
      }),
    )

    it.effect("a good read resets the failure count, and NOT_FOUND after a good read is retried", () =>
      Effect.gen(function* () {
        const after = { ...SNAPSHOT, conflicts: true }
        const reads = [SNAPSHOT, notFound, SNAPSHOT, unavailable, unavailable, after]
        const { exit, stdout, calls } = yield* watchFor([], makeFakeForge(reads), "300 seconds")
        expect({ exit, polls: calls.length, status: JSON.parse(stdout).status }).toEqual({
          exit: 0,
          polls: 6,
          status: "woke",
        })
      }),
    )

    it.effect.each([
      { code: "NOT_FOUND", exit: 1 },
      { code: "INVALID_ARGUMENT", exit: 2 },
    ] as const)("$code on the first read ends the watch at once", ({ code, exit: expected }) =>
      Effect.gen(function* () {
        const fake = makeFakeForge([new MrError({ code, message: "cannot watch" }), SNAPSHOT])
        const { exit, stderr, calls } = yield* watchFor([], fake, "1 second")
        expect({ exit, polls: calls.length, error: JSON.parse(stderr) }).toEqual({
          exit: expected,
          polls: 1,
          error: { code, message: "cannot watch", hints: [] },
        })
      }),
    )

    it.effect("NOT_FOUND after a failed first read, before any good read, ends the watch at once", () =>
      Effect.gen(function* () {
        const { exit, stderr, calls } = yield* watchFor(
          [],
          makeFakeForge([unavailable, notFound, SNAPSHOT]),
          "60 seconds",
        )
        expect({ exit, polls: calls.length, code: JSON.parse(stderr).code }).toEqual({
          exit: 1,
          polls: 2,
          code: "NOT_FOUND",
        })
      }),
    )

    it.effect(
      "a first read still running at the deadline is interrupted and, without --since, ends with FORGE_ERROR",
      () =>
        Effect.gen(function* () {
          const { fake, state } = blockedForge()
          const { after } = yield* start(["--timeout", "1m"], fake)
          expect(yield* after("59 seconds")).toBeUndefined()
          const result = yield* after("1 second")
          if (result === undefined) return expect.unreachable("watch was still running")
          expect({ exit: result.exit, stdout: result.stdout, interrupted: state.interrupted }).toEqual({
            exit: 1,
            stdout: "",
            interrupted: true,
          })
          expect(JSON.parse(result.stderr)).toEqual({
            code: "FORGE_ERROR",
            message: "no read finished before the timeout",
            hints: [],
          })
        }),
    )

    it.effect("a deadline before the retry of a failed first read ends the watch with that error", () =>
      Effect.gen(function* () {
        const { after, calls } = yield* start(["--timeout", "30s"], makeFakeForge([unavailable, SNAPSHOT]))
        expect(yield* after("29 seconds")).toBeUndefined()
        const result = yield* after("1 second")
        if (result === undefined) return expect.unreachable("watch was still running")
        expect({ exit: result.exit, stdout: result.stdout, polls: calls.length }).toEqual({
          exit: 4,
          stdout: "",
          polls: 1,
        })
        expect(JSON.parse(result.stderr)).toEqual(unavailable.payload)
      }),
    )

    it.effect("with --since, a read still running at the deadline prints timed_out with that cursor", () =>
      Effect.gen(function* () {
        const since = yield* Schema.encodeEffect(Cursor)({
          head: SNAPSHOT.head,
          pipeline: null,
          verdict: "PIPELINE_FAILED",
          draft: false,
          notes_through: null,
        })
        const { fake, state } = blockedForge()
        const { exit, stdout, stderr } = yield* watchFor(["--since", since, "--timeout", "1m"], fake, "1 minute")
        expect({ exit, stderr, interrupted: state.interrupted }).toEqual({ exit: 3, stderr: "", interrupted: true })
        expect(JSON.parse(stdout)).toMatchObject({ status: "timed_out", since })
      }),
    )

    it.effect("no read comes before the interval passes", () =>
      Effect.gen(function* () {
        const { after, calls } = yield* start(
          ["--interval", "30s"],
          makeFakeForge([SNAPSHOT, { ...SNAPSHOT, conflicts: true }]),
        )
        expect(yield* after("29 seconds")).toBeUndefined()
        expect(calls.length).toBe(1)
        expect((yield* after("1 second"))?.exit).toBe(0)
        expect(calls.length).toBe(2)
      }),
    )
  })
})
