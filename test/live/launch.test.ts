import { spawnSync } from "node:child_process"
import { afterAll, beforeAll, describe, expect, it } from "vitest"
import { rex, Throwaway, type Target } from "../support/rex-live.js"

const SCRIPT = "src/integrations/rex/launch.lua"
const MARKER = "/lak-live-launch-marker"

const throwaway = new Throwaway()

// The script runs the way the Rex client runs it: `-s <session>`, args as JSON. The PATH marker checks that
// the caller's PATH reaches the terminal, as it does with `rex window new`.
const launch = (args: { session: string; cwd: string; label: string; argv: ReadonlyArray<string> }) => {
  const out = spawnSync(
    "rex",
    ["--autostart=false", "do", "-s", args.session, SCRIPT, "--args", JSON.stringify(args)],
    {
      encoding: "utf8",
      // @effect-diagnostics-next-line processEnv:off
      env: { ...process.env, PATH: `${MARKER}:${process.env["PATH"] ?? ""}` },
    },
  )
  expect(out.stderr).toBe("")
  expect(out.status).toBe(0)
  return JSON.parse(out.stdout) as { window_id: string; block_id: string }
}

const until = async (what: string, check: () => boolean, ms = 15_000): Promise<void> => {
  for (let waited = 0; waited < ms; waited += 100) {
    if (check()) return
    // oxlint-disable-next-line no-await-in-loop
    await new Promise((r) => setTimeout(r, 100))
  }
  throw new Error(`timed out after ${ms} ms waiting for ${what}`)
}

describe("launch.lua (live Rex)", () => {
  let home: Target

  beforeAll(() => {
    home = throwaway.newSession(["sleep", "300"])
  })

  afterAll(() => throwaway.cleanup())

  // The mute goes to the apps showing the session; no Rex API reads a tab's mute state back, so it is not checked.
  it("starts an unfocused, labelled window that runs argv as given in cwd and stays open after it exits", async () => {
    const cwd = process.cwd()
    const before = JSON.parse(rex("window", "ls", "-s", home.session, "--json")) as { active_window_id: string }
    const created = launch({
      session: home.session,
      cwd,
      label: "-launch-probe",
      // The terminal is 80 columns wide, so the script prints short verdicts rather than the long values.
      argv: [
        "sh",
        "-c",
        `[ "$PWD" = "$2" ] && echo cwd=ok; echo "args=$0,$1"; case ":$PATH:" in *:${MARKER}:*) echo path=ok;; esac; exit 3`,
        "-a",
        "--b",
        cwd,
      ],
    })

    const after = JSON.parse(rex("window", "ls", "-s", home.session, "--json")) as {
      active_window_id: string
      windows: Array<{ window_id: string; label: string }>
    }
    expect(after.active_window_id).toBe(before.active_window_id)
    expect(after.windows.find((w) => w.window_id === created.window_id)?.label).toBe("-launch-probe")

    const process_ = (): { last_exit: { exit_code: number } | null } =>
      JSON.parse(rex("block", "call", "-s", home.session, "-b", created.block_id, "process"))
    await until("the command to exit", () => process_().last_exit !== null)
    expect(process_().last_exit?.exit_code).toBe(3)

    const lines = rex("capture", "-s", home.session, "-b", created.block_id)
      .split("\n")
      .map((l) => l.trim())
    expect(lines).toEqual(expect.arrayContaining(["cwd=ok", "args=-a,--b", "path=ok"]))
  })
})
