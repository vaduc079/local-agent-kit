import { spawnSync } from "node:child_process"
import { resolve } from "node:path"
import { describe, expect, it } from "vitest"
import { hasLua, STUB } from "../support/lua-stub.js"

const SCRIPT = resolve("src/integrations/rex/launch.lua")

const ARGS = { session: "session:S", cwd: "/work", label: "task", argv: ["pi", "--model", "-x"] }

/**
 * `newWindow`, `list` and `perform` are Lua function bodies over `a`; return `nil, "error text"` to fail.
 * Every call is recorded in `calls`, printed as JSON on stderr after the script ends.
 */
const run = (newWindow: string, list: string, perform: string) => {
  const harness = `${STUB}
local calls = {}
local function record(name, a) calls[#calls + 1] = { name = name, args = a } end
os.getenv = function(name) if name == "PATH" then return "/caller/bin" end end
rex = {
  args = ${luaTable(ARGS)},
  json = { encode = enc },
  layout = { block = function(b) return { block = b } end },
  session = { new_window = function(a) record("new_window", a) ${newWindow} end },
  call = function(method, a) record(method, a) ${list} end,
  client = { perform = function(a) record("perform", a) ${perform} end },
}
local ok, err = pcall(dofile, ${JSON.stringify(SCRIPT)})
io.stderr:write(enc({ calls = calls, error = ok and nil or tostring(err) }))
`
  const out = spawnSync("lua", ["-"], { encoding: "utf8", input: harness })
  const trace = JSON.parse(out.stderr) as { calls: Array<{ name: string; args: unknown }>; error?: string }
  return { stdout: out.stdout, ...trace }
}

const luaTable = (value: unknown): string => {
  if (Array.isArray(value)) return `{${value.map(luaTable).join(",")}}`
  if (typeof value === "object" && value !== null)
    return `{${Object.entries(value)
      .map(([k, v]) => `[${JSON.stringify(k)}]=${luaTable(v)}`)
      .join(",")}}`
  return JSON.stringify(value)
}

const CREATED = 'return { window_id = "window:W", block_ids = { "block:B" } }'
const TWO_APPS = 'return { clients = { { client_id = "client:one" }, { client_id = "client:two" } } }'
const OK = 'return { performed_by = "x" }'
const mute = (client: string) => ({
  name: "perform",
  args: {
    client_id: client,
    action: "client.tab.mute",
    session_id: "session:S",
    args: { muted: true, window_id: "window:W" },
  },
})

describe.skipIf(!hasLua)("launch.lua", () => {
  it("creates the window like rex window new, mutes it on each app showing the session, and prints its ids", () => {
    const out = run(CREATED, TWO_APPS, OK)
    expect(JSON.parse(out.stdout)).toEqual({ window_id: "window:W", block_id: "block:B" })
    expect(out.calls).toEqual([
      {
        name: "new_window",
        args: {
          session_id: "session:S",
          window_label: "task",
          focus: false,
          layout: {
            block: {
              flavor: "com.superlogical.terminal.shell",
              options: {
                command: ["pi", "--model", "-x"],
                cwd: "/work",
                interactive: true,
                env: { PATH: "/caller/bin" },
                exit: { on_completion: false },
              },
            },
          },
        },
      },
      { name: "client.list", args: { session_id: "session:S", kinds: ["app"] } },
      mute("client:one"),
      mute("client:two"),
    ])
  })

  it("a failed mute still mutes the next app and prints the ids", () => {
    const out = run(CREATED, TWO_APPS, 'if a.client_id == "client:one" then return nil, "gone" end return {}')
    expect(JSON.parse(out.stdout)).toEqual({ window_id: "window:W", block_id: "block:B" })
    expect(out.calls.slice(2)).toEqual([mute("client:one"), mute("client:two")])
  })

  it("a failed client list mutes nothing and still prints the ids", () => {
    const out = run(CREATED, 'return nil, "boom"', OK)
    expect(JSON.parse(out.stdout)).toEqual({ window_id: "window:W", block_id: "block:B" })
    expect(out.calls.map((c) => c.name)).toEqual(["new_window", "client.list"])
  })

  it("a failed window request raises the server's message and mutes nothing", () => {
    const out = run('return nil, "no session (status=404 code=session_not_found)"', TWO_APPS, OK)
    expect(out.stdout).toBe("")
    expect(out.error).toBe("no session (status=404 code=session_not_found)")
    expect(out.calls.map((c) => c.name)).toEqual(["new_window"])
  })
})
