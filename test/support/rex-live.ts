import { type ChildProcess, execFileSync, spawn, spawnSync } from "node:child_process"
import { createHash } from "node:crypto"
import { existsSync, readFileSync, rmSync } from "node:fs"
import { basename, dirname, isAbsolute, join } from "node:path"

export type Target = { session: string; block: string }

export type RexResult = { status: number | null; stdout: string; stderr: string }

export const ABSENT = "00000000-0000-7000-8000-000000000000"
export const ABSENT_2 = "00000000-0000-7000-8000-000000000001"

const base = (server?: string): ReadonlyArray<string> => [
  "--autostart=false",
  ...(server === undefined ? [] : ["-S", server]),
]

export const rex = (...args: ReadonlyArray<string>): string =>
  execFileSync("rex", [...base(), ...args], { encoding: "utf8" })

export const rexResult = (args: ReadonlyArray<string>, server?: string): RexResult => {
  const out = spawnSync("rex", [...base(server), ...args], { encoding: "utf8" })
  return { status: out.status, stdout: out.stdout, stderr: out.stderr }
}

/** Shell that reports each line it reads as an OSC 7501 state (`exit` exits with 5). */
export const REPORTER = [
  "sh",
  "-c",
  "while IFS= read -r l; do case $l in exit) exit 5;; *) printf '\\033]7501;state=%s:app=probe\\033\\\\' \"$l\";; esac; done",
] as const

export class Throwaway {
  readonly sessions: Array<{ session: string; server?: string }> = []

  newSession(command: ReadonlyArray<string>, server?: string): Target {
    const out = JSON.parse(rexResult(["session", "new", "--json", "--", ...command], server).stdout) as {
      session_id: string
      initial_windows: Array<{ block_ids: Array<string> }>
    }
    this.sessions.push(server === undefined ? { session: out.session_id } : { session: out.session_id, server })
    return { session: out.session_id, block: out.initial_windows[0]!.block_ids[0]! }
  }

  newWindow(
    session: string,
    flags: ReadonlyArray<string>,
    command: ReadonlyArray<string>,
  ): Target & { window: string } {
    const out = JSON.parse(rex("window", "new", "-s", session, "--json", ...flags, "--", ...command)) as {
      window_id: string
      block_ids: Array<string>
    }
    return { session, window: out.window_id, block: out.block_ids[0]! }
  }

  say(target: Target, text: string): void {
    rex("send", "-s", target.session, "-b", target.block, `${text}\n`)
  }

  cleanup(deadServers: ReadonlySet<string> = new Set()): void {
    const failures: Array<Error> = []
    for (const { session, server } of this.sessions) {
      if (server !== undefined && deadServers.has(server)) continue
      const out = rexResult(["session", "kill", session], server)
      // Exit 3 is Rex's "target not found": the session is already gone.
      if (out.status !== 0 && out.status !== 3) {
        failures.push(new Error(`kill ${session} exited ${String(out.status)}: ${out.stderr.trim()}`))
      }
    }
    if (failures.length > 0) throw new AggregateError(failures, "session cleanup failed")
  }
}

export class Watch {
  readonly lines: Array<string> = []
  stderr = ""
  readonly exited: Promise<number | null>
  private partial = ""

  constructor(readonly child: ChildProcess) {
    child.stdout!.setEncoding("utf8")
    child.stdout!.on("data", (chunk: string) => {
      const parts = (this.partial + chunk).split("\n")
      this.partial = parts.pop() ?? ""
      this.lines.push(...parts.filter((l) => l !== ""))
    })
    child.stderr!.setEncoding("utf8")
    child.stderr!.on("data", (chunk: string) => (this.stderr += chunk))
    this.exited = new Promise((resolve) => child.on("close", (code) => resolve(code)))
  }

  json(): Array<Record<string, any>> {
    return this.lines.filter((l) => l.startsWith("{")).map((l) => JSON.parse(l) as Record<string, any>)
  }

  async until(predicate: (lines: Array<Record<string, any>>) => boolean, ms = 15_000): Promise<void> {
    for (let waited = 0; waited < ms; waited += 50) {
      if (predicate(this.json())) return
      // oxlint-disable-next-line no-await-in-loop
      await new Promise((r) => setTimeout(r, 50))
    }
    throw new Error(`timed out after ${ms} ms; lines so far: ${this.lines.join(" | ")}; stderr: ${this.stderr}`)
  }

  async exitCode(ms = 15_000): Promise<number | null> {
    return await Promise.race([
      this.exited,
      new Promise<never>((_, reject) => setTimeout(() => reject(new Error(`still running after ${ms} ms`)), ms)),
    ])
  }

  kill(): void {
    this.child.kill("SIGTERM")
  }
}

export const startWatch = (target: Target, script: string, options: { server?: string } = {}): Watch =>
  new Watch(
    spawn(
      "rex",
      [
        ...base(options.server),
        "do",
        "--fail-fast",
        "-s",
        target.session,
        "-b",
        target.block,
        script,
        "--args",
        JSON.stringify({ session: target.session, block: target.block }),
      ],
      { stdio: ["ignore", "pipe", "pipe"] },
    ),
  )

/**
 * Rex keeps `servers/<sha256(endpoint)>/{runtime.json,start.lock}` for every server it runs, even with
 * `--state-dir`. The default server's `log_path` (`servers/<sha>.log`) tells where `servers/` is on this
 * platform, so call this before starting the throwaway server: teardown must not need the default server.
 */
export const serverFolder = (address: string): string => {
  const status = rexResult(["server", "status", "--json"])
  const logPath = status.status === 0 ? (JSON.parse(status.stdout) as { log_path?: unknown }).log_path : undefined
  const isServersLog = typeof logPath === "string" && isAbsolute(logPath) && basename(dirname(logPath)) === "servers"
  if (!isServersLog) {
    throw new Error(
      `cannot locate Rex's servers/ folder (server status exited ${String(status.status)}, log_path ${JSON.stringify(logPath)}): ${status.stderr.trim()}`,
    )
  }
  return join(dirname(logPath), createHash("sha256").update(address).digest("hex"))
}

export const removeServerFolder = (folder: string, address: string): void => {
  if (existsSync(folder)) {
    const endpoint = (JSON.parse(readFileSync(join(folder, "runtime.json"), "utf8")) as { endpoint?: string }).endpoint
    if (endpoint !== address) throw new Error(`${folder} names ${String(endpoint)}, not ${address}; left in place`)
    rmSync(folder, { recursive: true })
  }
  if (existsSync(folder)) throw new Error(`${folder} is still there after cleanup`)
}
