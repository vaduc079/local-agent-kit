import { Context, Data, Effect, Fiber, Layer, Result, Schema, Stream } from "effect"
import { ChildProcess } from "effect/process"
import { ChildProcessSpawner } from "effect/process/ChildProcessSpawner"
import { Observation, RexSnapshot } from "../../shared/rex-wire.js"

export class RexError extends Data.TaggedError("RexError")<{
  readonly kind: "not_found" | "unavailable" | "failed"
  readonly message: string
}> {}

type ReadResult = RexSnapshot | { readonly gone: true }

interface BlockLocation {
  readonly session_id: string
  readonly window_id: string
}

interface WindowNewInput {
  readonly session: string
  readonly cwd: string
  readonly label: string
  readonly argv: ReadonlyArray<string>
}

export interface RexClientShape {
  /** Finds a block's session and window from its id alone, so also from another session. */
  readonly blockInspect: (id: string) => Effect.Effect<BlockLocation, RexError>
  readonly windowNew: (
    input: WindowNewInput,
  ) => Effect.Effect<{ readonly window_id: string; readonly block_id: string }, RexError>
  readonly muteWindow: (session: string, window: string) => Effect.Effect<void, RexError>
  readonly sendText: (session: string, block: string, text: string) => Effect.Effect<void, RexError>
  /** Pastes the text and presses Enter as one input, so nothing can land between them. */
  readonly submitText: (session: string, block: string, text: string) => Effect.Effect<void, RexError>
  readonly blockClose: (id: string) => Effect.Effect<void, RexError>
  readonly readState: (session: string, block: string) => Effect.Effect<ReadResult, RexError>
  /** `wait-agent.lua` lines. Exit 0 ends the stream; a failing exit or an undecodable line fails it. */
  readonly watchBlock: (session: string, block: string) => Stream.Stream<Observation, RexError>
}

export class RexClient extends Context.Service<RexClient, RexClientShape>()("lak/integrations/rex/RexClient") {}

/** The `.lua` files sit next to this module: in `src/…` under test, in `dist/…` once built. */
const script = (name: string): string => `${import.meta.dirname}/${name}`

const PASTE_START = "\u001b[200~"
const PASTE_END = "\u001b[201~"

const failed = (message: string): RexError => new RexError({ kind: "failed", message })

const withStdout = (message: string, stdout: string): string =>
  stdout === "" ? message : `${message}; stdout: ${stdout}`

const exitError = (code: number, stderr: string, stdout = ""): RexError =>
  new RexError({
    kind: code === 3 ? "not_found" : code === 4 ? "unavailable" : "failed",
    message: withStdout(`rex exited ${code}: ${stderr.trim()}`, stdout),
  })

const BlockInspect = Schema.Struct({
  session_id: Schema.String,
  block: Schema.Struct({ window_id: Schema.String }),
})
const WindowNew = Schema.Struct({ window_id: Schema.String, block_ids: Schema.NonEmptyArray(Schema.String) })
const Clients = Schema.Struct({
  clients: Schema.Array(
    Schema.Struct({
      client_id: Schema.String,
      info: Schema.optionalKey(Schema.Struct({ kind: Schema.String })),
      session_ids: Schema.optionalKey(Schema.NullOr(Schema.Array(Schema.String))),
    }),
  ),
})
const ReadStateEntry = Schema.Union([
  RexSnapshot,
  Schema.Struct({ gone: Schema.Literal(true) }),
  Schema.Struct({ error: Schema.Struct({ code: Schema.String, message: Schema.String }) }),
])
const ReadStateOutput = Schema.Record(Schema.String, ReadStateEntry)

const decodeJson =
  <S extends Schema.Constraint>(what: string, schema: S) =>
  (stdout: string): Effect.Effect<S["Type"], RexError, S["DecodingServices"]> =>
    Schema.decodeEffect(Schema.fromJsonString(schema))(stdout).pipe(
      Effect.mapError((e) => failed(`undecodable ${what} output: ${e.message}; stdout: ${stdout}`)),
    )

const text = <E>(bytes: Stream.Stream<Uint8Array, E>) => Stream.mkString(Stream.decodeText(bytes))

const command = (args: ReadonlyArray<string>, stdin?: string) =>
  ChildProcess.make("rex", ["--autostart=false", ...args], {
    stdin: stdin === undefined ? "ignore" : Stream.make(new TextEncoder().encode(stdin)),
  })

export const rexClientLayer: Layer.Layer<RexClient, never, ChildProcessSpawner> = Layer.effect(
  RexClient,
  Effect.gen(function* () {
    const spawner = yield* ChildProcessSpawner

    const exec = (args: ReadonlyArray<string>, stdin?: string): Effect.Effect<string, RexError> =>
      Effect.scoped(
        Effect.gen(function* () {
          const handle = yield* spawner.spawn(command(args, stdin))
          // A signal fails `exitCode`; keep it as a value so stdout still reaches the error.
          const [stdout, stderr, exit] = yield* Effect.all(
            [text(handle.stdout), text(handle.stderr), Effect.result(handle.exitCode)],
            { concurrency: "unbounded" },
          )
          if (Result.isFailure(exit)) return yield* failed(withStdout(exit.failure.message, stdout))
          return exit.success === 0 ? stdout : yield* exitError(exit.success, stderr, stdout)
        }),
      ).pipe(Effect.mapError((e) => (e._tag === "RexError" ? e : failed(e.message))))

    return RexClient.of({
      blockInspect: (id) =>
        exec(["block", "inspect", "-s", id, "--json", "--", id]).pipe(
          Effect.flatMap(decodeJson("rex block inspect", BlockInspect)),
          Effect.map((b) => ({ session_id: b.session_id, window_id: b.block.window_id })),
        ),

      windowNew: ({ session, cwd, label, argv }) =>
        exec([
          "window",
          "new",
          "-s",
          session,
          "--focus=false",
          "--keep-open",
          "--interactive",
          "--json",
          "-c",
          cwd,
          label,
          "--",
          ...argv,
        ]).pipe(
          Effect.flatMap(decodeJson("rex window new", WindowNew)),
          Effect.map((w) => ({ window_id: w.window_id, block_id: w.block_ids[0] })),
        ),

      muteWindow: (session, window) =>
        exec(["client", "ls", "--json"]).pipe(
          Effect.flatMap(decodeJson("rex client ls", Clients)),
          Effect.flatMap(({ clients }) =>
            Effect.forEach(
              clients.filter((c) => c.info?.kind === "app" && (c.session_ids ?? []).includes(session)),
              (c) =>
                Effect.ignore(exec(["-C", c.client_id, "do", "client.tab.mute", "muted=true", `window_id=${window}`])),
              { concurrency: 1, discard: true },
            ),
          ),
        ),

      sendText: (session, block, body) =>
        exec(
          ["send", "-s", session, "-b", block],
          body.includes("\n") ? `${PASTE_START}${body}${PASTE_END}` : body,
        ).pipe(Effect.asVoid),

      submitText: (session, block, body) =>
        exec(["send", "--submit", "-s", session, "-b", block], body).pipe(Effect.asVoid),

      blockClose: (id) => exec(["block", "close", "-s", id, "--", id]).pipe(Effect.asVoid),

      readState: (session, block) =>
        exec([
          "do",
          "-s",
          session,
          "-b",
          block,
          script("read-state.lua"),
          "--args",
          JSON.stringify({ blocks: [{ session, block }] }),
        ]).pipe(
          Effect.flatMap(decodeJson("read-state", ReadStateOutput)),
          Effect.flatMap((keyed) => {
            const entry = keyed[block]
            if (entry === undefined) return Effect.fail(failed(`read-state.lua returned no entry for ${block}`))
            if ("error" in entry)
              return Effect.fail(failed(`read-state.lua: ${entry.error.code}: ${entry.error.message}`))
            return Effect.succeed(entry)
          }),
        ),

      watchBlock: (session, block) =>
        Stream.unwrap(
          Effect.gen(function* () {
            const handle = yield* spawner.spawn(
              command([
                "do",
                "--fail-fast",
                "-s",
                session,
                "-b",
                block,
                script("wait-agent.lua"),
                "--args",
                JSON.stringify({ session, block }),
              ]),
            )
            const stderr = yield* Effect.forkScoped(text(handle.stderr))
            const observations = handle.stdout.pipe(
              Stream.decodeText,
              Stream.splitLines,
              Stream.filter((line) => line !== ""),
              Stream.mapEffect(decodeJson("wait-agent.lua line", Observation)),
            )
            const exitCheck = Effect.gen(function* () {
              const code = yield* handle.exitCode
              if (code !== 0) return yield* exitError(code, yield* Fiber.join(stderr))
            })
            return Stream.concat(observations, Stream.drain(Stream.fromEffect(exitCheck)))
          }),
        ).pipe(Stream.mapError((e) => (e._tag === "RexError" ? e : failed(e.message)))),
    })
  }),
)
