import { NodeServices } from "@effect/platform-node"
import { describe, expect, it } from "@effect/vitest"
import { Console, Effect, Layer, Result, Schema, Sink, Stdio } from "effect"
import { agentError } from "../../../src/agent/domain/errors.js"
import { rootCommand } from "../../../src/app/root-command.js"
import { MrError } from "../../../src/merge-request/domain/errors.js"
import { Cursor, type MrSnapshot, WatchInput } from "../../../src/merge-request/domain/model.js"
import { runCli } from "../../../src/shared/cli.js"
import { makeFakeForge } from "../../support/fake-forge.js"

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

const lak = (args: ReadonlyArray<string>, reads: ReadonlyArray<MrSnapshot | MrError> = [SNAPSHOT]) =>
  Effect.gen(function* () {
    const fake = makeFakeForge(reads)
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
        pipeline: { id: 4242, status: "failed" },
        conflicts: false,
        mergeable: false,
        notes_through: { at: "2026-12-03T04:00:00Z", ids: ["125"] },
      })
      // The watch command decodes its flags with this schema before polling.
      const watch = yield* Schema.decodeUnknownEffect(WatchInput)({ url: URL, since: out.since })
      expect(watch.since?.head).toBe("a1b2c3d4e5f6")
    }),
  )

  it.effect("inspect of a merged merge request gives no hint to wait", () =>
    Effect.gen(function* () {
      const { exit, stdout } = yield* lak(["mr", "inspect", URL], [{ ...SNAPSHOT, state: "merged" }])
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
      name: "a cursor with a bad note time",
      args: [
        "mr",
        "watch",
        URL,
        "--since",
        `v1.${b64({ head: "a", pipeline: null, conflicts: false, mergeable: false, notes_through: { at: "yesterday", ids: [] } })}`,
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
    lak(["merge-request", "inspect", URL], [new MrError({ code, message: "from the forge" })]).pipe(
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
})
