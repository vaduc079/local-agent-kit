import { Clock, Duration, Effect, Result, Stream } from "effect"
import { formatTimestamp, nowMicros, parseTimestamp } from "../shared/time.js"
import { deriveState, type RexRead } from "./domain/derive-state.js"
import { agentError, type AgentError } from "./domain/errors.js"
import type { BlockedKind, State, WaitInput, WaitReason } from "./domain/model.js"
import { nextSteps, type NextStep } from "./domain/next-steps.js"
import { decideWake, wakeOnEvent, type WakeDecision } from "./domain/wake-rule.js"
import { Runtime } from "./Runtime.js"

const RESTART_DELAY = Duration.seconds(1)
const OUTAGE_BUDGET_MS = 30_000

type Wake = Extract<WakeDecision, { readonly wake: true }>

/** The §4 output without `hints`: the entry point renders `next`. */
export type WaitDone =
  | {
      readonly status: "woke"
      readonly reason: WaitReason
      readonly state: State
      readonly state_at: string | null
      readonly kind?: BlockedKind
      readonly exit_code?: number
      readonly since: string
      readonly next: ReadonlyArray<NextStep>
    }
  | {
      readonly status: "timed_out"
      readonly reason: null
      /** From the latest snapshot; null when none was read. */
      readonly state: State | null
      readonly state_at: string | null
      readonly since: string | null
      readonly next: ReadonlyArray<NextStep>
    }

const closedAt = (now: number): Wake => ({
  wake: true,
  reason: "closed",
  state: "closed",
  state_at: null,
  since: now,
})

/** §4 Loop and Outage budget: one snapshot, then each event judged alone, restarting the watch after a failure. */
export const wait = (input: WaitInput): Effect.Effect<WaitDone, AgentError, Runtime> =>
  Effect.gen(function* () {
    const runtime = yield* Runtime
    const since = yield* Result.match(input.since === undefined ? Result.succeed(null) : parseTimestamp(input.since), {
      onFailure: (e) => Effect.fail(agentError({ code: "INVALID_ARGUMENT" }, e.message)),
      onSuccess: (us) => Effect.succeed(us),
    })
    const sinceOut = since === null ? null : formatTimestamp(since)
    const startedAt = yield* Clock.currentTimeMillis
    const deadlineAt = startedAt + Duration.toMillis(input.timeout)

    let workingAt: number | null = null
    let latest: { readonly state: State; readonly state_at: number | null } | null = null
    // Set by a watch's first snapshot; a watch that then stays up 30 s resets the outage budget.
    let upSince: number | null = null
    let budgetStart: number | null = null

    const woke = (w: Wake): WaitDone => {
      const state_at = w.state_at === null ? null : formatTimestamp(w.state_at)
      const result = {
        status: "woke",
        reason: w.reason,
        state_at,
        ...(w.kind === undefined ? {} : { kind: w.kind }),
        ...(w.exit_code === undefined ? {} : { exit_code: w.exit_code }),
      } as const
      return {
        ...result,
        state: w.state,
        since: formatTimestamp(w.since),
        next: nextSteps({ _tag: "Wait", id: input.id, result }),
      }
    }

    const timedOut = (): WaitDone => ({
      status: "timed_out",
      reason: null,
      state: latest?.state ?? null,
      state_at: latest?.state_at == null ? null : formatTimestamp(latest.state_at),
      since: sinceOut,
      next: nextSteps({ _tag: "Wait", id: input.id, result: { status: "timed_out", since: sinceOut } }),
    })

    // A failure here is an outage; a missing block is a wake.
    const attempt: Effect.Effect<Wake, AgentError> = Effect.gen(function* () {
      upSince = null
      const at = yield* runtime.locate(input.id)
      if ("gone" in at) return closedAt(yield* nowMicros)
      const requestedAt = yield* nowMicros
      let wake: Wake | null = null
      yield* runtime.watch(at).pipe(
        Stream.runForEachWhile((obs) =>
          Effect.gen(function* () {
            if (obs.type === "error") return yield* agentError({ code: "RUNTIME_ERROR" }, obs.message)
            if (obs.type === "snapshot") {
              upSince ??= yield* Clock.currentTimeMillis
              const derived = deriveState(obs as RexRead)
              latest = { state: derived.state, state_at: derived.state_at }
              if (derived.root?.state === "working") workingAt = Math.max(workingAt ?? derived.root.at, derived.root.at)
              const decision = decideWake({ derived, since, requestedAt, workingAt })
              if (decision.wake) wake = decision
              return !decision.wake
            }
            const decision = wakeOnEvent({ event: obs, since, workingAt, now: yield* nowMicros })
            workingAt = decision.workingAt
            if (decision.wake) wake = decision
            return !decision.wake
          }),
        ),
      )
      if (wake === null) return yield* agentError({ code: "RUNTIME_ERROR" }, "the watch ended without a wake")
      return wake
    }).pipe(
      Effect.catchIf(
        (e) => e.code === "NOT_FOUND",
        () => Effect.map(nowMicros, closedAt),
      ),
    )

    const loop = Effect.gen(function* () {
      while (true) {
        const result = yield* Effect.result(attempt)
        if (Result.isSuccess(result)) return woke(result.success)
        const now = yield* Clock.currentTimeMillis
        if (upSince !== null && now - upSince >= OUTAGE_BUDGET_MS) budgetStart = null
        if (budgetStart === null) budgetStart = now
        else if (now - budgetStart >= OUTAGE_BUDGET_MS) {
          return now >= deadlineAt ? timedOut() : yield* result.failure
        }
        yield* Effect.sleep(RESTART_DELAY)
      }
    })

    return yield* loop.pipe(Effect.timeoutOrElse({ duration: input.timeout, orElse: () => Effect.sync(timedOut) }))
  })
