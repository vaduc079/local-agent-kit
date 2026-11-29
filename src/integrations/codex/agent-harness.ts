import type { NamedHarness } from "../../agent/Harness.js"
import * as client from "./client.js"

export const codexHarness: NamedHarness<"codex"> = {
  name: "codex",
  start: client.startArgv,
}
