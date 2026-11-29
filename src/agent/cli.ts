import { resolve } from "node:path"
import { Data, Effect, type Layer, Option, Result, Schema, Stdio, Stream } from "effect"
import { Argument, CliError, CliOutput, Command, Flag } from "effect/cli"
import type { ChildProcessSpawner } from "effect/process/ChildProcessSpawner"
import { Agents } from "./Agents.js"
import { AgentError, agentError } from "./domain/errors.js"
import { CloseInput, InspectInput, NewInput, SendInput, WaitInput } from "./domain/model.js"
import type { NextStep } from "./domain/next-steps.js"
import type { Runtime } from "./Runtime.js"
import { wait } from "./wait.js"

/** What the entry point detected: the caller's id and the services on its runtime, or `RUNTIME_NOT_DETECTED`. */
export type DetectedServices = Result.Result<
  { readonly callerId: string; readonly layer: Layer.Layer<Agents | Runtime, never, ChildProcessSpawner> },
  AgentError
>

/** CLI syntax for a next step (§5): a Run step gives its `text`, then the command alone. */
export const renderCliStep = (step: NextStep): ReadonlyArray<string> => {
  if (step._tag === "Say") return [step.text]
  const command =
    step.verb === "wait"
      ? `lak agent wait ${step.id}${step.since == null ? "" : ` --since ${step.since}`}`
      : step.verb === "send"
        ? `lak agent send ${step.id} -- <text>`
        : `lak agent ${step.verb} ${step.id}`
  return [step.text, command]
}

/** `wait` timed out: its output is printed, and the process exits 3. */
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

const someKey = <K extends string, A>(key: K, value: Option.Option<A>) =>
  Option.match(value, { onNone: () => ({}), onSome: (v) => ({ [key]: v }) as { [P in K]: A } })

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
  // Detection comes first, as in MCP: without a runtime nothing is decoded.
  const onRuntime = <A, R extends Agents | Runtime>(use: (callerId: string) => Effect.Effect<A, AgentError, R>) =>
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
      Effect.gen(function* () {
        const out = yield* onRuntime((callerId) =>
          Effect.gen(function* () {
            const input = yield* decode(NewInput, {
              harness,
              model,
              prompt,
              ...someKey("label", label),
              ...someKey(
                "cwd",
                Option.map(cwd, (dir) => resolve(dir)),
              ),
            })
            return yield* (yield* Agents).new(callerId, input)
          }),
        )
        yield* printOutput(out)
      }),
  ).pipe(Command.withDescription("Start a CLI agent with a first prompt in a new Rex window in your session."))

  const sendCommand = Command.make(
    "send",
    {
      id: idArg,
      text: Argument.String("text").pipe(
        Argument.withDescription("The message; put it after `--`. Without it, stdin is read."),
        Argument.optional,
      ),
    },
    ({ id, text }) =>
      Effect.gen(function* () {
        const message = yield* Option.match(text, {
          onSome: Effect.succeed,
          onNone: () => readStdin,
        })
        const out = yield* onRuntime(() =>
          Effect.gen(function* () {
            const input = yield* decode(SendInput, { id, message })
            return yield* (yield* Agents).send(input)
          }),
        )
        yield* printOutput(out)
      }),
  ).pipe(Command.withDescription("Type a message into an agent's prompt and press Enter."))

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
          Effect.flatMap(decode(WaitInput, { id, ...someKey("since", since), ...someKey("timeout", timeout) }), wait),
        )
        yield* printOutput(out)
        if (out.status === "timed_out") return yield* new TimedOut()
      }),
  ).pipe(Command.withDescription("Wait until an agent shows a new lifecycle state. Exits 0 woke, 3 timed out."))

  const inspectCommand = Command.make("inspect", { id: idArg }, ({ id }) =>
    Effect.gen(function* () {
      const out = yield* onRuntime(() =>
        Effect.gen(function* () {
          const input = yield* decode(InspectInput, { id })
          return yield* (yield* Agents).inspect(input)
        }),
      )
      yield* printOutput(out)
    }),
  ).pipe(Command.withDescription("Show an agent's current lifecycle state."))

  const closeCommand = Command.make("close", { id: idArg }, ({ id }) =>
    Effect.gen(function* () {
      const out = yield* onRuntime(() =>
        Effect.gen(function* () {
          const input = yield* decode(CloseInput, { id })
          return yield* (yield* Agents).close(input)
        }),
      )
      yield* printOutput(out)
    }),
  ).pipe(Command.withDescription("Close an agent's Rex pane. Closing a missing pane succeeds."))

  return Command.make("agent").pipe(
    Command.withDescription("Start, message, wait on, inspect and close CLI agents."),
    Command.withSubcommands([newCommand, sendCommand, waitCommand, inspectCommand, closeCommand]),
  )
}

/** Help and `--version` only; every other CLI error becomes one JSON line on stderr. */
const presenter = CliOutput.layerPresenter({
  present: (event) =>
    (event._tag === "Help" && event.reason === "Requested") || event._tag === "Version"
      ? CliOutput.defaultPresenter.present(event)
      : Effect.void,
})

const cliErrorMessage = (e: CliError.CliError): string => {
  const errors = e._tag === "ShowHelp" ? e.errors : [e]
  return errors.length === 0 ? "Missing command; see --help." : errors.map((x) => x.message).join("; ")
}

/** Runs `command` on `args` and returns the process exit code (§5). */
export const runCli = <Name extends string, Input, E, R, ContextInput>(
  command: Command.Command<Name, Input, ContextInput, E, R>,
  args: ReadonlyArray<string>,
) =>
  Command.runWith(command, { version: "0.0.0", renderErrors: false })(args).pipe(
    Effect.as(0),
    Effect.catch((e: unknown) => {
      if (e instanceof TimedOut) return Effect.succeed(3)
      const error = CliError.isCliError(e) ? agentError({ code: "INVALID_ARGUMENT" }, cliErrorMessage(e)) : e
      if (!(error instanceof AgentError)) return Effect.die(error)
      return Effect.as(writeLine("stderr", error.payload(renderCliStep)), error.exit)
    }),
    Effect.provide(presenter),
  )
