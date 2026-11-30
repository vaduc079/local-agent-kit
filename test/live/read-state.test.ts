import { writeFileSync } from "node:fs"
import { homedir, userInfo } from "node:os"
import { afterAll, beforeAll, describe, expect, it } from "vitest"
import { ABSENT, ABSENT_2, rex, rexResult, Throwaway, type Target } from "../support/rex-live.js"

const SCRIPT = "src/integrations/rex/read-state.lua"
const FIXTURES = "test/live/fixtures"

const throwaway = new Throwaway()

const newSession = (...command: ReadonlyArray<string>): Target => throwaway.newSession(command)

const newWindow = (session: string, flags: ReadonlyArray<string>, ...command: ReadonlyArray<string>): string =>
  throwaway.newWindow(session, flags, command).block

// Real block ids in committed fixtures become fake ones of the same shape, the same id on every file.
const fakeIds = new Map<string, string>()
const fakeBlockId = (id: string): string => {
  const d = (fakeIds.size + 1).toString(16)
  if (!fakeIds.has(id))
    fakeIds.set(id, `block:${d.repeat(8)}-${d.repeat(4)}-7${d.repeat(3)}-8${d.repeat(3)}-${d.repeat(12)}`)
  return fakeIds.get(id)!
}

// The script runs the way the Rex client runs it: `-s <session>` and, when the block is live, `-b <block>`.
const read = (name: string, targets: ReadonlyArray<Target>, scope?: Target): Record<string, any> => {
  const first = scope ?? targets[0]!
  const out = rex(
    "do",
    "-s",
    first.session,
    ...(scope ? [] : ["-b", first.block]),
    SCRIPT,
    "--args",
    JSON.stringify({ blocks: targets }),
  )
  // Fixtures are committed, so rewrite them only on request: LAK_UPDATE_FIXTURES=1 pnpm test:live.
  // @effect-diagnostics-next-line processEnv:off
  if (process.env["LAK_UPDATE_FIXTURES"] !== "1") return JSON.parse(out)
  const scrubbed = out
    .replaceAll(process.cwd(), "/work/repo")
    .replaceAll(homedir(), "/home/user")
    .replaceAll(`"${userInfo().username}"`, '"user"')
    .replaceAll(/"user_id":\s*\d+/g, '"user_id": 1000')
    .replaceAll(/block:(?!00000000-)[0-9a-f-]{36}/g, fakeBlockId)
  writeFileSync(`${FIXTURES}/read-state-${name}.json`, `${JSON.stringify(JSON.parse(scrubbed), null, 2)}\n`)
  return JSON.parse(out)
}

describe("read-state.lua (live Rex)", () => {
  let a: Target
  let b: Target
  let exited: Target
  let withStatus: Target

  beforeAll(() => {
    a = newSession("sleep", "300")
    b = newSession("sleep", "300")
    exited = { session: a.session, block: newWindow(a.session, ["--keep-open"], "sh", "-c", "exit 3") }
    // Rex program status (OSC 7501), as pi and Claude Code report it.
    withStatus = {
      session: a.session,
      block: newWindow(a.session, [], "sh", "-c", "printf '\\033]7501;state=working:app=probe\\033\\\\'; sleep 300"),
    }
  })

  afterAll(() => throwaway.cleanup())

  it("reads four targets in one call", () => {
    const absentBlock = { session: a.session, block: `block:${ABSENT}` }
    const absentSession = { session: `session:${ABSENT}`, block: `block:${ABSENT_2}` }
    const out = read("four", [a, absentBlock, absentSession, b])

    expect(Object.keys(out)).toHaveLength(4)
    expect(out[a.block]).toMatchObject({ records: [], last_exit: null })
    expect(out[a.block].child.name).toBe("sleep")
    expect(out[absentBlock.block]).toEqual({ gone: true })
    expect(out[absentSession.block]).toEqual({ gone: true })
    expect(out[b.block]).toMatchObject({ records: [], last_exit: null })
    expect(out[b.block].child.name).toBe("sleep")
  })

  // Only writes fixtures: run with LAK_UPDATE_FIXTURES=1.
  // @effect-diagnostics-next-line processEnv:off
  it.runIf(process.env["LAK_UPDATE_FIXTURES"] === "1")("separate cases, one fixture each", () => {
    const live = read("live", [a])
    expect(live[a.block]).toMatchObject({ records: [], last_exit: null })
    expect(live[a.block].child.name).toBe("sleep")

    // An absent target inside the args (the caller scoped the call to a live session).
    expect(read("absent-block", [{ session: a.session, block: `block:${ABSENT}` }], a)).toEqual({
      [`block:${ABSENT}`]: { gone: true },
    })
    expect(read("absent-session", [{ session: `session:${ABSENT}`, block: `block:${ABSENT}` }], a)).toEqual({
      [`block:${ABSENT}`]: { gone: true },
    })

    const second = read("second-session", [b])
    expect(second[b.block].records).toEqual([])
    expect(second[b.block].child.name).toBe("sleep")
  })

  it("reports an exited block as child null with last_exit", () => {
    const out = read("exited", [exited])
    expect(out[exited.block].child).toBeNull()
    expect(out[exited.block].last_exit.exit_code).toBe(3)
    expect(out[exited.block].records).toEqual([])
  })

  it("reports program status records", () => {
    const out = read("records", [withStatus])
    const records = out[withStatus.block].records
    expect(Array.isArray(records)).toBe(true)
    expect(records[0]).toMatchObject({ state: "working", app: "probe" })
  })

  it("rex do with -s and an absent block or session exits 3 with no output", () => {
    for (const [session, block] of [
      [a.session, `block:${ABSENT}`],
      [`session:${ABSENT}`, `block:${ABSENT}`],
    ] as const) {
      const out = rexResult([
        "do",
        "-s",
        session,
        "-b",
        block,
        SCRIPT,
        "--args",
        JSON.stringify({ blocks: [{ session, block }] }),
      ])
      expect(out.status).toBe(3)
      expect(out.stdout).toBe("")
    }
  })

  it("rex do -b without -s exits 3 for a block in another session; with -s it works", () => {
    const withoutScope = rexResult(["do", "-b", b.block, SCRIPT, "--args", JSON.stringify({ blocks: [b] })])
    expect(withoutScope.status).toBe(3)
    expect(withoutScope.stdout).toBe("")
    const scoped = rexResult(["do", "-s", b.session, "-b", b.block, SCRIPT, "--args", JSON.stringify({ blocks: [b] })])
    expect(scoped.status).toBe(0)
  })

  it("rex do -s S -b B exits 3 with no output once the block is closed", () => {
    const closing = { session: a.session, block: newWindow(a.session, [], "sleep", "300") }
    rex("block", "close", "-s", closing.session, closing.block)
    const out = rexResult([
      "do",
      "-s",
      closing.session,
      "-b",
      closing.block,
      SCRIPT,
      "--args",
      JSON.stringify({ blocks: [closing] }),
    ])
    expect(out.status).toBe(3)
    expect(out.stdout).toBe("")
  })
})
