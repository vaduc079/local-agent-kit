import { describe, expect, it } from "@effect/vitest"
import { Effect, Result, Schema } from "effect"
import { TestClock } from "effect/testing"
import {
  CanonicalTimestamp,
  formatTimestamp,
  nowMicros,
  parseTimestamp,
  TimeParseError,
  Timestamp,
} from "../../src/shared/time.js"

const us = (s: string): number => {
  const r = parseTimestamp(s)
  if (Result.isFailure(r)) throw new Error(`unexpected failure for ${s}`)
  return r.success
}

describe("time codec", () => {
  it("round-trips a 6-digit Z string", () => {
    const s = "2026-11-28T01:15:02.120000Z"
    expect(formatTimestamp(us(s))).toBe(s)
    expect(formatTimestamp(us("2026-11-28T01:29:58.310704Z"))).toBe("2026-11-28T01:29:58.310704Z")
  })

  it("treats +07:00 and Z as the same instant", () => {
    expect(us("2026-11-28T08:15:02.120000+07:00")).toBe(us("2026-11-28T01:15:02.120000Z"))
    expect(us("2026-11-27T20:00:00-05:00")).toBe(us("2026-11-28T01:00:00Z"))
  })

  it("keeps all 6 digits of a Rex timestamp", () => {
    const v = us("2026-11-28T01:29:58.310704+07:00")
    expect(v % 1_000_000).toBe(310704)
    expect(formatTimestamp(v)).toBe("2026-11-27T18:29:58.310704Z")
  })

  it("pads short fractions and accepts none", () => {
    expect(us("2026-11-28T00:00:00.5Z") - us("2026-11-28T00:00:00Z")).toBe(500_000)
  })

  it("handles epoch, leap days and orders instants as integers", () => {
    expect(us("1970-01-01T00:00:00Z")).toBe(0)
    expect(formatTimestamp(0)).toBe("1970-01-01T00:00:00.000000Z")
    expect(formatTimestamp(us("2024-02-29T23:59:59.999999Z"))).toBe("2024-02-29T23:59:59.999999Z")
    expect(us("2026-11-28T00:00:00.000001Z")).toBe(us("2026-11-28T00:00:00Z") + 1)
  })

  it("rejects malformed input with a typed failure", () => {
    for (const bad of [
      "",
      "yesterday",
      "2026-11-28",
      "2026-11-28 01:15:02Z",
      "2026-11-28T01:15:02",
      "2026-11-28T01:15:02.1234567Z",
      "2026-13-28T01:15:02Z",
      "2026-02-30T01:15:02Z",
      "2026-11-28T24:00:00Z",
      "2026-11-28T01:15:02+25:00",
    ]) {
      const r = parseTimestamp(bad)
      expect(Result.isFailure(r), bad).toBe(true)
      if (Result.isFailure(r)) expect(r.failure).toBeInstanceOf(TimeParseError)
    }
  })

  it("accepts up to the last safe-integer µs and rejects the first beyond it", () => {
    const last = "2255-06-05T23:47:34.740991Z"
    expect(us(last)).toBe(Number.MAX_SAFE_INTEGER)
    expect(formatTimestamp(Number.MAX_SAFE_INTEGER)).toBe(last)
    const first = parseTimestamp("2255-06-05T23:47:34.740992Z")
    expect(Result.isFailure(first)).toBe(true)
    if (Result.isFailure(first)) expect(first.failure).toBeInstanceOf(TimeParseError)
  })

  it("rejects instants before 1970, including offsets that normalize to year 0000 or -1", () => {
    expect(us("1970-01-01T00:00:00.000000Z")).toBe(0)
    expect(Result.isFailure(parseTimestamp("1969-12-31T23:59:59.999999Z"))).toBe(true)
    expect(Result.isFailure(parseTimestamp("1970-01-01T00:00:00+00:01"))).toBe(true)
    expect(Result.isSuccess(parseTimestamp("1970-01-01T07:00:00+07:00"))).toBe(true)
    expect(Result.isFailure(parseTimestamp("0000-01-01T00:00:00Z"))).toBe(true)
    expect(Result.isFailure(parseTimestamp("0000-01-01T00:00:00+23:59"))).toBe(true)
    expect(Result.isFailure(parseTimestamp("0000-01-01T00:00:00-23:59"))).toBe(true)
  })

  it("the Timestamp schema rejects out-of-range instants", () => {
    expect(Result.isFailure(Schema.decodeUnknownResult(Timestamp)("2256-01-01T00:00:00Z"))).toBe(true)
    expect(Result.isSuccess(Schema.decodeUnknownResult(Timestamp)("2255-06-05T23:47:34.740991Z"))).toBe(true)
  })

  it("CanonicalTimestamp accepts only the formatTimestamp spelling; Timestamp accepts the rest", () => {
    expect(Result.isSuccess(Schema.decodeUnknownResult(CanonicalTimestamp)("2026-11-28T01:15:02.120000Z"))).toBe(true)
    for (const lenient of [
      "2026-11-28T08:15:02.120000+07:00",
      "2026-11-28T01:15:02Z",
      "2026-11-28T01:15:02.12Z",
      "2026-11-28T01:15:02.120000+00:00",
    ]) {
      expect(Result.isFailure(Schema.decodeUnknownResult(CanonicalTimestamp)(lenient)), lenient).toBe(true)
      expect(Result.isSuccess(Schema.decodeUnknownResult(Timestamp)(lenient)), lenient).toBe(true)
    }
    expect(Result.isFailure(Schema.decodeUnknownResult(CanonicalTimestamp)("2256-01-01T00:00:00.000000Z"))).toBe(true)
  })

  it.effect("reads the clock in ms and returns µs that print as .120000Z", () =>
    Effect.gen(function* () {
      yield* TestClock.setTime(us("2026-11-28T01:15:02.120000Z") / 1000)
      const now = yield* nowMicros
      expect(now).toBe(us("2026-11-28T01:15:02.120000Z"))
      expect(formatTimestamp(now)).toBe("2026-11-28T01:15:02.120000Z")
    }),
  )
})
