import { resolve } from "node:path"
import { describe, expect, it } from "vitest"
import { hasLua, runLua, STUB } from "../support/lua-stub.js"

const SCRIPT = resolve("src/integrations/rex/wait-agent.lua")

/**
 * `call` is a Lua function body over `(target, method, args)`; return `nil, "error text"` to fail.
 * `fire` is Lua run after the script loads, with `handlers`, `ev(name, ctx, event)` to deliver an event.
 * Returns the printed lines and the `rex.stop` code (null when the script did not stop).
 */
const run = (call: string, fire = "", args = '{ session = "session:s1", block = "block:1" }') => {
  const harness = `${STUB}
local handlers, stopped = {}, nil
rex = {
  args = ${args},
  json = { encode = enc },
  on = function(name, fn) handlers[name] = fn end,
  stop = function(code) stopped = code end,
  session = { attach = function(a) return {} end },
  block = { call = function(target, method, args) ${call} end },
}
local function ev(name, ctx, event) handlers[name](ctx, event) end
dofile(${JSON.stringify(SCRIPT)})
${fire}
print("STOP:" .. tostring(stopped))
`
  const out = runLua(harness)
  const all = out.stdout.split("\n").filter((l) => l !== "")
  const stop = all.pop()!.slice("STOP:".length)
  const lines = all.map((l) => JSON.parse(l) as Record<string, unknown>)
  return { lines, stop: stop === "nil" ? null : Number(stop), status: out.status, stderr: out.stderr }
}

const OK = `
  if method == "program_status" then return { records = { { state = "working", updated_at = "t1" } } } end
  return { child = { pid = 7 }, last_exit = nil }
`
const err = (message: string, code: string) => `return nil, ${JSON.stringify(`${message} (status=404 code=${code})`)}`

describe.skipIf(!hasLua)("wait-agent.lua", () => {
  it("prints a snapshot first, with child and last_exit as explicit nulls", () => {
    const out = run(`if method == "program_status" then return {} end return {}`)
    expect(out.lines).toEqual([{ type: "snapshot", records: [], child: null, last_exit: null }])
    expect(out.stop).toBeNull()
  })

  it("snapshot carries the records, child and last_exit of the block", () => {
    const out = run(OK)
    expect(out.lines[0]).toEqual({
      type: "snapshot",
      records: [{ state: "working", updated_at: "t1" }],
      child: { pid: 7 },
      last_exit: null,
    })
  })

  it("prints one status line per report of this block, with id and record", () => {
    const out = run(
      OK,
      `
      ev("terminal.program_status_changed", { block_id = "block:1" }, { record = { state = "done" } })
      ev("terminal.program_status_changed", { block_id = "block:1" }, { id = "ses_1", record = { state = "blocked", kind = "permission" } })
      ev("terminal.program_status_changed", { block_id = "block:2" }, { record = { state = "error" } })
    `,
    )
    expect(out.lines.slice(1)).toEqual([
      { type: "status", id: "", record: { state: "done" } },
      { type: "status", id: "ses_1", record: { state: "blocked", kind: "permission" } },
    ])
    expect(out.stop).toBeNull()
  })

  it("prints exited for this block's command only", () => {
    const out = run(
      OK,
      `
      ev("terminal.child_exited", { block_id = "block:2" }, { exit_code = 1 })
      ev("terminal.child_exited", { block_id = "block:1" }, { exit_code = 5 })
    `,
    )
    expect(out.lines.slice(1)).toEqual([{ type: "exited", exit_code: 5 }])
    expect(out.stop).toBeNull()
  })

  it("block_closed of this block and session_destroyed of its session print closed and stop 0", () => {
    const closed = run(
      OK,
      `ev("block_closed", {}, { block_id = "block:2" }) ev("block_closed", {}, { block_id = "block:1" })`,
    )
    expect(closed.lines.slice(1)).toEqual([{ type: "closed" }])
    expect(closed.stop).toBe(0)

    const destroyed = run(
      OK,
      `ev("session_destroyed", {}, { session_id = "session:x" }) ev("session_destroyed", {}, { session_id = "session:s1" })`,
    )
    expect(destroyed.lines.slice(1)).toEqual([{ type: "closed" }])
    expect(destroyed.stop).toBe(0)
  })

  it("registers all four handlers before it reads the snapshot", () => {
    const out = run(
      `
      for _, name in ipairs({ "terminal.program_status_changed", "terminal.child_exited", "block_closed", "session_destroyed" }) do
        if not handlers[name] then error("handler " .. name .. " not registered before the read") end
      end
      ${OK}`,
    )
    expect(out.status).toBe(0)
    expect(out.lines).toHaveLength(1)
  })

  it("not_found and session_not_found on the read print closed and stop 0", () => {
    for (const code of ["not_found", "session_not_found"]) {
      const out = run(err("gone", code))
      expect(out.lines).toEqual([{ type: "closed" }])
      expect(out.stop).toBe(0)
    }
  })

  it("any other read error prints an error line and stops 1", () => {
    const out = run(err("boom code=not_found", "internal"))
    expect(out.lines).toEqual([
      { type: "error", code: "internal", message: "boom code=not_found (status=404 code=internal)" },
    ])
    expect(out.stop).toBe(1)
  })

  it("an error from the second call (process) is judged the same way", () => {
    const out = run(`if method == "program_status" then return {} end ${err("gone", "not_found")}`)
    expect(out.lines).toEqual([{ type: "closed" }])
  })
})
