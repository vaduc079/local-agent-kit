import { spawnSync } from "node:child_process"

export const hasLua = spawnSync("lua", ["-v"]).status === 0

/** Lua source defining `enc`, a stand-in for `rex.json.encode` that writes an empty table as `{}`. */
export const STUB = `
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

export const runLua = (program: string) => {
  const out = spawnSync("lua", ["-"], { encoding: "utf8", input: program })
  if (out.status !== 0) throw new Error(`lua exited ${String(out.status)}: ${out.stderr}`)
  return out
}
