import { Context, Layer } from "effect"
import type { Harness as HarnessName } from "./domain/model.js"

/**
 * lak keeps no session ids, so a harness only starts runs.
 * @public Required by the PascalCase file naming rule.
 */
export interface Harness {
  readonly name: HarnessName
  readonly start: (input: {
    readonly model: string
    readonly prompt: string
    readonly effort?: string | undefined
  }) => ReadonlyArray<string>
}

export type NamedHarness<N extends HarnessName> = Harness & { readonly name: N }

export type HarnessRecord = { readonly [N in HarnessName]: NamedHarness<N> }

export interface HarnessesShape {
  readonly get: (name: HarnessName) => Harness
}

export class Harnesses extends Context.Service<Harnesses, HarnessesShape>()("lak/agent/Harnesses") {}

export const harnessesLayer = (harnesses: HarnessRecord): Layer.Layer<Harnesses> =>
  Layer.succeed(Harnesses, { get: (name) => harnesses[name] })
