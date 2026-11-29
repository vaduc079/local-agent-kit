#!/usr/bin/env node
// Stand-in for `rex`: appends {argv, stdin} to $FAKE_REX_DIR/calls.jsonl, then replays call N's entry of
// $FAKE_REX_RESPONSES (a JSON array; the last entry repeats). `hang` keeps the process open after
// printing and records its pid in $FAKE_REX_DIR/pid.
import { appendFileSync, existsSync, readFileSync, writeFileSync } from "node:fs"

const dir = process.env.FAKE_REX_DIR
const log = `${dir}/calls.jsonl`
const callIndex = existsSync(log) ? readFileSync(log, "utf8").split("\n").filter(Boolean).length : 0
appendFileSync(log, `${JSON.stringify({ argv: process.argv.slice(2), stdin: readFileSync(0, "utf8") })}\n`)

const responses = JSON.parse(process.env.FAKE_REX_RESPONSES ?? "[]")
const response = responses[Math.min(callIndex, responses.length - 1)] ?? {}
process.stderr.write(response.stderr ?? "")
process.stdout.write(response.stdout ?? "")
if (response.hang) {
  writeFileSync(`${dir}/pid`, String(process.pid))
  setInterval(() => {}, 1000)
} else {
  process.exitCode = response.exit ?? 0
}
