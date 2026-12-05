import { Effect, Layer, Stream } from "effect"
import { agentError, type AgentError } from "../../agent/domain/errors.js"
import type { RuntimeInfo } from "../../agent/domain/model.js"
import { type Gone, Runtime } from "../../agent/Runtime.js"
import { RexClient, type RexError } from "./RexClient.js"

const toAgentError = (e: RexError): AgentError => {
  switch (e.kind) {
    case "not_found":
      return agentError({ code: "NOT_FOUND" }, e.message)
    case "unavailable":
      return agentError({ code: "RUNTIME_UNAVAILABLE" }, e.message)
    case "failed":
      return agentError({ code: "RUNTIME_ERROR" }, e.message)
  }
}

export const rexRuntimeLayer: Layer.Layer<Runtime, never, RexClient> = Layer.effect(
  Runtime,
  Effect.gen(function* () {
    const rex = yield* RexClient
    return Runtime.of({
      locate: (id) =>
        rex.blockInspect(id).pipe(
          Effect.map((b): RuntimeInfo | Gone => ({
            name: "rex",
            session: b.session_id,
            window: b.window_id,
            block: id,
          })),
          Effect.catchTag("RexError", (e) =>
            e.kind === "not_found" ? Effect.succeed<RuntimeInfo | Gone>({ gone: true }) : Effect.fail(e),
          ),
          Effect.mapError(toAgentError),
        ),

      launch: ({ session, cwd, label, argv }) =>
        Effect.gen(function* () {
          const window = yield* rex
            .windowNew({ session, cwd, label, argv })
            .pipe(
              Effect.mapError((e) =>
                agentError(
                  { code: "RUNTIME_ERROR", launched: { session, label } },
                  `${e.message} (the agent may have started in session ${session} as ${label})`,
                ),
              ),
            )
          yield* Effect.ignore(rex.muteWindow(session, window.window_id))
          return { name: "rex", session, window: window.window_id, block: window.block_id } as const
        }),

      read: (at) => rex.readState(at.session, at.block).pipe(Effect.mapError(toAgentError)),

      watch: (at) => rex.watchBlock(at.session, at.block).pipe(Stream.mapError(toAgentError)),

      typeText: (at, text) => rex.sendText(at.session, at.block, text).pipe(Effect.mapError(toAgentError)),

      submitText: (at, text) => rex.submitText(at.session, at.block, text).pipe(Effect.mapError(toAgentError)),

      close: (id) =>
        rex.blockClose(id).pipe(
          Effect.as<Gone | undefined>(undefined),
          Effect.catchTag("RexError", (e) =>
            e.kind === "not_found" ? Effect.succeed<Gone | undefined>({ gone: true }) : Effect.fail(e),
          ),
          Effect.mapError(toAgentError),
        ),
    })
  }),
)
