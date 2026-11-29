import { describe, expect, it } from "@effect/vitest"
import { nextSteps, type ErrorOutcome, type NextStep, type Outcome } from "../../src/agent/domain/next-steps.js"
import type { WaitOutput, WaitReason } from "../../src/agent/domain/model.js"

const id = "block:1"
const T = "2026-11-28T01:15:02.120000Z"
const T2 = "2026-11-28T01:20:00.000000Z"

const run = (verb: "wait" | "send" | "close" | "inspect", since?: string | null): NextStep =>
  since === undefined ? { _tag: "Run", verb, id } : { _tag: "Run", verb, id, since }
const say = (text: string): NextStep => ({ _tag: "Say", text })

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

const CHECK = say("Check its output your own way.")
const blockedSay = (kind: string) =>
  say(`It waits for an answer at a ${kind} prompt. Answer it in its Rex pane; send is refused while blocked.`)
const finished = [CHECK, run("send"), run("close")]

describe("§5 outcome table", () => {
  it("new → wait(id, returned since)", () => expect(nextSteps({ _tag: "New", id, since: T })).toEqual([run("wait", T)]))
  it("send → wait(id, returned since)", () =>
    expect(nextSteps({ _tag: "Send", id, since: T })).toEqual([run("wait", T)]))

  it("wait woke done", () => expect(nextSteps(woke("done"))).toEqual(finished))
  it("wait woke error", () => expect(nextSteps(woke("error"))).toEqual(finished))
  it("wait woke aborted", () => expect(nextSteps(woke("aborted"))).toEqual(finished))

  it("wait woke blocked → wait from the blocked record's state_at (the blocked cursor)", () => {
    expect(nextSteps(woke("blocked", { kind: "permission" }))).toEqual([blockedSay("permission"), run("wait", T2)])
  })
  it("wait woke blocked with a null state_at → wait with a null since", () => {
    expect(nextSteps(woke("blocked", { kind: "question", state_at: null }))).toEqual([
      blockedSay("question"),
      run("wait", null),
    ])
  })
  it("inspect of blocked → same, from its state_at", () => {
    expect(nextSteps({ _tag: "Inspect", id, state: "blocked", state_at: T2, kind: "auth", readAt: T })).toEqual([
      blockedSay("auth"),
      run("wait", T2),
    ])
  })
  it("error BLOCKED → same, from the blocked record's state_at", () => {
    expect(nextSteps(err({ code: "BLOCKED", id, kind: "permission", state_at: T2 }))).toEqual([
      blockedSay("permission"),
      run("wait", T2),
    ])
    expect(nextSteps(err({ code: "BLOCKED", id, kind: "permission", state_at: null }))).toEqual([
      blockedSay("permission"),
      run("wait", null),
    ])
  })

  it("wait woke exited → say with exit code, close", () => {
    expect(nextSteps(woke("exited", { exit_code: 3, state_at: null }))).toEqual([
      say("Its CLI quit with exit code 3. Read its output."),
      run("close"),
    ])
  })
  it("inspect of exited → same", () => {
    expect(nextSteps({ _tag: "Inspect", id, state: "exited", state_at: null, exit_code: 0, readAt: T })).toEqual([
      say("Its CLI quit with exit code 0. Read its output."),
      run("close"),
    ])
  })

  it("wait woke closed → none", () => expect(nextSteps(woke("closed", { state_at: null }))).toEqual([]))
  it("close → none", () => expect(nextSteps({ _tag: "Close" })).toEqual([]))

  it("wait timed out → wait(id, input since)", () => {
    const result: WaitOutput = { status: "timed_out", reason: null, state: "working", state_at: T, since: T, hints: [] }
    expect(nextSteps({ _tag: "Wait", id, inputSince: T, result })).toEqual([run("wait", T)])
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
    expect(nextSteps({ _tag: "Wait", id, inputSince: null, result })).toEqual([run("wait", null)])
  })

  it("inspect of idle → wait(id, T_r)", () => {
    expect(nextSteps({ _tag: "Inspect", id, state: "idle", state_at: null, readAt: T })).toEqual([run("wait", T)])
  })
  it("inspect of working → wait(id, T_r)", () => {
    expect(nextSteps({ _tag: "Inspect", id, state: "working", state_at: T2, readAt: T })).toEqual([run("wait", T)])
  })
  it("inspect of done → as wait woke done", () => {
    expect(nextSteps({ _tag: "Inspect", id, state: "done", state_at: T2, readAt: T })).toEqual(finished)
  })
  it("inspect of error → as wait woke error", () => {
    expect(nextSteps({ _tag: "Inspect", id, state: "error", state_at: T2, readAt: T })).toEqual(finished)
  })

  it("NOT_LIVE → close", () => expect(nextSteps(err({ code: "NOT_LIVE", id }))).toEqual([run("close")]))
  it("SEND_UNCERTAIN → say, inspect", () => {
    expect(nextSteps(err({ code: "SEND_UNCERTAIN", id }))).toEqual([
      say("The text may sit unsent in its composer. Look at its Rex pane before retrying."),
      run("inspect"),
    ])
  })
  it("RUNTIME_UNAVAILABLE → say", () => {
    expect(nextSteps(err({ code: "RUNTIME_UNAVAILABLE" }))).toEqual([
      say("The Rex server is not reachable. lak never starts it."),
    ])
  })
  it("RUNTIME_ERROR from new after rex window new → say with session and label", () => {
    expect(nextSteps(err({ code: "RUNTIME_ERROR", launched: { session: "session:1", label: "pi" } }))).toEqual([
      say("The agent may have started in session session:1 as pi. Look there before retrying."),
    ])
  })

  it("RUNTIME_NOT_DETECTED, NOT_FOUND, other RUNTIME_ERROR, INVALID_ARGUMENT → none", () => {
    expect(nextSteps(err({ code: "RUNTIME_NOT_DETECTED" }))).toEqual([])
    expect(nextSteps(err({ code: "NOT_FOUND" }))).toEqual([])
    expect(nextSteps(err({ code: "RUNTIME_ERROR" }))).toEqual([])
    expect(nextSteps(err({ code: "INVALID_ARGUMENT" }))).toEqual([])
  })

  it("next steps are typed data, not rendered strings", () => {
    const steps = nextSteps({ _tag: "New", id, since: T })
    expect(steps[0]).toMatchObject({ _tag: "Run", verb: "wait" })
    expect(JSON.stringify(steps)).not.toContain("lak ")
  })
})
