import { Clock, Data, Effect, Result, Schema } from "effect"

/**
 * Timestamps are ISO 8601 strings in the API and integer epoch microseconds
 * (`number`) in code. Compare µs as integers, never strings.
 *
 * Supported domain: 1970-01-01T00:00:00Z up to `Number.MAX_SAFE_INTEGER` µs
 * (2255-06-05T23:47:34.740991Z). `parseTimestamp` rejects anything outside it, so every
 * accepted value is an exact integer and distinct instants never collapse.
 */
export class TimeParseError extends Data.TaggedError("TimeParseError")<{
  readonly input: string
  readonly message: string
}> {}

const ISO = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.(\d{1,6}))?(Z|[+-]\d{2}:\d{2})$/

// Days since 1970-01-01 for a proleptic Gregorian date (Hinnant's algorithm).
const daysFromCivil = (y: number, m: number, d: number): number => {
  const yy = m <= 2 ? y - 1 : y
  const era = Math.floor(yy / 400)
  const yoe = yy - era * 400
  const doy = Math.floor((153 * (m + (m > 2 ? -3 : 9)) + 2) / 5) + d - 1
  const doe = yoe * 365 + Math.floor(yoe / 4) - Math.floor(yoe / 100) + doy
  return era * 146097 + doe - 719468
}

const civilFromDays = (z0: number): { y: number; m: number; d: number } => {
  const z = z0 + 719468
  const era = Math.floor(z / 146097)
  const doe = z - era * 146097
  const yoe = Math.floor((doe - Math.floor(doe / 1460) + Math.floor(doe / 36524) - Math.floor(doe / 146096)) / 365)
  const doy = doe - (365 * yoe + Math.floor(yoe / 4) - Math.floor(yoe / 100))
  const mp = Math.floor((5 * doy + 2) / 153)
  const d = doy - Math.floor((153 * mp + 2) / 5) + 1
  const m = mp + (mp < 10 ? 3 : -9)
  return { y: yoe + era * 400 + (m <= 2 ? 1 : 0), m, d }
}

const daysInMonth = (y: number, m: number): number =>
  m === 2 ? (y % 4 === 0 && (y % 100 !== 0 || y % 400 === 0) ? 29 : 28) : [4, 6, 9, 11].includes(m) ? 30 : 31

const US_PER_SEC = 1_000_000
const US_PER_DAY = 86_400 * US_PER_SEC

export const parseTimestamp = (input: string): Result.Result<number, TimeParseError> => {
  const bad = (message: string) => Result.fail(new TimeParseError({ input, message }))
  const m = ISO.exec(input)
  if (m === null) return bad("expected ISO 8601 with up to 6 fractional digits and a UTC offset")
  const [y, mo, d, h, mi, s] = m.slice(1, 7).map(Number) as [number, number, number, number, number, number]
  const frac = Number((m[7] ?? "").padEnd(6, "0"))
  if (mo < 1 || mo > 12 || d < 1 || d > daysInMonth(y, mo)) return bad("invalid date")
  if (h > 23 || mi > 59 || s > 59) return bad("invalid time")
  let offsetSec = 0
  const zone = m[8] ?? "Z"
  if (zone !== "Z") {
    const oh = Number(zone.slice(1, 3))
    const om = Number(zone.slice(4, 6))
    if (oh > 23 || om > 59) return bad("invalid UTC offset")
    offsetSec = (zone[0] === "-" ? -1 : 1) * (oh * 3600 + om * 60)
  }
  const sec = daysFromCivil(y, mo, d) * 86_400 + h * 3600 + mi * 60 + s - offsetSec
  const us = sec * US_PER_SEC + frac
  if (us < 0 || !Number.isSafeInteger(us)) return bad("outside the supported range 1970-01-01 to 2255-06-05 UTC")
  return Result.succeed(us)
}

const p = (n: number, w: number) => String(n).padStart(w, "0")

/** Format epoch µs as UTC `YYYY-MM-DDTHH:MM:SS.ffffffZ`. Defined for the `parseTimestamp` domain: safe integers ≥ 0. */
export const formatTimestamp = (us: number): string => {
  const days = Math.floor(us / US_PER_DAY)
  const rem = us - days * US_PER_DAY
  const { y, m, d } = civilFromDays(days)
  const sec = Math.floor(rem / US_PER_SEC)
  return `${p(y, 4)}-${p(m, 2)}-${p(d, 2)}T${p(Math.floor(sec / 3600), 2)}:${p(Math.floor((sec % 3600) / 60), 2)}:${p(sec % 60, 2)}.${p(rem - sec * US_PER_SEC, 6)}Z`
}

export const nowMicros: Effect.Effect<number> = Effect.map(Clock.currentTimeMillis, (ms) => ms * 1000)

/** ISO 8601 string that `parseTimestamp` accepts. Kept as written (offset and digits unchanged). */
export const Timestamp = Schema.String.annotate({
  description:
    "ISO 8601 timestamp YYYY-MM-DDTHH:MM:SS[.fraction] (0–6 fractional digits) followed by Z or ±HH:MM, e.g. 2026-11-28T01:15:02.120000Z. The UTC instant must be from 1970-01-01T00:00:00Z to 2255-06-05T23:47:34.740991Z.",
}).check(
  Schema.makeFilter((s: string) => (Result.isSuccess(parseTimestamp(s)) ? undefined : "a valid ISO 8601 timestamp")),
)
export type Timestamp = typeof Timestamp.Type

/** Exactly what `formatTimestamp` produces (UTC, `Z`, six fractional digits): the form of every public output time. */
export const CanonicalTimestamp = Schema.String.annotate({
  description: "UTC timestamp, YYYY-MM-DDTHH:MM:SS.ffffffZ (six fractional digits), e.g. 2026-11-28T01:15:02.120000Z.",
}).check(
  Schema.makeFilter((s: string) => {
    const r = parseTimestamp(s)
    return Result.isSuccess(r) && formatTimestamp(r.success) === s
      ? undefined
      : "a canonical UTC timestamp with six fractional digits"
  }),
)
export type CanonicalTimestamp = typeof CanonicalTimestamp.Type
