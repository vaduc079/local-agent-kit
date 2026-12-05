import { type Duration, Effect, Layer, Stream } from "effect"
import { AgentError } from "../../src/agent/domain/errors.js"
import type { Observation, RuntimeInfo } from "../../src/agent/domain/model.js"
import type { RexRead } from "../../src/agent/domain/derive-state.js"
import { type Gone, Runtime, type RuntimeShape } from "../../src/agent/Runtime.js"

export type Step<A> = A | AgentError

/** What one `watch` call does. A `delay` sleeps on the (Test)Clock before the next observation. */
export interface WatchScript {
  readonly events: ReadonlyArray<Observation | { readonly delay: Duration.Input }>
  /** `"exit"`: the stream ends (rex exit 0). `"open"`: it stays open. An `AgentError`: the stream fails. */
  readonly ending: "exit" | "open" | AgentError
}

/**
 * Per-method call sequences: call N takes entry N, and the last entry repeats. A method with no script
 * dies when called. `watch` takes one `WatchScript` per call, so a restart is the next entry.
 */
export interface RuntimeScript {
  readonly locate?: ReadonlyArray<Step<RuntimeInfo | Gone>>
  readonly launch?: ReadonlyArray<Step<RuntimeInfo>>
  readonly read?: ReadonlyArray<Step<RexRead>>
  readonly watch?: ReadonlyArray<WatchScript>
  readonly typeText?: ReadonlyArray<Step<void>>
  readonly submitText?: ReadonlyArray<Step<void>>
  readonly close?: ReadonlyArray<Step<Gone | undefined>>
}

interface RuntimeCall {
  readonly method: keyof RuntimeShape
  readonly args: ReadonlyArray<unknown>
}

interface WatchRecord {
  /** True once the stream's scope closed (end, failure or interruption). */
  closed: boolean
}

const nth = <A>(method: string, steps: ReadonlyArray<A> | undefined, call: number): A => {
  if (steps === undefined || steps.length === 0) throw new Error(`FakeRuntime.${method} is not scripted`)
  return steps[Math.min(call, steps.length - 1)]!
}

const outcome = <A>(step: Step<A>): Effect.Effect<A, AgentError> =>
  step instanceof AgentError ? Effect.fail(step) : Effect.succeed(step)

export const makeFakeRuntime = (script: RuntimeScript) => {
  const calls: Array<RuntimeCall> = []
  const watches: Array<WatchRecord> = []
  const counts = new Map<string, number>()

  const step = <A>(
    method: Exclude<keyof RuntimeScript, "watch">,
    steps: ReadonlyArray<Step<A>> | undefined,
    args: ReadonlyArray<unknown>,
  ) =>
    Effect.suspend(() => {
      calls.push({ method, args })
      const call = counts.get(method) ?? 0
      counts.set(method, call + 1)
      return outcome(nth(method, steps, call))
    })

  const runtime: RuntimeShape = {
    locate: (id) => step("locate", script.locate, [id]),
    launch: (input) => step("launch", script.launch, [input]),
    read: (at) => step("read", script.read, [at]),
    typeText: (at, text) => step("typeText", script.typeText, [at, text]),
    submitText: (at, text) => step("submitText", script.submitText, [at, text]),
    close: (id) => step("close", script.close, [id]),
    watch: (at) =>
      Stream.suspend(() => {
        calls.push({ method: "watch", args: [at] })
        const call = counts.get("watch") ?? 0
        counts.set("watch", call + 1)
        const { events, ending } = nth("watch", script.watch, call)
        const record: WatchRecord = { closed: false }
        watches.push(record)
        const tail: Stream.Stream<never, AgentError> =
          ending === "exit" ? Stream.empty : ending === "open" ? Stream.never : Stream.fail(ending)
        return Stream.fromIterable(events).pipe(
          Stream.flatMap((e) =>
            "delay" in e ? Stream.drain(Stream.fromEffect(Effect.sleep(e.delay))) : Stream.succeed(e),
          ),
          Stream.concat(tail),
          Stream.ensuring(Effect.sync(() => (record.closed = true))),
        )
      }),
  }
  return { runtime, calls, watches, layer: Layer.succeed(Runtime, runtime) }
}
