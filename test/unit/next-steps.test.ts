import { describe, expect, it } from "@effect/vitest"
import { nextSteps, type ErrorOutcome, type Outcome } from "../../src/agent/domain/next-steps.js"
import type { WaitOutput, WaitReason } from "../../src/agent/domain/model.js"

const id = "block:1"
const T = "2026-11-28T01:15:02.120000Z"
const T2 = "2026-11-28T01:20:00.000000Z"

/** Step kinds and cursors only; wording is covered by the snapshot test. */
const run = (verb: "wait" | "send" | "close" | "inspect", since?: string | null) =>
  since === undefined ? { _tag: "Run", verb, id } : { _tag: "Run", verb, id, since }
const say = { _tag: "Say" } as const
const shape = (o: Outcome) => nextSteps(o).map(({ text: _text, ...rest }) => rest)

const woke = (reason: WaitReason, extra: object = {}): Outcome => ({
  _tag: "Wait",
  id,
  inputSince: T,
  result: {
    status: "woke",
    reason,
    state: reason === "aborted" ? "idle" : reason,
    state_at: T2,
    since: T2,
    hints: [],
    ...extra,
  } as WaitOutput,
})
const err = (error: ErrorOutcome): Outcome => ({ _tag: "Error", error })

const finished = [say, run("send"), run("close")]

/** Each hint as the caller reads it: Say → text; Run → text, then a placeholder for the command. */
const render = (o: Outcome) =>
  nextSteps(o).flatMap((s) =>
    s._tag === "Say"
      ? [s.text]
      : [s.text, `<run ${s.verb} id${s.verb === "wait" ? ` since=${s.since === null ? "null" : "T"}` : ""}>`],
  )

describe("§5 outcome table", () => {
  it("new → wait(id, returned since)", () => expect(shape({ _tag: "New", id, since: T })).toEqual([run("wait", T)]))
  it("send → wait(id, returned since)", () => expect(shape({ _tag: "Send", id, since: T })).toEqual([run("wait", T)]))

  it("wait woke done", () => expect(shape(woke("done"))).toEqual(finished))
  it("wait woke error", () => expect(shape(woke("error"))).toEqual(finished))
  it("wait woke aborted", () => expect(shape(woke("aborted"))).toEqual(finished))

  it("wait woke blocked → wait from the blocked record's state_at (the blocked cursor)", () => {
    expect(shape(woke("blocked", { kind: "permission" }))).toEqual([say, run("wait", T2)])
  })
  it("wait woke blocked with a null state_at → wait with a null since", () => {
    expect(shape(woke("blocked", { kind: "question", state_at: null }))).toEqual([say, run("wait", null)])
  })
  it("inspect of blocked → same, from its state_at", () => {
    expect(shape({ _tag: "Inspect", id, state: "blocked", state_at: T2, kind: "auth", readAt: T })).toEqual([
      say,
      run("wait", T2),
    ])
  })
  it("error BLOCKED → same, from the blocked record's state_at", () => {
    expect(shape(err({ code: "BLOCKED", id, kind: "permission", state_at: T2 }))).toEqual([say, run("wait", T2)])
    expect(shape(err({ code: "BLOCKED", id, kind: "permission", state_at: null }))).toEqual([say, run("wait", null)])
  })

  it("wait woke exited → say with exit code, close", () => {
    expect(shape(woke("exited", { exit_code: 3, state_at: null }))).toEqual([say, run("close")])
  })
  it("inspect of exited → same", () => {
    expect(shape({ _tag: "Inspect", id, state: "exited", state_at: null, exit_code: 0, readAt: T })).toEqual([
      say,
      run("close"),
    ])
  })

  it("wait woke closed → none", () => expect(shape(woke("closed", { state_at: null }))).toEqual([]))
  it("close → none", () => expect(shape({ _tag: "Close" })).toEqual([]))

  it("wait timed out → wait(id, input since)", () => {
    const result: WaitOutput = { status: "timed_out", reason: null, state: "working", state_at: T, since: T, hints: [] }
    expect(shape({ _tag: "Wait", id, inputSince: T, result })).toEqual([run("wait", T)])
  })
  it("wait timed out with a null input since → wait with a null since", () => {
    const result: WaitOutput = {
      status: "timed_out",
      reason: null,
      state: null,
      state_at: null,
      since: null,
      hints: [],
    }
    expect(shape({ _tag: "Wait", id, inputSince: null, result })).toEqual([run("wait", null)])
  })

  it("inspect of idle → wait(id, T_r)", () => {
    expect(shape({ _tag: "Inspect", id, state: "idle", state_at: null, readAt: T })).toEqual([run("wait", T)])
  })
  it("inspect of working → wait(id, T_r)", () => {
    expect(shape({ _tag: "Inspect", id, state: "working", state_at: T2, readAt: T })).toEqual([run("wait", T)])
  })
  it("inspect of done → as wait woke done", () => {
    expect(shape({ _tag: "Inspect", id, state: "done", state_at: T2, readAt: T })).toEqual(finished)
  })
  it("inspect of error → as wait woke error", () => {
    expect(shape({ _tag: "Inspect", id, state: "error", state_at: T2, readAt: T })).toEqual(finished)
  })

  it("NOT_LIVE → close", () => expect(shape(err({ code: "NOT_LIVE", id }))).toEqual([run("close")]))
  it("SEND_UNCERTAIN → say, inspect", () => {
    expect(shape(err({ code: "SEND_UNCERTAIN", id }))).toEqual([say, run("inspect")])
  })
  it("RUNTIME_UNAVAILABLE → say", () => {
    expect(shape(err({ code: "RUNTIME_UNAVAILABLE" }))).toEqual([say])
  })
  it("RUNTIME_ERROR from new after rex window new → say with session and label", () => {
    expect(shape(err({ code: "RUNTIME_ERROR", launched: { session: "session:1", label: "pi" } }))).toEqual([say])
  })

  it("RUNTIME_NOT_DETECTED, NOT_FOUND, other RUNTIME_ERROR, INVALID_ARGUMENT → none", () => {
    expect(shape(err({ code: "RUNTIME_NOT_DETECTED" }))).toEqual([])
    expect(shape(err({ code: "NOT_FOUND" }))).toEqual([])
    expect(shape(err({ code: "RUNTIME_ERROR" }))).toEqual([])
    expect(shape(err({ code: "INVALID_ARGUMENT" }))).toEqual([])
  })

  it("next steps are typed data, not rendered strings", () => {
    const steps = nextSteps({ _tag: "New", id, since: T })
    expect(steps[0]).toMatchObject({ _tag: "Run", verb: "wait" })
    expect(JSON.stringify(steps)).not.toContain("lak ")
  })

  it("every §5 row, as the caller reads it", () => {
    const timedOut: WaitOutput = {
      status: "timed_out",
      reason: null,
      state: "working",
      state_at: T,
      since: T,
      hints: [],
    }
    const rows: Array<[string, Outcome]> = [
      ["new, send", { _tag: "New", id, since: T }],
      ["wait woke done", woke("done")],
      ["wait woke error", woke("error")],
      ["wait woke aborted", woke("aborted")],
      ["wait woke blocked (kind)", woke("blocked", { kind: "permission" })],
      ["wait woke blocked (no kind)", woke("blocked")],
      ["wait woke exited (code)", woke("exited", { exit_code: 3, state_at: null })],
      ["wait woke exited (no code)", woke("exited", { state_at: null })],
      ["wait woke closed", woke("closed", { state_at: null })],
      ["wait timed out", { _tag: "Wait", id, inputSince: T, result: timedOut }],
      ["inspect idle", { _tag: "Inspect", id, state: "idle", state_at: null, readAt: T }],
      ["inspect done", { _tag: "Inspect", id, state: "done", state_at: T2, readAt: T }],
      ["NOT_LIVE", err({ code: "NOT_LIVE", id })],
      ["SEND_UNCERTAIN", err({ code: "SEND_UNCERTAIN", id })],
      ["RUNTIME_UNAVAILABLE", err({ code: "RUNTIME_UNAVAILABLE" })],
      ["RUNTIME_ERROR after launch", err({ code: "RUNTIME_ERROR", launched: { session: "session:1", label: "pi" } })],
    ]
    expect(rows.map(([row, o]) => ({ row, hints: render(o) }))).toMatchInlineSnapshot(`
      [
        {
          "hints": [
            "To wait until it finishes its turn or needs input, you can run:",
            "<run wait id since=T>",
          ],
          "row": "new, send",
        },
        {
          "hints": [
            "Its turn ended (done). You can check its output your own way.",
            "To send a follow-up, you can run:",
            "<run send id>",
            "To close it, you can run:",
            "<run close id>",
          ],
          "row": "wait woke done",
        },
        {
          "hints": [
            "Its turn ended (error). You can check its output your own way.",
            "To send a follow-up, you can run:",
            "<run send id>",
            "To close it, you can run:",
            "<run close id>",
          ],
          "row": "wait woke error",
        },
        {
          "hints": [
            "Its turn ended (aborted). You can check its output your own way.",
            "To send a follow-up, you can run:",
            "<run send id>",
            "To close it, you can run:",
            "<run close id>",
          ],
          "row": "wait woke aborted",
        },
        {
          "hints": [
            "It is waiting at a permission prompt, so send is refused until someone answers it in its Rex pane.",
            "To wait until it moves on, you can run:",
            "<run wait id since=T>",
          ],
          "row": "wait woke blocked (kind)",
        },
        {
          "hints": [
            "It is waiting at a prompt, so send is refused until someone answers it in its Rex pane.",
            "To wait until it moves on, you can run:",
            "<run wait id since=T>",
          ],
          "row": "wait woke blocked (no kind)",
        },
        {
          "hints": [
            "Its CLI quit with exit code 3. You can read its output in its Rex pane.",
            "To close the pane, you can run:",
            "<run close id>",
          ],
          "row": "wait woke exited (code)",
        },
        {
          "hints": [
            "Its CLI quit. You can read its output in its Rex pane.",
            "To close the pane, you can run:",
            "<run close id>",
          ],
          "row": "wait woke exited (no code)",
        },
        {
          "hints": [],
          "row": "wait woke closed",
        },
        {
          "hints": [
            "It has not finished yet. To keep waiting, you can run:",
            "<run wait id since=T>",
          ],
          "row": "wait timed out",
        },
        {
          "hints": [
            "To wait until it finishes its turn or needs input, you can run:",
            "<run wait id since=T>",
          ],
          "row": "inspect idle",
        },
        {
          "hints": [
            "Its turn ended (done). You can check its output your own way.",
            "To send a follow-up, you can run:",
            "<run send id>",
            "To close it, you can run:",
            "<run close id>",
          ],
          "row": "inspect done",
        },
        {
          "hints": [
            "Its CLI has quit. To close the pane, you can run:",
            "<run close id>",
          ],
          "row": "NOT_LIVE",
        },
        {
          "hints": [
            "The text may be sitting unsent in its composer. You may want to look at its Rex pane before retrying.",
            "To check its state, you can run:",
            "<run inspect id>",
          ],
          "row": "SEND_UNCERTAIN",
        },
        {
          "hints": [
            "The Rex server is not reachable; lak never starts it.",
          ],
          "row": "RUNTIME_UNAVAILABLE",
        },
        {
          "hints": [
            "The agent may have started in session session:1 as pi. You may want to look there before retrying.",
          ],
          "row": "RUNTIME_ERROR after launch",
        },
      ]
    `)
  })
})
