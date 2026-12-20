-- Read program status, process info, and window_id for one Rex block in one `rex do` call.
--
-- Usage: rex --autostart=false do -s <block_id> -b <block_id> -e <script> \
--          --args '{"block":"block:…"}'
--
-- Prints one JSON object:
--   {"session_id":"…","window_id":"…","records":[…],"child":{…}|null,"last_exit":{…}|null}   live or exited block
--   {"gone":true}                                                                            block or session not found
--   {"error":{"code":"…","message":"…"}}                                                     any other error
--
-- Rex returns call errors as one string ending in `(status=404 code=not_found)`, not as a table, so the
-- code is parsed out of that trailing envelope only (the message may hold `code=…` text of its own).
-- `rex.json.encode` writes an empty table as `{}`, so the output is assembled here to keep `records` an
-- array and `child`/`last_exit` explicit nulls.

local TERMINAL = "com.superlogical.terminal"
local ATTACH_GONE = { session_not_found = true }
local BLOCK_GONE = { not_found = true, session_not_found = true }

local sid = rex.session_id
local block_id = (rex.args or {}).block
if not sid or not block_id then
  io.stderr:write('usage: rex do -s <block> -b <block> read-state.lua --args \'{"block":"block:…"}\'\n')
  os.exit(2)
end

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

local function failure(err, gone_codes)
  local code, message = error_code(err)
  if gone_codes[code] then return '{"gone":true}' end
  return '{"error":' .. rex.json.encode({ code = code, message = message }) .. "}"
end

local function find_window_id(attached, target_block)
  local view = attached and attached.view
  local windows = view and view.windows
  if type(windows) ~= "table" then return nil end
  for _, w in ipairs(windows) do
    if type(w.layers) == "table" then
      for _, layer in ipairs(w.layers) do
        if type(layer.blocks) == "table" then
          for _, b in ipairs(layer.blocks) do
            if b.block_id == target_block then
              return w.window_id
            end
          end
        end
      end
    end
    if w.focused_block_id == target_block then
      return w.window_id
    end
  end
  return nil
end

-- A block call into another session fails with 409 until that session is attached; attach also returns view.windows.
local attached, aerr = rex.session.attach({ session_id = sid })
if aerr then
  print(failure(aerr, ATTACH_GONE))
  return
end

local args = { session_id = sid, block_id = block_id }
local status, serr = rex.block.call(TERMINAL, "program_status", args)
if serr then
  print(failure(serr, BLOCK_GONE))
  return
end

local process, perr = rex.block.call(TERMINAL, "process", args)
if perr then
  print(failure(perr, BLOCK_GONE))
  return
end

local window_id = find_window_id(attached, block_id)
if window_id == nil then
  print('{"error":{"code":"unknown","message":"window_id not found for block"}}')
  return
end
print(
  '{"session_id":' .. rex.json.encode(sid)
    .. ',"window_id":' .. rex.json.encode(window_id)
    .. ',"records":' .. encode_array(status and status.records)
    .. ',"child":' .. encode_or_null(process and process.child)
    .. ',"last_exit":' .. encode_or_null(process and process.last_exit) .. "}"
)
