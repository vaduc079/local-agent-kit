-- Start an agent's window and mute its tab on every app showing the session, in one `rex do` call.
--
-- Usage: rex --autostart=false do -s <caller_block_id> -e <script> \
--          --args '{"cwd":"/…","label":"…","argv":["claude",…]}'
--
-- Emits 2-phase NDJSON:
--   1) {"phase":"resolved","session_id":"session:…"}  (flushed before new_window)
--   2) {"phase":"launched","session_id":"session:…","window_id":"window:…","block_id":"block:…"}
--
-- If the caller block is gone or Rex is unreachable, `rex` exits 3 or 4 before Lua runs (no phase 1 line).
-- After phase 1 is flushed, any failure means new_window may have started the agent. A failed mute is skipped.
--
-- The options match `rex window new --focus=false --keep-open --interactive -c <cwd> <label> -- <argv…>`.
-- That command also hands the caller's PATH to the terminal, so the agent is found where lak would find it.

local a = rex.args or {}
local sid = rex.session_id
print(rex.json.encode({ phase = "resolved", session_id = sid }))
io.stdout:flush()

local window, err = rex.session.new_window({
  session_id = sid,
  window_label = a.label,
  focus = false,
  layout = rex.layout.block({
    flavor = "com.superlogical.terminal.shell",
    options = {
      command = a.argv,
      cwd = a.cwd,
      interactive = true,
      env = { PATH = os.getenv("PATH") },
      exit = { on_completion = false },
    },
  }),
})
if err then error(err, 0) end

local ok, listed = pcall(rex.call, "client.list", { session_id = sid, kinds = { "app" } })
for _, client in ipairs((ok and listed and listed.clients) or {}) do
  pcall(rex.call, "client.perform", {
    client_id = client.client_id,
    action = "client.tab.mute",
    session_id = sid,
    args = { muted = true, window_id = window.window_id },
  })
end

print(rex.json.encode({
  phase = "launched",
  session_id = sid,
  window_id = window.window_id,
  block_id = window.block_ids[1],
}))
