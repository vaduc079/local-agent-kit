import type { NamedHarness } from "../../agent/Harness.js"
import * as client from "./client.js"

export const agyHarness: NamedHarness<"agy"> = {
  name: "agy",
  start: client.startArgv,
}
