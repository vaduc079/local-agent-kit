import type { BlockedKind, State, WaitOutput, WaitReason } from "./model.js"

/** Typed next step (§5). Entry points render it: CLI syntax in `agent/cli.ts`, MCP in `agent/mcp.ts`. */
export type NextStep =
  | {
      readonly _tag: "Run"
      readonly verb: "wait" | "send" | "close" | "inspect"
      readonly id: string
      /** Only for `wait`. Null or absent drops the flag or property. */
      readonly since?: string | null
    }
  | { readonly _tag: "Say"; readonly text: string }

/** What a verb or error produced, with the facts its next steps need. */
export type Outcome =
  | { readonly _tag: "New"; readonly id: string; readonly since: string }
  | { readonly _tag: "Send"; readonly id: string; readonly since: string }
  | { readonly _tag: "Close" }
  | { readonly _tag: "Wait"; readonly id: string; readonly result: WaitOutput; readonly inputSince: string | null }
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

const run = (verb: "wait" | "send" | "close" | "inspect", id: string, since?: string | null): NextStep =>
  since === undefined ? { _tag: "Run", verb, id } : { _tag: "Run", verb, id, since }
const say = (text: string): NextStep => ({ _tag: "Say", text })

const blockedSteps = (id: string, kind: BlockedKind | undefined, stateAt: string | null): ReadonlyArray<NextStep> => [
  say(
    `It waits for an answer at ${kind === undefined ? "a" : `a ${kind}`} prompt. Answer it in its Rex pane; send is refused while blocked.`,
  ),
  run("wait", id, stateAt),
]

const exitedSteps = (id: string, exitCode: number | undefined): ReadonlyArray<NextStep> => [
  say(`Its CLI quit${exitCode === undefined ? "" : ` with exit code ${exitCode}`}. Read its output.`),
  run("close", id),
]

const finishedSteps = (id: string): ReadonlyArray<NextStep> => [
  say("Check its output your own way."),
  run("send", id),
  run("close", id),
]

/** A lifecycle state seen by `wait` (as the woken reason) or by `inspect`. */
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
      return finishedSteps(id)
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
      return [run("close", e.id)]
    case "SEND_UNCERTAIN":
      return [
        say("The text may sit unsent in its composer. Look at its Rex pane before retrying."),
        run("inspect", e.id),
      ]
    case "RUNTIME_UNAVAILABLE":
      return [say("The Rex server is not reachable. lak never starts it.")]
    case "RUNTIME_ERROR":
      return e.launched === undefined
        ? []
        : [
            say(
              `The agent may have started in session ${e.launched.session} as ${e.launched.label}. Look there before retrying.`,
            ),
          ]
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
      return [run("wait", o.id, o.since)]
    case "Close":
      return []
    case "Wait": {
      const r = o.result
      if (r.status === "timed_out") return [run("wait", o.id, o.inputSince)]
      return stateSteps(o.id, r.reason, r.kind, r.state_at, r.exit_code)
    }
    case "Inspect":
      return o.state === "idle" || o.state === "working"
        ? [run("wait", o.id, o.readAt)]
        : stateSteps(o.id, o.state, o.kind, o.state_at, o.exit_code)
    case "Error":
      return errorSteps(o.error)
  }
}
