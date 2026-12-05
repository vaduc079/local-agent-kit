-- Start an agent's window and mute its tab on every app showing the session, in one `rex do` call.
--
-- Usage: rex do --autostart=false -s <session> launch.lua \
--          --args '{"session":"session:…","cwd":"/…","label":"…","argv":["claude",…]}'
--
-- Prints {"window_id":"window:…","block_id":"block:…"}. A failed window request raises, so rex exits 1
-- with the server's message on stderr. A failed mute is skipped: the window is there either way.
--
-- The options match `rex window new --focus=false --keep-open --interactive -c <cwd> <label> -- <argv…>`.
-- That command also hands the caller's PATH to the terminal, so the agent is found where lak would find it.

local a = rex.args or {}

local window, err = rex.session.new_window({
  session_id = a.session,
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

local listed = rex.call("client.list", { session_id = a.session, kinds = { "app" } })
for _, client in ipairs((listed or {}).clients or {}) do
  rex.client.perform({
    client_id = client.client_id,
    action = "client.tab.mute",
    session_id = a.session,
    args = { muted = true, window_id = window.window_id },
  })
end

print(rex.json.encode({ window_id = window.window_id, block_id = window.block_ids[1] }))
