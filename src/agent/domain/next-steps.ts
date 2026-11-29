import type { BlockedKind, State, WaitReason } from "./model.js"

/** Typed next step (§5). Entry points render it: CLI syntax in `agent/cli.ts`, MCP in `agent/mcp.ts`. */
export type NextStep =
  | {
      readonly _tag: "Run"
      readonly verb: "wait" | "send" | "close" | "inspect"
      readonly id: string
      /** Only for `wait`. Null or absent drops the flag or property. */
      readonly since?: string | null
      /** Entry-point neutral prose that introduces the command. */
      readonly text: string
    }
  | { readonly _tag: "Say"; readonly text: string }

export type WaitResult =
  | { readonly status: "timed_out"; readonly since: string | null }
  | {
      readonly status: "woke"
      readonly reason: WaitReason
      readonly kind?: BlockedKind | undefined
      readonly state_at: string | null
      readonly exit_code?: number | undefined
    }

export type Outcome =
  | { readonly _tag: "New"; readonly id: string; readonly since: string }
  | { readonly _tag: "Send"; readonly id: string; readonly since: string }
  | { readonly _tag: "Close" }
  | { readonly _tag: "Wait"; readonly id: string; readonly result: WaitResult }
  | {
      readonly _tag: "Inspect"
      readonly id: string
      readonly state: State
      readonly state_at: string | null
      readonly kind?: BlockedKind | undefined
      readonly exit_code?: number | undefined
      /** The clock read before the state read (`T_r`). */
      readonly readAt: string
    }
  | { readonly _tag: "Error"; readonly error: ErrorOutcome }

export type ErrorOutcome =
  | {
      readonly code: "BLOCKED"
      readonly id: string
      readonly kind?: BlockedKind | undefined
      readonly state_at: string | null
    }
  | { readonly code: "NOT_LIVE" | "SEND_UNCERTAIN"; readonly id: string }
  | {
      readonly code: "RUNTIME_ERROR"
      /** Set when `rex window new` was already issued. */
      readonly launched?: { readonly session: string; readonly label: string } | undefined
    }
  | { readonly code: "RUNTIME_UNAVAILABLE" | "RUNTIME_NOT_DETECTED" | "NOT_FOUND" | "INVALID_ARGUMENT" }

// Hint wording: edit here only. Order follows the §5 table.
const HINTS = {
  waitNext: "To wait until it finishes its turn or needs input, you can run:",
  turnEnded: (reason: "done" | "error" | "aborted") =>
    `Its turn ended (${reason}). You can check its output your own way.`,
  sendFollowUp: "To send a follow-up, you can run:",
  closeIt: "To close it, you can run:",
  blocked: (kind: BlockedKind | undefined) =>
    `It is waiting at ${kind === undefined ? "a" : `a ${kind}`} prompt, so send is refused until someone answers it in its Rex pane.`,
  waitMovesOn: "To wait until it moves on, you can run:",
  exited: (exitCode: number | undefined) =>
    `Its CLI quit${exitCode === undefined ? "" : ` with exit code ${exitCode}`}. You can read its output in its Rex pane.`,
  closePane: "To close the pane, you can run:",
  timedOut: "It has not finished yet. To keep waiting, you can run:",
  notLive: "Its CLI has quit. To close the pane, you can run:",
  sendUncertain:
    "The text may be sitting unsent in its composer. You may want to look at its Rex pane before retrying.",
  checkState: "To check its state, you can run:",
  rexUnreachable: "The Rex server is not reachable; lak never starts it.",
  maybeStarted: (session: string, label: string) =>
    `The agent may have started in session ${session} as ${label}. You may want to look there before retrying.`,
}

const run = (verb: "wait" | "send" | "close" | "inspect", id: string, text: string, since?: string | null): NextStep =>
  since === undefined ? { _tag: "Run", verb, id, text } : { _tag: "Run", verb, id, text, since }
const say = (text: string): NextStep => ({ _tag: "Say", text })

const blockedSteps = (id: string, kind: BlockedKind | undefined, stateAt: string | null): ReadonlyArray<NextStep> => [
  say(HINTS.blocked(kind)),
  run("wait", id, HINTS.waitMovesOn, stateAt),
]

const exitedSteps = (id: string, exitCode: number | undefined): ReadonlyArray<NextStep> => [
  say(HINTS.exited(exitCode)),
  run("close", id, HINTS.closePane),
]

const finishedSteps = (id: string, reason: "done" | "error" | "aborted"): ReadonlyArray<NextStep> => [
  say(HINTS.turnEnded(reason)),
  run("send", id, HINTS.sendFollowUp),
  run("close", id, HINTS.closeIt),
]

const stateSteps = (
  id: string,
  state: WaitReason | State,
  kind: BlockedKind | undefined,
  stateAt: string | null,
  exitCode: number | undefined,
): ReadonlyArray<NextStep> => {
  switch (state) {
    case "done":
    case "error":
    case "aborted":
      return finishedSteps(id, state)
    case "blocked":
      return blockedSteps(id, kind, stateAt)
    case "exited":
      return exitedSteps(id, exitCode)
    case "idle":
    case "working":
    case "closed":
      return []
  }
}

const errorSteps = (e: ErrorOutcome): ReadonlyArray<NextStep> => {
  switch (e.code) {
    case "BLOCKED":
      return blockedSteps(e.id, e.kind, e.state_at)
    case "NOT_LIVE":
      return [run("close", e.id, HINTS.notLive)]
    case "SEND_UNCERTAIN":
      return [say(HINTS.sendUncertain), run("inspect", e.id, HINTS.checkState)]
    case "RUNTIME_UNAVAILABLE":
      return [say(HINTS.rexUnreachable)]
    case "RUNTIME_ERROR":
      return e.launched === undefined ? [] : [say(HINTS.maybeStarted(e.launched.session, e.launched.label))]
    case "RUNTIME_NOT_DETECTED":
    case "NOT_FOUND":
    case "INVALID_ARGUMENT":
      return []
  }
}

/** The §5 outcome table. */
export const nextSteps = (o: Outcome): ReadonlyArray<NextStep> => {
  switch (o._tag) {
    case "New":
    case "Send":
      return [run("wait", o.id, HINTS.waitNext, o.since)]
    case "Close":
      return []
    case "Wait": {
      const r = o.result
      if (r.status === "timed_out") return [run("wait", o.id, HINTS.timedOut, r.since)]
      return stateSteps(o.id, r.reason, r.kind, r.state_at, r.exit_code)
    }
    case "Inspect":
      return o.state === "idle" || o.state === "working"
        ? [run("wait", o.id, HINTS.waitNext, o.readAt)]
        : stateSteps(o.id, o.state, o.kind, o.state_at, o.exit_code)
    case "Error":
      return errorSteps(o.error)
  }
}
