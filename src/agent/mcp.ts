import { Effect, Layer, type Result, Schema } from "effect"
import { McpServer } from "effect/ai"
import { tool as mcpTool } from "../shared/mcp.js"
import type { AgentsShape, WithNext } from "./Agents.js"
import { agentError, type AgentError, ErrorPayload } from "./domain/errors.js"
import {
  CloseInput,
  CloseOutput,
  InspectInput,
  InspectOutput,
  NewInput,
  NewOutput,
  SendInput,
  SendOutput,
} from "./domain/model.js"
import type { NextStep } from "./domain/next-steps.js"

export interface Caller {
  readonly callerId: string
  readonly agents: AgentsShape
}

const command = (step: Extract<NextStep, { _tag: "Run" }>): string => {
  switch (step.verb) {
    // MCP has no wait tool, so a wait step renders as the CLI command.
    case "wait":
      return `lak agent wait ${step.id}${step.since == null ? "" : ` --since ${step.since}`}`
    case "send":
      return `agent_send ${JSON.stringify({ id: step.id, text: "<text>" })}`
    case "submit":
      return `agent_send ${JSON.stringify({ id: step.id, text: "<text>", submit: true })}`
    case "close":
    case "inspect":
      return `agent_${step.verb} ${JSON.stringify({ id: step.id })}`
  }
}

const renderHint = (step: NextStep): ReadonlyArray<string> =>
  step._tag === "Say" ? [step.text] : [step.text, command(step)]

const tool =
  <I, O extends { readonly hints: unknown }>(
    name: string,
    description: string,
    input: Schema.Decoder<I>,
    output: Schema.Schema<O>,
    run: (caller: Caller, input: I) => Effect.Effect<WithNext<O>, AgentError>,
  ) =>
  (caller: Result.Result<Caller, AgentError>) =>
    mcpTool({
      name,
      description,
      input,
      output,
      error: ErrorPayload,
      // Detection comes before decoding, so outside a runtime bad input also gets RUNTIME_NOT_DETECTED.
      handle: (args) =>
        Effect.fromResult(caller).pipe(
          Effect.flatMap((c) =>
            Schema.decodeUnknownEffect(input)(args).pipe(
              Effect.mapError((e) => agentError({ code: "INVALID_ARGUMENT" }, e.message)),
              Effect.flatMap((decoded) => run(c, decoded)),
            ),
          ),
          Effect.mapBoth({
            onFailure: (e) => e.payload(renderHint),
            onSuccess: ({ next, ...out }) => ({ ...out, hints: next.flatMap(renderHint) }),
          }),
        ),
    })

const TOOLS = [
  tool(
    "agent_new",
    "Start a CLI agent (claude, codex or pi) with a first prompt in a new terminal window. Returns its id and since. To be woken, run `lak agent wait <id> --since <since>` in the background.",
    NewInput,
    NewOutput,
    (c, input) => c.agents.new(c.callerId, input),
  ),
  tool(
    "agent_send",
    "Type text into an agent's terminal. With submit: true, send a message: the text is pasted and Enter pressed as one input, refused while the agent is blocked, such as at a permission request, or after its CLI has exited. Without submit, the text is typed as is with no Enter and no state check, such as an answer to its prompt, so it goes to whatever has focus: read its terminal first. Only one party should type into an agent at a time. Returns since for the next wait.",
    SendInput,
    SendOutput,
    (c, input) => c.agents.send(input),
  ),
  tool(
    "agent_inspect",
    "Show one agent's current lifecycle state, when it changed, where it runs, and the app and message it reports.",
    InspectInput,
    InspectOutput,
    (c, input) => c.agents.inspect(input),
  ),
  tool("agent_close", "Close an agent's terminal, which ends its CLI.", CloseInput, CloseOutput, (c, input) =>
    c.agents.close(input),
  ),
]

export const agentTools = (caller: Result.Result<Caller, AgentError>): Layer.Layer<never, never, McpServer.McpServer> =>
  Layer.effectDiscard(
    Effect.gen(function* () {
      const server = yield* McpServer.McpServer
      yield* Effect.forEach(TOOLS, (make) => server.addTool(make(caller)), { concurrency: 1, discard: true })
    }),
  )
