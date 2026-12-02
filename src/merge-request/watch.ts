import { Effect, Result, Schema } from "effect"
import { baselineOf, detectChanges } from "./domain/changes.js"
import { MrError } from "./domain/errors.js"
import { type Baseline, Cursor, type WatchInput, type WatchOutput } from "./domain/model.js"
import { nextSteps, type WithNext } from "./domain/next-steps.js"
import { Forge } from "./Forge.js"

const FAILURE_BUDGET = 3

const encodeCursor = (baseline: Baseline) => Schema.encodeEffect(Cursor)(baseline).pipe(Effect.orDie)

export const watch = ({
  url,
  since,
  timeout,
  interval,
}: WatchInput): Effect.Effect<WithNext<WatchOutput>, MrError, Forge> =>
  Effect.gen(function* () {
    const forge = yield* Forge
    let baseline: Baseline | null = since ?? null
    let readOnce = false
    let failures = 0
    let lastError: MrError | null = null

    const poll: Effect.Effect<WithNext<WatchOutput>, MrError> = Effect.gen(function* () {
      while (true) {
        const read = yield* Effect.result(forge.read(url, baseline?.notes_through?.at))
        if (Result.isFailure(read)) {
          lastError = read.failure
          failures += 1
          // Before any read succeeds, a bad or unknown merge request will not fix itself.
          const permanent = !readOnce && (lastError.code === "INVALID_ARGUMENT" || lastError.code === "NOT_FOUND")
          if (permanent || failures >= FAILURE_BUDGET) return yield* lastError
        } else {
          const mr = read.success
          readOnce = true
          failures = 0
          const { changes, next } = detectChanges(baseline ?? baselineOf(mr), mr)
          baseline = next
          if (changes.length > 0) {
            const cursor = yield* encodeCursor(next)
            const ended = changes.some((c) => c.kind === "ended")
            return {
              status: "woke",
              url: url.url,
              head: mr.head,
              changes,
              since: cursor,
              next: nextSteps({ _tag: "Woke", url: url.url, since: cursor, ended }),
            } as const
          }
        }
        yield* Effect.sleep(interval)
      }
    })

    const timedOut = Effect.gen(function* () {
      // No cursor to hand back: the caller learns why from the last error instead.
      if (baseline === null) {
        return yield* lastError ?? new MrError({ code: "FORGE_ERROR", message: "no read finished before the timeout" })
      }
      const cursor = yield* encodeCursor(baseline)
      return {
        status: "timed_out",
        url: url.url,
        since: cursor,
        next: nextSteps({ _tag: "TimedOut", url: url.url, since: cursor }),
      } as const
    })

    return yield* poll.pipe(Effect.timeoutOrElse({ duration: timeout, orElse: () => timedOut }))
  })
