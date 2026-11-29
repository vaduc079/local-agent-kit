-- Read program status and process info for many Rex blocks in one `rex do` call.
--
-- Usage: rex do --autostart=false read-state.lua --args '{"blocks":[{"session":"session:…","block":"block:…"},…]}'
--
-- Prints one JSON object keyed by block id. Per block:
--   {"records":[…],"child":{…}|null,"last_exit":{…}|null}   live or exited block
--   {"gone":true}                                           block or session not found
--   {"error":{"code":"…","message":"…"}}                    any other error
--
-- Rex returns call errors as one string ending in `(status=404 code=not_found)`, not as a table, so the
-- code is parsed out of that trailing envelope only (the message may hold `code=…` text of its own). `rex.json.encode` writes an empty table as `{}`, so the output is
-- assembled here to keep `records` an array and `child`/`last_exit` explicit nulls.

local TERMINAL = "com.superlogical.terminal"

local function error_code(err)
  if type(err) == "table" then return err.code or "unknown", err.message or rex.json.encode(err) end
  local text = tostring(err)
  return text:match("%(status=[^%s)]*%s+code=([^%s)]+)%)%s*$") or "unknown", text
end


local function encode_array(list)
  if list == nil or next(list) == nil then return "[]" end
  return rex.json.encode(list)
end

local function encode_or_null(value)
  if value == nil then return "null" end
  return rex.json.encode(value)
end

-- `gone_codes` is a set of the exact codes that mean the target is gone for this call.
local function failure(err, gone_codes)
  local code, message = error_code(err)
  if gone_codes[code] then return '{"gone":true}' end
  return '{"error":' .. rex.json.encode({ code = code, message = message }) .. "}"
end

local ATTACH_GONE = { session_not_found = true }
local BLOCK_GONE = { not_found = true, session_not_found = true }

local targets = (rex.args or {}).blocks or {}

-- A block call into another session fails with 409 until that session is attached.
local attached = {}
for _, target in ipairs(targets) do
  local session = target.session
  if attached[session] == nil then
    local _, err = rex.session.attach({ session_id = session })
    attached[session] = err and { err = err } or { ok = true }
  end
end

local parts = {}
for _, target in ipairs(targets) do
  local args = { session_id = target.session, block_id = target.block }
  local entry
  local attach = attached[target.session]
  if attach.err then
    -- Only a missing session means gone here; any other attach error is reported as an error.
    entry = failure(attach.err, ATTACH_GONE)
  else
    local status, serr = rex.block.call(TERMINAL, "program_status", args)
    if serr then
      entry = failure(serr, BLOCK_GONE)
    else
      local process, perr = rex.block.call(TERMINAL, "process", args)
      if perr then
        entry = failure(perr, BLOCK_GONE)
      else
        local exit = process and process.last_exit
        entry = '{"records":' .. encode_array(status and status.records)
          .. ',"child":' .. encode_or_null(process and process.child)
          .. ',"last_exit":' .. encode_or_null(exit) .. "}"
      end
    end
  end
  parts[#parts + 1] = rex.json.encode(target.block) .. ":" .. entry
end

print("{" .. table.concat(parts, ",") .. "}")
