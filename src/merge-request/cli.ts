import { Effect, type Layer, Option, Schema } from "effect"
import { Argument, Command, Flag } from "effect/cli"
import type { ChildProcessSpawner } from "effect/process/ChildProcessSpawner"
import { CliFailure, TimedOut, writeLine } from "../shared/cli.js"
import { MrError } from "./domain/errors.js"
import { InspectInput, WatchInput } from "./domain/model.js"
import type { NextStep } from "./domain/next-steps.js"
import { MergeRequests } from "./MergeRequests.js"

const renderCliStep = (step: NextStep): ReadonlyArray<string> => {
  if (step._tag === "Say") return [step.text]
  if (step.verb === "inspect") return [step.text, `lak mr inspect ${step.url}`]
  return [step.text, `lak mr watch ${step.url} --since ${step.since}`]
}

const printOutput = ({ next, ...out }: { readonly next: ReadonlyArray<NextStep> }) =>
  writeLine("stdout", { ...out, hints: next.flatMap(renderCliStep) })

const decode = <S extends Schema.Decoder<unknown>>(schema: S, raw: unknown) =>
  Schema.decodeUnknownEffect(schema)(raw).pipe(
    Effect.mapError((e) => new MrError({ code: "INVALID_ARGUMENT", message: e.message })),
  )

const urlArg = Argument.String("url").pipe(
  Argument.withDescription("The merge request URL: https://gitlab.com/<group>/<project>/-/merge_requests/<iid>."),
)

/** `lak mr`: needs no terminal runtime. `services` reads merge requests from the forge. */
export const mrCommand = (services: Layer.Layer<MergeRequests, never, ChildProcessSpawner>) => {
  const run = <A, R>(effect: Effect.Effect<A, MrError, R>) =>
    effect.pipe(
      Effect.provide(services),
      Effect.mapError((e) => new CliFailure({ exit: e.exit, payload: e.payload })),
    )

  const inspectCommand = Command.make("inspect", { url: urlArg }, ({ url }) =>
    run(
      Effect.gen(function* () {
        const input = yield* decode(InspectInput, { url })
        yield* printOutput(yield* (yield* MergeRequests).inspect(input))
      }),
    ),
  ).pipe(Command.withDescription("Show a merge request's state, pipeline, threads and merge verdict now."))

  const watchCommand = Command.make(
    "watch",
    {
      url: urlArg,
      since: Flag.String("since").pipe(
        Flag.withDescription("Report only changes after this cursor; without it, after the first read."),
        Flag.optional,
      ),
      timeout: Flag.String("timeout").pipe(Flag.withDescription("Such as 30m or 2h; defaults to 2h."), Flag.optional),
      interval: Flag.String("interval").pipe(
        Flag.withDescription("How often to check, at least 10s; defaults to 60s."),
        Flag.optional,
      ),
    },
    ({ url, since, timeout, interval }) =>
      Effect.gen(function* () {
        const out = yield* run(
          Effect.gen(function* () {
            const input = yield* decode(WatchInput, {
              url,
              ...(Option.isSome(since) ? { since: since.value } : {}),
              ...(Option.isSome(timeout) ? { timeout: timeout.value } : {}),
              ...(Option.isSome(interval) ? { interval: interval.value } : {}),
            })
            return yield* (yield* MergeRequests).watch(input)
          }),
        )
        // `timed_out` is a result the caller needs, so it goes to stdout like a wake; only the exit differs.
        yield* printOutput(out)
        if (out.status === "timed_out") return yield* new TimedOut()
      }),
  ).pipe(
    Command.withDescription("Wait until a merge request changes, then print the changes. Exits 0 woke, 3 timed out."),
  )

  return Command.make("mr").pipe(
    Command.withAlias("merge-request"),
    Command.withDescription("Inspect and watch GitLab merge requests."),
    Command.withSubcommands([inspectCommand, watchCommand]),
  )
}
