import { Context, Effect, Layer } from "effect"
import { formatTimestamp, nowMicros } from "../shared/time.js"
import { deriveState, type Derived } from "./domain/derive-state.js"
import { agentError, type AgentError } from "./domain/errors.js"
import type {
  CloseInput,
  CloseOutput,
  InspectInput,
  InspectOutput,
  NewInput,
  NewOutput,
  SendInput,
  SendOutput,
  TypeInput,
  TypeOutput,
} from "./domain/model.js"
import { nextSteps, type NextStep } from "./domain/next-steps.js"
import { Harnesses } from "./Harness.js"
import { Runtime } from "./Runtime.js"

/** A verb's output without `hints`: the entry point renders `next` into them. */
export type WithNext<A extends { readonly hints: unknown }> = Omit<A, "hints"> & {
  readonly next: ReadonlyArray<NextStep>
}

export interface AgentsShape {
  /** `callerId` is the caller's own block id (`detectRuntime`); the new window opens in its session. */
  readonly new: (callerId: string, input: NewInput) => Effect.Effect<WithNext<NewOutput>, AgentError>
  readonly send: (input: SendInput) => Effect.Effect<WithNext<SendOutput>, AgentError>
  readonly type: (input: TypeInput) => Effect.Effect<WithNext<TypeOutput>, AgentError>
  readonly inspect: (input: InspectInput) => Effect.Effect<WithNext<InspectOutput>, AgentError>
  readonly close: (input: CloseInput) => Effect.Effect<WithNext<CloseOutput>, AgentError>
}

export class Agents extends Context.Service<Agents, AgentsShape>()("lak/agent/Agents") {}

const notFound = (id: string): AgentError =>
  agentError({ code: "NOT_FOUND" }, `No agent ${id}: its block is closed or the id is wrong.`)

const now = Effect.map(nowMicros, formatTimestamp)

const stateAt = (d: Derived): string | null => (d.state_at === null ? null : formatTimestamp(d.state_at))

export const agentsLayer: Layer.Layer<Agents, never, Runtime | Harnesses> = Layer.effect(
  Agents,
  Effect.gen(function* () {
    const runtime = yield* Runtime
    const harnesses = yield* Harnesses

    return Agents.of({
      new: (callerId, input) =>
        Effect.gen(function* () {
          const caller = yield* runtime.locate(callerId)
          if ("gone" in caller) {
            return yield* agentError({ code: "NOT_FOUND" }, `The calling block ${callerId} is gone.`)
          }
          const since = yield* now
          const cwd = input.cwd ?? (yield* Effect.sync(() => process.cwd()))
          const runtimeInfo = yield* runtime.launch({
            session: caller.session,
            cwd,
            label: input.label ?? input.harness,
            argv: harnesses.get(input.harness).start({ model: input.model, prompt: input.prompt }),
          })
          const id = runtimeInfo.block
          return { id, runtime: runtimeInfo, since, next: nextSteps({ _tag: "New", id, since }) }
        }),

      send: ({ id, message }) =>
        Effect.gen(function* () {
          const at = yield* runtime.locate(id)
          if ("gone" in at) return yield* notFound(id)
          const read = yield* runtime.read(at)
          if ("gone" in read) return yield* notFound(id)
          const derived = deriveState(read)
          if (derived.state === "blocked") {
            return yield* agentError(
              { code: "BLOCKED", id, kind: derived.kind, state_at: stateAt(derived) },
              `${id} is waiting at a prompt, so the text would answer it.`,
            )
          }
          if (derived.state === "exited") {
            return yield* agentError({ code: "NOT_LIVE", id }, `The CLI in ${id} has quit.`)
          }

          const since = yield* now
          const uncertain = (why: string) =>
            agentError({ code: "SEND_UNCERTAIN", id }, `The text may be typed in ${id} but was not submitted: ${why}`)
          const failed = (step: string) => (e: AgentError) => uncertain(`${step} failed: ${e.message}`)

          yield* runtime.typeText(at, message).pipe(Effect.mapError(failed("typing")))
          const recheck = yield* runtime.read(at).pipe(Effect.mapError(failed("the re-read")))
          const after = "gone" in recheck ? null : deriveState(recheck).state
          if (after === null || after === "blocked" || after === "exited") {
            return yield* uncertain(`the agent is ${after ?? "gone"} after typing.`)
          }
          yield* runtime
            .pressEnter(at)
            .pipe(
              Effect.mapError((e) =>
                agentError(
                  { code: "SEND_UNCERTAIN", id },
                  `The text was typed in ${id} but submission could not be confirmed: Enter failed: ${e.message}`,
                ),
              ),
            )
          return { id, since, next: nextSteps({ _tag: "Send", id, since }) }
        }),

      type: ({ id, text }) =>
        Effect.gen(function* () {
          const at = yield* runtime.locate(id)
          if ("gone" in at) return yield* notFound(id)
          const since = yield* now
          yield* runtime.typeText(at, text)
          return { id, since, next: nextSteps({ _tag: "Type", id, since }) }
        }),

      inspect: ({ id }) =>
        Effect.gen(function* () {
          const at = yield* runtime.locate(id)
          if ("gone" in at) return yield* notFound(id)
          const readAt = yield* now
          const read = yield* runtime.read(at)
          if ("gone" in read) return yield* notFound(id)
          const d = deriveState(read)
          const out = {
            id,
            runtime: at,
            state: d.state,
            state_at: stateAt(d),
            ...(d.kind === undefined ? {} : { kind: d.kind }),
            ...(d.exit_code === undefined ? {} : { exit_code: d.exit_code }),
            ...(d.app === undefined ? {} : { app: d.app }),
            ...(d.msg === undefined ? {} : { msg: d.msg }),
          }
          return { ...out, next: nextSteps({ _tag: "Inspect", ...out, readAt }) }
        }),

      // One runtime call, no locate first: a block closed by someone else just before is NOT_FOUND too.
      close: ({ id }) =>
        Effect.flatMap(runtime.close(id), (gone) =>
          gone === undefined ? Effect.succeed({ id, next: nextSteps({ _tag: "Close" }) }) : notFound(id),
        ),
    })
  }),
)
