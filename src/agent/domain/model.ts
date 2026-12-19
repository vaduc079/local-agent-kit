import { Duration, Effect, Schema, SchemaTransformation } from "effect"
import { CanonicalTimestamp, Timestamp } from "../../shared/time.js"
export { Observation, RexRecord, RexSnapshot } from "../../shared/rex-wire.js"

const NonEmpty = Schema.String.check(Schema.isNonEmpty())

export const Harness = Schema.Literals(["claude", "codex", "pi", "agy"])
export type Harness = typeof Harness.Type

export const State = Schema.Literals(["idle", "working", "done", "blocked", "error", "exited", "closed"])
export type State = typeof State.Type

export const BlockedKind = Schema.Literals(["permission", "question", "auth"])
export type BlockedKind = typeof BlockedKind.Type
export const isBlockedKind = Schema.is(BlockedKind)

/** The runtime's own id (a Rex block id such as `block:<uuid>`); lak adds no prefix. */
const AgentId = NonEmpty

export const RuntimeInfo = Schema.Struct({
  name: Schema.Literal("rex"),
  session: NonEmpty,
  window: NonEmpty,
  block: NonEmpty,
})
export type RuntimeInfo = typeof RuntimeInfo.Type

const Hints = Schema.Array(Schema.String)

export const NewInput = Schema.Struct({
  harness: Harness,
  model: NonEmpty,
  effort: Schema.optionalKey(
    NonEmpty.annotate({
      description:
        "Reasoning effort level, passed through to the harness (model-dependent, e.g. low, medium, high, xhigh, max). Defaults to the harness's default.",
    }),
  ),
  prompt: NonEmpty,
  label: Schema.optionalKey(
    NonEmpty.check(Schema.isPattern(/^[^-]/u)).annotate({
      description: "Window title. Defaults to the harness name. Must not start with `-`.",
    }),
  ),
  cwd: Schema.optionalKey(NonEmpty),
})
export type NewInput = typeof NewInput.Type
export const NewOutput = Schema.Struct({ id: AgentId, runtime: RuntimeInfo, since: CanonicalTimestamp, hints: Hints })
export type NewOutput = typeof NewOutput.Type

export const SendInput = Schema.Struct({
  id: AgentId,
  text: NonEmpty.annotate({
    description:
      "Without submit, typed as is: a carriage return (\\r) presses Enter, except in text with a newline: that text is pasted, so type the \\r on its own.",
  }),
  submit: Schema.Boolean.annotate({
    description:
      "Paste the text and press Enter as one input, to send a message. Refused while the agent is blocked at a prompt or after its CLI has quit. Defaults to false: the text is typed with no Enter and no state check, such as an answer to a prompt.",
    default: false,
  }).pipe(Schema.withDecodingDefaultKey(Effect.succeed(false))),
})
export type SendInput = typeof SendInput.Type
export const SendOutput = Schema.Struct({ id: AgentId, since: CanonicalTimestamp, hints: Hints })
export type SendOutput = typeof SendOutput.Type

export const InspectInput = Schema.Struct({ id: AgentId })
export type InspectInput = typeof InspectInput.Type
export const InspectOutput = Schema.Struct({
  id: AgentId,
  runtime: RuntimeInfo,
  state: State,
  state_at: Schema.NullOr(CanonicalTimestamp),
  kind: Schema.optionalKey(BlockedKind),
  exit_code: Schema.optionalKey(Schema.Int),
  app: Schema.optionalKey(Schema.String),
  msg: Schema.optionalKey(Schema.String),
  hints: Hints,
})
export type InspectOutput = typeof InspectOutput.Type

export const CloseInput = Schema.Struct({ id: AgentId })
export type CloseInput = typeof CloseInput.Type
export const CloseOutput = Schema.Struct({ id: AgentId, hints: Hints })
export type CloseOutput = typeof CloseOutput.Type

export const WaitReason = Schema.Literals(["done", "blocked", "error", "exited", "closed", "aborted"])
export type WaitReason = typeof WaitReason.Type

// Largest unit first: encoding takes the first exact fit.
const UNIT_MS = { d: 86_400_000, h: 3_600_000, m: 60_000, s: 1000, ms: 1 } as const
const DEFAULT_TIMEOUT = "2h"
const MAX_COUNT = 9_999_999_999

/** CLI `--timeout`: a positive integer and a unit, e.g. `90s`, `30m`, `2h`. Decodes to a `Duration`. */
export const TimeoutArg = Schema.String.check(Schema.isPattern(/^[1-9][0-9]{0,9}(ms|s|m|h|d)$/u))
  .annotate({
    description: `How long \`wait\` blocks before returning status "timed_out": a positive integer and a unit (ms, s, m, h, d). Defaults to ${DEFAULT_TIMEOUT}.`,
    examples: ["90s", "30m", "2h"],
    default: DEFAULT_TIMEOUT,
  })
  .pipe(
    Schema.decodeTo(
      Schema.Duration,
      SchemaTransformation.transform({
        decode: (s: string) => {
          const [, n, unit] = /^(\d+)(ms|s|m|h|d)$/u.exec(s) as unknown as [string, string, keyof typeof UNIT_MS]
          return Duration.millis(Number(n) * UNIT_MS[unit])
        },
        encode: (d: Duration.Duration) => {
          const total = Duration.toMillis(d)
          const exact = Object.entries(UNIT_MS).find(([, f]) => total % f === 0 && total / f <= MAX_COUNT)
          return exact === undefined ? `${total}ms` : `${total / exact[1]}${exact[0]}`
        },
      }),
    ),
  )

export const WaitInput = Schema.Struct({
  id: AgentId,
  since: Schema.optionalKey(Timestamp),
  timeout: TimeoutArg.pipe(Schema.withDecodingDefaultKey(Effect.succeed(DEFAULT_TIMEOUT))),
})
export type WaitInput = typeof WaitInput.Type

const WaitState = {
  state_at: Schema.NullOr(CanonicalTimestamp),
  kind: Schema.optionalKey(BlockedKind),
  exit_code: Schema.optionalKey(Schema.Int),
  hints: Hints,
}
export const WaitOutput = Schema.Union([
  Schema.Struct({
    status: Schema.Literal("woke"),
    reason: WaitReason,
    state: State,
    since: CanonicalTimestamp,
    ...WaitState,
  }),
  Schema.Struct({
    status: Schema.Literal("timed_out"),
    reason: Schema.Null,
    state: Schema.NullOr(State),
    since: Schema.NullOr(CanonicalTimestamp),
    ...WaitState,
  }),
])
export type WaitOutput = typeof WaitOutput.Type
