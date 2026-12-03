import { describe, expect, it } from "@effect/vitest"
import { Duration, Effect, Schema } from "effect"
import { Cursor, WatchInput, WatchOutput } from "../../../src/merge-request/domain/model.js"

const URL = "https://gitlab.com/group/project/-/merge_requests/42"

const wake = (status: string) => ({
  status: "woke",
  url: URL,
  head: "a1b2c3d4e5f6",
  changes: [{ kind: "pipeline_finished", status, failed_jobs: [], downstream: [] }],
  since: "v1.e30",
  hints: [],
})

const legacyCursor = (status: string, flags = { conflicts: false, mergeable: false }) =>
  `v1.${Buffer.from(
    JSON.stringify({ head: "a1b2c3d4e5f6", pipeline: { id: 7, status }, ...flags, notes_through: null }),
  ).toString("base64url")}`

describe("WatchOutput", () => {
  it.effect("decodes a wake with every change kind, as the design shows it", () =>
    Effect.gen(function* () {
      const woke = {
        status: "woke",
        url: URL,
        head: "a1b2c3d4e5f6",
        changes: [
          { kind: "pushed", from: "f6e5d4c3b2a1", to: "a1b2c3d4e5f6" },
          {
            kind: "pipeline_finished",
            status: "failed",
            failed_jobs: [{ name: "test:e2e", url: `${URL}/jobs/1` }],
            downstream: [{ job: "deploy", status: "manual" }],
          },
          {
            kind: "comments",
            comments: [
              {
                author: "someone",
                by_you: false,
                path: "src/a.ts",
                thread: "unresolved",
                snippet: "Why",
                url: `${URL}#note_1`,
              },
            ],
          },
          { kind: "verdict", from: "WAITING", to: "NOT_MERGEABLE", reason: "merge status not_approved" },
          { kind: "draft", draft: true },
          { kind: "draft", draft: false },
          { kind: "ended", state: "merged" },
        ],
        since: "v1.e30",
        hints: [],
      }
      expect(yield* Schema.decodeUnknownEffect(WatchOutput)(woke)).toEqual(woke)
    }),
  )

  it.effect("rejects a pipeline_finished status that is not final", () =>
    Effect.gen(function* () {
      const decode = Schema.decodeUnknownEffect(WatchOutput)
      yield* decode(wake("success"))
      yield* Effect.flip(decode(wake("running")))
    }),
  )
})

describe("Cursor", () => {
  it.effect("rejects a baseline whose pipeline status is not final", () =>
    Effect.flip(Schema.decodeEffect(Cursor)(legacyCursor("running"))),
  )
})

describe("WatchInput", () => {
  it.effect("defaults to a 2h timeout and a 60s interval, and accepts an interval of exactly 10s", () =>
    Effect.gen(function* () {
      const decode = Schema.decodeUnknownEffect(WatchInput)
      const defaults = yield* decode({ url: URL })
      expect([Duration.toMillis(defaults.timeout), Duration.toMillis(defaults.interval)]).toEqual([7_200_000, 60_000])
      expect(Duration.toMillis((yield* decode({ url: URL, interval: "10s" })).interval)).toBe(10_000)
    }),
  )
})

describe("Cursor", () => {
  it.effect("round-trips a full baseline through its v1 wire form", () =>
    Effect.gen(function* () {
      const baseline = {
        head: "a1b2c3d4e5f6",
        pipeline: { id: 4242, status: "failed" as const, finished_at: "2026-12-03T03:00:00Z" },
        verdict: "PIPELINE_FAILED" as const,
        draft: true,
        notes_through: { at: "2026-12-03T04:00:00Z", ids: ["1", "2"] },
      }
      const wire = yield* Schema.encodeEffect(Cursor)(baseline)
      expect(wire).toMatch(/^v1\.[\w-]+$/u)
      expect(yield* Schema.decodeUnknownEffect(Cursor)(wire)).toEqual(baseline)
      const emitted = JSON.parse(Buffer.from(wire.slice(3), "base64url").toString())
      expect(emitted).toHaveProperty("verdict", "PIPELINE_FAILED")
      expect(emitted).not.toHaveProperty("conflicts")
      expect(emitted).not.toHaveProperty("mergeable")
    }),
  )

  it.effect.each([
    { conflicts: true, mergeable: true, verdict: "CONFLICTS" },
    { conflicts: false, mergeable: true, verdict: "READY" },
    { conflicts: false, mergeable: false, verdict: "WAITING" },
  ])("decodes a cursor from before the verdict, conflicts $conflicts mergeable $mergeable, as $verdict", (flags) =>
    Effect.gen(function* () {
      const { verdict, ...old } = flags
      const decoded = yield* Schema.decodeUnknownEffect(Cursor)(legacyCursor("failed", old))
      expect(decoded).toEqual({
        head: "a1b2c3d4e5f6",
        pipeline: { id: 7, status: "failed", finished_at: null },
        verdict,
        draft: false,
        notes_through: null,
      })
    }),
  )

  it.effect("decodes a cursor from before draft was kept as not draft, and re-encodes it with draft", () =>
    Effect.gen(function* () {
      const old = { head: "a1b2c3d4e5f6", pipeline: null, verdict: "NOT_MERGEABLE", notes_through: null }
      const decoded = yield* Schema.decodeEffect(Cursor)(`v1.${Buffer.from(JSON.stringify(old)).toString("base64url")}`)
      expect(decoded).toEqual({ ...old, draft: false })
      const wire = yield* Schema.encodeEffect(Cursor)(decoded)
      expect(JSON.parse(Buffer.from(wire.slice(3), "base64url").toString())).toEqual({ ...old, draft: false })
    }),
  )
})
