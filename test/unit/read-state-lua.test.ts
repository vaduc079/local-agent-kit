// Runs src/integrations/rex/read-state.lua with the system `lua` and a stub `rex` table.
// Skipped when `lua` is not installed (see README "Development").
import { execFileSync, spawnSync } from "node:child_process"
import { mkdtempSync, writeFileSync } from "node:fs"
import { tmpdir } from "node:os"
import { join, resolve } from "node:path"
import { describe, expect, it } from "vitest"

const SCRIPT = resolve("src/integrations/rex/read-state.lua")
const hasLua = spawnSync("lua", ["-v"]).status === 0

const STUB = `
local function enc(v)
  local t = type(v)
  if v == nil then return "null" end
  if t == "boolean" or t == "number" then return tostring(v) end
  if t == "string" then return '"' .. v:gsub('[%c"\\\\]', function(c) return string.format("\\\\u%04x", c:byte()) end) .. '"' end
  local keys = {}
  for k in pairs(v) do keys[#keys + 1] = k end
  if #keys == 0 then return "{}" end
  if #v == #keys then
    local out = {}
    for i, x in ipairs(v) do out[i] = enc(x) end
    return "[" .. table.concat(out, ",") .. "]"
  end
  table.sort(keys)
  local out = {}
  for _, k in ipairs(keys) do out[#out + 1] = enc(tostring(k)) .. ":" .. enc(v[k]) end
  return "{" .. table.concat(out, ",") .. "}"
end
`

type Block = { session: string; block: string }

/** `attach` and `call` are Lua function bodies: `a` / `(target, method, args)`; return `nil, "error text"` to fail. */
const run = (blocks: ReadonlyArray<Block>, attach: string, call: string): Record<string, unknown> => {
  const dir = mkdtempSync(join(tmpdir(), "lak-lua-"))
  const entries = blocks.map((b) => `{session=${JSON.stringify(b.session)},block=${JSON.stringify(b.block)}}`)
  const harness = `${STUB}
rex = {
  args = { blocks = { ${entries.join(",")} } },
  json = { encode = enc },
  session = { attach = function(a) ${attach} end },
  block = { call = function(target, method, args) ${call} end },
}
dofile(${JSON.stringify(SCRIPT)})
`
  const file = join(dir, "harness.lua")
  writeFileSync(file, harness)
  return JSON.parse(execFileSync("lua", [file], { encoding: "utf8" })) as Record<string, unknown>
}

const OK_ATTACH = "return {}"
const OK_CALL = `
  if method == "program_status" then return { records = { { state = "working" } } } end
  return { child = { pid = 7 }, last_exit = nil }
`
const err = (message: string, code: string) => `return nil, ${JSON.stringify(`${message} (status=500 code=${code})`)}`

const B1 = { session: "session:s1", block: "block:1" }
const B2 = { session: "session:s1", block: "block:2" }

describe.skipIf(!hasLua)("read-state.lua error codes", () => {
  it("reads a live block", () => {
    expect(run([B1], OK_ATTACH, OK_CALL)).toEqual({
      "block:1": { records: [{ state: "working" }], child: { pid: 7 }, last_exit: null },
    })
  })

  it("takes the code from the trailing envelope, not an incidental code=not_found in the message", () => {
    const out = run([B1], OK_ATTACH, err("lookup said code=not_found for a helper", "internal"))
    expect(out).toEqual({
      "block:1": {
        error: { code: "internal", message: "lookup said code=not_found for a helper (status=500 code=internal)" },
      },
    })
  })

  it("matches the whole code token: not_found-extra is not gone", () => {
    const out = run([B1], OK_ATTACH, err("odd", "not_found-extra"))
    expect(out).toEqual({
      "block:1": { error: { code: "not_found-extra", message: "odd (status=500 code=not_found-extra)" } },
    })
  })

  it("block call: not_found and session_not_found both mean gone", () => {
    expect(run([B1], OK_ATTACH, err("x", "not_found"))).toEqual({ "block:1": { gone: true } })
    expect(run([B1], OK_ATTACH, err("x", "session_not_found"))).toEqual({ "block:1": { gone: true } })
  })

  it("attach: session_not_found means gone", () => {
    expect(run([B1, B2], err("no session", "session_not_found"), OK_CALL)).toEqual({
      "block:1": { gone: true },
      "block:2": { gone: true },
    })
  })

  it("attach: not_found is not gone, it is an error for that session's blocks", () => {
    const out = run([B1], err("odd", "not_found"), OK_CALL)
    expect(out).toEqual({ "block:1": { error: { code: "not_found", message: "odd (status=500 code=not_found)" } } })
  })

  it("attach: any other error is an error for that session's blocks", () => {
    const out = run([B1, B2], err("boom", "internal"), OK_CALL)
    expect(out).toEqual({
      "block:1": { error: { code: "internal", message: "boom (status=500 code=internal)" } },
      "block:2": { error: { code: "internal", message: "boom (status=500 code=internal)" } },
    })
  })

  it("a mixed batch reports the failing block and still reads the healthy one", () => {
    const call = `
      if args.block_id == "block:1" then ${err("boom", "internal")} end
      ${OK_CALL}
    `
    const out = run([B1, B2], OK_ATTACH, call)
    expect(out).toEqual({
      "block:1": { error: { code: "internal", message: "boom (status=500 code=internal)" } },
      "block:2": { records: [{ state: "working" }], child: { pid: 7 }, last_exit: null },
    })
  })
})
