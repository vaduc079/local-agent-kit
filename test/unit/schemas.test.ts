import { describe, expect, it } from "@effect/vitest"
import { Duration, Result, Schema } from "effect"
import * as M from "../../src/agent/domain/model.js"

const ok = (schema: Schema.Decoder<unknown>, input: unknown) =>
  Result.isSuccess(Schema.decodeUnknownResult(schema)(input))

const T = "2026-11-28T01:15:02.120000Z"
const OFFSET = "2026-11-28T08:15:02.120000+07:00"
const id = "block:11111111-1111-7111-8111-111111111111"
const runtime = { name: "rex", session: "session:1", window: "window:1", block: id }
const record = {
  id: "",
  state: "working",
  app: "claude-code",
  msg: "x",
  updated_at: "2026-11-28T08:15:02.120000+07:00",
}

const examples: ReadonlyArray<readonly [string, Schema.Decoder<unknown>, unknown, ReadonlyArray<unknown>]> = [
  [
    "new input",
    M.NewInput,
    { harness: "pi", model: "m", effort: "high", prompt: "-hi", label: "any title", cwd: "/a" },
    [
      { harness: "gpt", model: "m", prompt: "hi" },
      { harness: "pi", model: "m" },
      { harness: "pi", model: "m", prompt: "" },
      { harness: "pi", model: "m", prompt: "hi", effort: "" },
    ],
  ],
  [
    "new output",
    M.NewOutput,
    { id, runtime, since: T, hints: ["h"] },
    [
      { id, runtime, since: T },
      { id, runtime: { name: "tmux" }, since: T, hints: [] },
      { id, runtime, since: OFFSET, hints: [] },
    ],
  ],
  [
    "send input",
    M.SendInput,
    { id, text: "-x hello", submit: true },
    [{ id }, { id, text: "" }, { id, text: "hi", submit: "yes" }],
  ],
  ["send output", M.SendOutput, { id, since: T, hints: [] }, [{ id, since: "yesterday", hints: [] }]],
  ["inspect input", M.InspectInput, { id }, [{}, { id: "" }]],
  [
    "inspect output",
    M.InspectOutput,
    { id, runtime, state: "blocked", state_at: T, kind: "permission", app: "a", msg: "m", hints: [] },
    [
      { id, runtime, state: "starting", state_at: T, hints: [] },
      { id, runtime, state: "working", state_at: OFFSET, hints: [] },
    ],
  ],
  [
    "inspect output (exited)",
    M.InspectOutput,
    { id, runtime, state: "exited", state_at: null, exit_code: 1, hints: [] },
    [],
  ],
  ["close input", M.CloseInput, { id }, [{ id: "" }]],
  ["close output", M.CloseOutput, { id, hints: [] }, [{ id }]],
  [
    "wait input",
    M.WaitInput,
    { id, since: T, timeout: "2h" },
    [
      { id, timeout: "2 hours" },
      { id, since: "yesterday" },
    ],
  ],
  [
    "wait output (woke)",
    M.WaitOutput,
    { status: "woke", reason: "aborted", state: "idle", state_at: T, since: T, hints: [] },
    [
      { status: "woke", reason: "finished", state: "idle", state_at: T, since: T, hints: [] },
      { status: "woke", reason: "done", state: "done", state_at: OFFSET, since: T, hints: [] },
      { status: "woke", reason: "done", state: "done", state_at: T, since: "2026-11-28T01:15:02Z", hints: [] },
    ],
  ],
]

describe("verb payloads", () => {
  for (const [name, schema, good, bad] of examples) {
    it(`${name}: example decodes`, () => expect(ok(schema, good)).toBe(true))
    if (bad.length > 0)
      it(`${name}: invalid payloads fail`, () => {
        for (const b of bad) expect(ok(schema, b), JSON.stringify(b)).toBe(false)
      })
  }

  it("input times stay lenient where output times are canonical", () => {
    expect(ok(M.WaitInput, { id, since: OFFSET })).toBe(true)
    expect(ok(M.SendOutput, { id, since: OFFSET, hints: [] })).toBe(false)
  })

  it("new input publishes effort as an optional non-empty string", () => {
    expect(Schema.decodeSync(M.NewInput)({ harness: "pi", model: "m", prompt: "hi" })).toEqual({
      harness: "pi",
      model: "m",
      prompt: "hi",
    })
    const schema = Schema.toJsonSchemaDocument(M.NewInput).schema as any
    expect(schema.required).toEqual(["harness", "model", "prompt"])
    expect(schema.properties.effort).toMatchObject({ type: "string", minLength: 1 })
  })

  it("send input defaults submit to false and publishes it as optional", () => {
    expect(Schema.decodeUnknownSync(M.SendInput)({ id, text: "1" })).toEqual({ id, text: "1", submit: false })
    const send = Schema.toJsonSchemaDocument(M.SendInput).schema as any
    expect(send.required).toEqual(["id", "text"])
    expect(send.properties.submit.default).toBe(false)
  })

  it("keeps unknown Rex record fields and passes unknown states through", () => {
    const out = Schema.decodeUnknownSync(M.RexRecord)({ id: "", state: "weird", updated_at: T, extra: 1 })
    expect(out).toMatchObject({ state: "weird", extra: 1 })
  })
})

const ms = (s: string) => Duration.toMillis(Schema.decodeUnknownSync(M.TimeoutArg)(s))

describe("--timeout duration", () => {
  it("decodes 2h and is the default; no timeout_sec remains", () => {
    expect(Duration.toMillis(Schema.decodeUnknownSync(M.TimeoutArg)("2h"))).toBe(7_200_000)
    expect(Duration.toMillis(Schema.decodeUnknownSync(M.WaitInput)({ id }).timeout)).toBe(7_200_000)
    expect(Schema.decodeUnknownSync(M.WaitInput)({ id })).not.toHaveProperty("timeout_sec")
    expect(JSON.stringify(Schema.toJsonSchemaDocument(M.WaitInput))).not.toContain("timeout_sec")
  })
  it("publishes the timeout default and the timestamp formats in the JSON Schemas", () => {
    const wait = Schema.toJsonSchemaDocument(M.WaitInput).schema as any
    expect(wait.properties.timeout.description).toContain("Defaults to 2h")
    expect(wait.properties.timeout.default).toBe("2h")
    expect(wait.properties.since.description).toContain("±HH:MM")
    expect(wait.required).not.toContain("timeout")
    const send = Schema.toJsonSchemaDocument(M.SendOutput).schema as any
    expect(send.properties.since.description).toContain("YYYY-MM-DDTHH:MM:SS.ffffffZ")
    const inspect = JSON.stringify(Schema.toJsonSchemaDocument(M.InspectOutput).schema)
    expect(inspect).toContain("YYYY-MM-DDTHH:MM:SS.ffffffZ")
  })
  it("decodes each unit", () => {
    expect([ms("500ms"), ms("90s"), ms("30m"), ms("1d")]).toEqual([500, 90_000, 1_800_000, 86_400_000])
  })
  it("round-trips a duration that milliseconds could not encode", () => {
    const d = Schema.decodeUnknownSync(M.TimeoutArg)("365d")
    const encoded = Schema.encodeSync(M.TimeoutArg)(d)
    expect(encoded).toBe("365d")
    expect(Duration.toMillis(Schema.decodeUnknownSync(M.TimeoutArg)(encoded))).toBe(Duration.toMillis(d))
  })
  it("rejects bad durations", () => {
    for (const bad of ["", "2", "h", "-1h", "0h", "1.5h", "2 hours", "2H", "99999999999h"])
      expect(ok(M.TimeoutArg, bad), bad).toBe(false)
  })
})

describe("WaitReason", () => {
  it("is ported: done, blocked, error, exited, closed, aborted", () => {
    for (const r of ["done", "blocked", "error", "exited", "closed", "aborted"])
      expect(ok(M.WaitReason, r), r).toBe(true)
    expect(ok(M.WaitReason, "idle")).toBe(false)
  })
})

describe("WaitOutput is a status-coupled union", () => {
  const base = { state_at: null, hints: [] }
  it("accepts both valid shapes, with and without a snapshot", () => {
    expect(ok(M.WaitOutput, { status: "woke", reason: "closed", state: "closed", since: T, ...base })).toBe(true)
    expect(ok(M.WaitOutput, { status: "timed_out", reason: null, state: "working", since: T, ...base })).toBe(true)
    expect(ok(M.WaitOutput, { status: "timed_out", reason: null, state: null, since: null, ...base })).toBe(true)
  })
  it("rejects the invalid cross-pairs", () => {
    expect(ok(M.WaitOutput, { status: "woke", reason: null, state: "done", since: T, ...base })).toBe(false)
    expect(ok(M.WaitOutput, { status: "woke", reason: "done", state: "done", since: null, ...base })).toBe(false)
    expect(ok(M.WaitOutput, { status: "woke", reason: "done", state: null, since: T, ...base })).toBe(false)
    expect(ok(M.WaitOutput, { status: "timed_out", reason: "done", state: null, since: T, ...base })).toBe(false)
  })
})

describe("Observation line types (wait-agent.lua)", () => {
  const snapshot = { type: "snapshot", records: [record], child: { pid: 1 }, last_exit: null }
  const lines: ReadonlyArray<readonly [string, unknown]> = [
    ["snapshot", snapshot],
    ["snapshot (empty)", { type: "snapshot", records: [], child: null, last_exit: { exit_code: 2 } }],
    ["status (root)", { type: "status", id: "", record }],
    ["status (child)", { type: "status", id: "c1", record: { ...record, state: "blocked", kind: "permission" } }],
    ["exited", { type: "exited", exit_code: 1 }],
    ["exited (null code)", { type: "exited", exit_code: null }],
    ["closed", { type: "closed" }],
    ["error", { type: "error", code: "x", message: "m" }],
  ]
  for (const [name, line] of lines) it(`${name} decodes`, () => expect(ok(M.Observation, line)).toBe(true))

  it("rejects unknown and malformed lines", () => {
    for (const bad of [
      { type: "other" },
      { type: "status", record },
      { type: "snapshot", records: [] },
      { type: "error", code: "x" },
      { type: "exited" },
      {},
      "closed",
    ])
      expect(ok(M.Observation, bad), JSON.stringify(bad)).toBe(false)
  })
})
