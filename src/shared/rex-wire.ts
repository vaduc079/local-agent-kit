import { Schema } from "effect"
import { Timestamp } from "./time.js"

const Unknowns = Schema.Record(Schema.String, Schema.Unknown)

/**
 * One Rex status record; unknown fields are kept. `state` may be a value lak does not know.
 * Rex omits `id` on the root record, so an absent or empty `id` means root.
 */
export const RexRecord = Schema.StructWithRest(
  Schema.Struct({
    id: Schema.optionalKey(Schema.String),
    state: Schema.String,
    kind: Schema.optionalKey(Schema.NullOr(Schema.String)),
    updated_at: Timestamp,
  }),
  [Unknowns],
)
export type RexRecord = typeof RexRecord.Type

const Child = Schema.NullOr(Unknowns)
const LastExit = Schema.NullOr(
  Schema.StructWithRest(Schema.Struct({ exit_code: Schema.optionalKey(Schema.NullOr(Schema.Int)) }), [Unknowns]),
)

/** What `read-state.lua` returns for a live block. */
export const RexSnapshot = Schema.Struct({
  records: Schema.Array(RexRecord),
  child: Child,
  last_exit: LastExit,
})
export type RexSnapshot = typeof RexSnapshot.Type

/** One stdout line of `wait-agent.lua` (§4). */
export const Observation = Schema.Union([
  Schema.Struct({ type: Schema.Literal("snapshot"), ...RexSnapshot.fields }),
  Schema.Struct({ type: Schema.Literal("status"), id: Schema.String, record: RexRecord }),
  Schema.Struct({ type: Schema.Literal("exited"), exit_code: Schema.NullOr(Schema.Int) }),
  Schema.Struct({ type: Schema.Literal("closed") }),
  Schema.Struct({ type: Schema.Literal("error"), code: Schema.String, message: Schema.String }),
])
export type Observation = typeof Observation.Type
