import { Data, Effect, Stdio, Stream } from "effect"
import { CliConfig, CliError, CliOutput, Command, GlobalFlag } from "effect/cli"
import type { ErrorPayload } from "./error-payload.js"

export class CliFailure extends Data.TaggedError("CliFailure")<{
  readonly exit: number
  readonly payload: ErrorPayload
}> {}

export class TimedOut extends Data.TaggedError("TimedOut") {}

export const writeLine = (sink: "stdout" | "stderr", value: unknown) =>
  Effect.gen(function* () {
    const stdio = yield* Stdio.Stdio
    yield* Stream.run(Stream.make(`${JSON.stringify(value)}\n`), stdio[sink]())
  }).pipe(Effect.orDie)

/**
 * Help (asked for, or a bare command with no subcommand) and `--version` only; every other CLI error
 * becomes one JSON line on stderr. With `renderErrors` on, Effect sends a parse error as
 * `InvalidInvocation`, which this drops, so `Help` is only ever a real help request. A bare command
 * still fails, with a `ShowHelp` that has no errors, after its help is printed.
 */
const presenter = CliOutput.layerPresenter({
  present: (event) =>
    event._tag === "Help" || event._tag === "Version" ? CliOutput.defaultPresenter.present(event) : Effect.void,
})

const report = (failure: CliFailure) => Effect.as(writeLine("stderr", failure.payload), failure.exit)

const cliConfig = CliConfig.layer({ builtIns: [GlobalFlag.Help, GlobalFlag.Version] })

export const runCli = <Name extends string, Input, R, ContextInput>(
  command: Command.Command<Name, Input, ContextInput, CliFailure | TimedOut, R>,
  args: ReadonlyArray<string>,
) =>
  Command.runWith(command, { version: "0.0.0" })(args).pipe(
    Effect.as(0),
    Effect.catch((e) => {
      if (e instanceof TimedOut) return Effect.succeed(3)
      if (!CliError.isCliError(e)) return report(e)
      const errors = e._tag === "ShowHelp" ? e.errors : [e]
      if (errors.length === 0) return Effect.succeed(0)
      // Every feature's code set has INVALID_ARGUMENT, with exit 2 and no hints.
      const message = errors.map((x) => x.message).join("; ")
      return report(new CliFailure({ exit: 2, payload: { code: "INVALID_ARGUMENT", message, hints: [] } }))
    }),
    Effect.provide([presenter, cliConfig]),
  )
