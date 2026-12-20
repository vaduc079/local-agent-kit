-- Watch one Rex block and print what happens to it as JSON lines, until the block is gone.
--
-- Usage: rex --autostart=false do --fail-fast -s <block_id> -b <block_id> -e <script> \
--          --args '{"block":"block:…"}'
--
-- Lines, one JSON object each:
--   {"type":"snapshot","records":[…],"child":{…}|null,"last_exit":{…}|null}   first line
--   {"type":"status","id":"…","record":{…}}      an OSC 7501 program status report (id "" is the root)
--   {"type":"exited","exit_code":N}              the block's command exited
--   {"type":"closed"}                            the block or its session is gone (also stops, status 0)
--   {"type":"error","code":"…","message":"…"}    the snapshot read failed (stops, status 1)
--
-- Handlers are registered before the snapshot is read, so no report falls between the two.
-- The script only reports; the wake rules live in Go.
--
-- Rex returns call errors as one string ending in `(status=404 code=not_found)`, not as a table, so the
-- code is parsed out of that trailing envelope only. `rex.json.encode` writes an empty table as `{}`, so
-- the lines are assembled here to keep `records` an array and `child`/`last_exit` explicit nulls.

local TERMINAL = "com.superlogical.terminal"
local GONE = { not_found = true, session_not_found = true }

local session_id = rex.session_id
local block_id = (rex.args or {}).block
if not session_id or not block_id then
  io.stderr:write('usage: rex do -s <block> -b <block> wait-agent.lua --args \'{"block":"block:…"}\'\n')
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

local function emit(line)
  print(line)
  io.stdout:flush()
end

local function closed()
  emit('{"type":"closed"}')
  rex.stop(0)
end

rex.on("terminal.program_status_changed", function(ctx, ev)
  if ctx.block_id ~= block_id then return end
  emit('{"type":"status","id":' .. rex.json.encode(ev.id or "") .. ',"record":' .. encode_or_null(ev.record) .. "}")
end)

rex.on("terminal.child_exited", function(ctx, ev)
  if ctx.block_id ~= block_id then return end
  emit('{"type":"exited","exit_code":' .. encode_or_null(ev.exit_code) .. "}")
end)

rex.on("block_closed", function(_, ev)
  if ev.block_id == block_id then closed() end
end)

rex.on("session_destroyed", function(_, ev)
  if ev.session_id == session_id then closed() end
end)

-- A block call into another session fails with 409 until that session is attached.
local function read()
  local _, aerr = rex.session.attach({ session_id = session_id })
  if aerr then return nil, aerr, { session_not_found = true } end
  local args = { session_id = session_id, block_id = block_id }
  local status, serr = rex.block.call(TERMINAL, "program_status", args)
  if serr then return nil, serr, GONE end
  local process, perr = rex.block.call(TERMINAL, "process", args)
  if perr then return nil, perr, GONE end
  return {
    records = status and status.records,
    child = process and process.child,
    last_exit = process and process.last_exit,
  }
end

local snapshot, err, gone_codes = read()
if not snapshot then
  local code, message = error_code(err)
  if gone_codes[code] then return closed() end
  emit('{"type":"error","code":' .. rex.json.encode(code) .. ',"message":' .. rex.json.encode(message) .. "}")
  return rex.stop(1)
end

emit(
  '{"type":"snapshot","records":' .. encode_array(snapshot.records)
    .. ',"child":' .. encode_or_null(snapshot.child)
    .. ',"last_exit":' .. encode_or_null(snapshot.last_exit) .. "}"
)
