import { Context, Layer } from "effect"
import type { Harness as HarnessName } from "./domain/model.js"

/** One CLI (claude, codex, pi): how to start it. lak keeps no session ids, so start is all it needs. */
export interface Harness {
  readonly name: HarnessName
  /** The argv that starts a new run with `prompt` as its first message. */
  readonly start: (input: { readonly model: string; readonly prompt: string }) => ReadonlyArray<string>
}

/** A harness whose `name` is the literal `N`, so a registry entry cannot sit under the wrong key. */
export type NamedHarness<N extends HarnessName> = Harness & { readonly name: N }

export type HarnessRecord = { readonly [N in HarnessName]: NamedHarness<N> }

export interface HarnessesShape {
  readonly get: (name: HarnessName) => Harness
}

export class Harnesses extends Context.Service<Harnesses, HarnessesShape>()("lak/agent/Harnesses") {}

/** Build the registry from one harness per name, so lookup is total. */
export const makeHarnesses = (harnesses: HarnessRecord): HarnessesShape => ({
  get: (name) => harnesses[name],
})

export const harnessesLayer = (harnesses: HarnessRecord): Layer.Layer<Harnesses> =>
  Layer.succeed(Harnesses, makeHarnesses(harnesses))
