import { resolve } from "node:path"
import { Data, Effect, type Layer, Option, Result, Schema, Stdio, Stream } from "effect"
import { Argument, CliConfig, CliError, CliOutput, Command, Flag, GlobalFlag } from "effect/cli"
import type { ChildProcessSpawner } from "effect/process/ChildProcessSpawner"
import { Agents } from "./Agents.js"
import { type AgentError, agentError } from "./domain/errors.js"
import { CloseInput, InspectInput, NewInput, SendInput, TypeInput, WaitInput } from "./domain/model.js"
import type { NextStep } from "./domain/next-steps.js"
import type { Runtime } from "./Runtime.js"
import { wait } from "./wait.js"

export type DetectedServices = Result.Result<
  { readonly callerId: string; readonly layer: Layer.Layer<Agents | Runtime, never, ChildProcessSpawner> },
  AgentError
>

const renderCliStep = (step: NextStep): ReadonlyArray<string> => {
  if (step._tag === "Say") return [step.text]
  const command =
    step.verb === "wait"
      ? `lak agent wait ${step.id}${step.since == null ? "" : ` --since ${step.since}`}`
      : step.verb === "send" || step.verb === "type"
        ? `lak agent ${step.verb} ${step.id} -- <text>`
        : `lak agent ${step.verb} ${step.id}`
  return [step.text, command]
}

class TimedOut extends Data.TaggedError("TimedOut") {}

const writeLine = (sink: "stdout" | "stderr", value: unknown) =>
  Effect.gen(function* () {
    const stdio = yield* Stdio.Stdio
    yield* Stream.run(Stream.make(`${JSON.stringify(value)}\n`), stdio[sink]())
  }).pipe(Effect.orDie)

const printOutput = ({ next, ...out }: { readonly next: ReadonlyArray<NextStep> }) =>
  writeLine("stdout", { ...out, hints: next.flatMap(renderCliStep) })

const decode = <S extends Schema.Decoder<unknown>>(schema: S, raw: unknown) =>
  Schema.decodeUnknownEffect(schema)(raw).pipe(
    Effect.mapError((e) => agentError({ code: "INVALID_ARGUMENT" }, e.message)),
  )

/** All of stdin, without the one trailing newline that `echo` and heredocs add. */
const readStdin = Effect.gen(function* () {
  const stdio = yield* Stdio.Stdio
  return yield* stdio.stdin.pipe(Stream.decodeText(), Stream.mkString)
}).pipe(
  Effect.map((text) => text.replace(/\r?\n$/u, "")),
  Effect.mapError((e) => agentError({ code: "INVALID_ARGUMENT" }, `Could not read stdin: ${e.message}`)),
)

const idArg = Argument.String("id").pipe(Argument.withDescription("The agent's id, as `new` printed it."))

export const agentCommand = (detected: DetectedServices) => {
  const onRuntime = <A, R>(use: (callerId: string) => Effect.Effect<A, AgentError, R>) =>
    Result.match(detected, {
      onFailure: (e) => Effect.fail(e),
      onSuccess: ({ callerId, layer }) => Effect.provide(use(callerId), layer),
    })

  const newCommand = Command.make(
    "new",
    {
      harness: Flag.String("harness").pipe(Flag.withDescription("claude, codex or pi.")),
      model: Flag.String("model"),
      label: Flag.String("label").pipe(Flag.withDescription("Window title; defaults to the harness."), Flag.optional),
      cwd: Flag.String("cwd").pipe(Flag.withDescription("Defaults to the current directory."), Flag.optional),
      prompt: Argument.String("prompt").pipe(Argument.withDescription("The first prompt; put it after `--`.")),
    },
    ({ harness, model, label, cwd, prompt }) =>
      onRuntime((callerId) =>
        Effect.gen(function* () {
          const input = yield* decode(NewInput, {
            harness,
            model,
            prompt,
            ...(Option.isSome(label) ? { label: label.value } : {}),
            ...(Option.isSome(cwd) ? { cwd: cwd.value } : {}),
          })
          const out = yield* (yield* Agents).new(
            callerId,
            input.cwd === undefined ? input : { ...input, cwd: resolve(input.cwd) },
          )
          yield* printOutput(out)
        }),
      ),
  ).pipe(Command.withDescription("Start a CLI agent with a first prompt in a new terminal window."))

  const sendCommand = Command.make(
    "send",
    {
      id: idArg,
      text: Argument.String("text").pipe(
        Argument.withDescription(
          "The message; put it after `--`. Without it, stdin is read to EOF and one trailing newline is dropped.",
        ),
        Argument.optional,
      ),
    },
    ({ id, text }) =>
      onRuntime(() =>
        Effect.gen(function* () {
          const message = Option.isSome(text) ? text.value : yield* readStdin
          const input = yield* decode(SendInput, { id, message })
          yield* printOutput(yield* (yield* Agents).send(input))
        }),
      ),
  ).pipe(Command.withDescription("Type a message into an agent's prompt and press Enter."))

  const typeCommand = Command.make(
    "type",
    {
      id: idArg,
      text: Argument.String("text").pipe(
        Argument.withDescription(
          "The text; put it after `--`. A carriage return (\\r) presses Enter, except in text with a newline: that text is pasted, so type the \\r on its own.",
        ),
      ),
    },
    ({ id, text }) =>
      onRuntime(() =>
        Effect.gen(function* () {
          const input = yield* decode(TypeInput, { id, text })
          yield* printOutput(yield* (yield* Agents).type(input))
        }),
      ),
  ).pipe(
    Command.withDescription(
      "Type text into an agent's terminal as is, such as an answer to its prompt. Never presses Enter or checks its state.",
    ),
  )

  const waitCommand = Command.make(
    "wait",
    {
      id: idArg,
      since: Flag.String("since").pipe(Flag.withDescription("Wake only on a state newer than this."), Flag.optional),
      timeout: Flag.String("timeout").pipe(
        Flag.withDescription("Such as 90s, 30m or 2h; defaults to 2h."),
        Flag.optional,
      ),
    },
    ({ id, since, timeout }) =>
      Effect.gen(function* () {
        const out = yield* onRuntime(() =>
          Effect.flatMap(
            decode(WaitInput, {
              id,
              ...(Option.isSome(since) ? { since: since.value } : {}),
              ...(Option.isSome(timeout) ? { timeout: timeout.value } : {}),
            }),
            wait,
          ),
        )
        yield* printOutput(out)
        if (out.status === "timed_out") return yield* new TimedOut()
      }),
  ).pipe(Command.withDescription("Wait until an agent shows a new lifecycle state. Exits 0 woke, 3 timed out."))

  const inspectCommand = Command.make("inspect", { id: idArg }, ({ id }) =>
    onRuntime(() =>
      Effect.gen(function* () {
        const input = yield* decode(InspectInput, { id })
        yield* printOutput(yield* (yield* Agents).inspect(input))
      }),
    ),
  ).pipe(Command.withDescription("Show an agent's current lifecycle state."))

  const closeCommand = Command.make("close", { id: idArg }, ({ id }) =>
    onRuntime(() =>
      Effect.gen(function* () {
        const input = yield* decode(CloseInput, { id })
        yield* printOutput(yield* (yield* Agents).close(input))
      }),
    ),
  ).pipe(Command.withDescription("Close an agent's terminal, which ends its CLI."))

  return Command.make("agent").pipe(
    Command.withDescription("Start, message, wait on, inspect and close CLI agents."),
    Command.withSubcommands([newCommand, sendCommand, typeCommand, waitCommand, inspectCommand, closeCommand]),
  )
}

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

const reportError = (error: AgentError) => Effect.as(writeLine("stderr", error.payload(renderCliStep)), error.exit)

const cliConfig = CliConfig.layer({ builtIns: [GlobalFlag.Help, GlobalFlag.Version] })

export const runCli = <Name extends string, Input, R, ContextInput>(
  command: Command.Command<Name, Input, ContextInput, AgentError | TimedOut, R>,
  args: ReadonlyArray<string>,
) =>
  Command.runWith(command, { version: "0.0.0" })(args).pipe(
    Effect.as(0),
    Effect.catch((e) => {
      if (e instanceof TimedOut) return Effect.succeed(3)
      if (!CliError.isCliError(e)) return reportError(e)
      const errors = e._tag === "ShowHelp" ? e.errors : [e]
      if (errors.length === 0) return Effect.succeed(0)
      return reportError(agentError({ code: "INVALID_ARGUMENT" }, errors.map((x) => x.message).join("; ")))
    }),
    Effect.provide([presenter, cliConfig]),
  )
