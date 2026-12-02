import { Context, type Effect } from "effect"
import type { MrError } from "./domain/errors.js"
import type { MrRef, MrSnapshot } from "./domain/model.js"

export interface ForgeShape {
  /**
   * One read of the merge request. Fails `NOT_FOUND` when it does not exist or the login cannot see it,
   * `FORGE_UNAVAILABLE` when the forge's CLI is missing or not logged in, else `FORGE_ERROR`.
   * `notesAfter` bounds how far back `notes` goes; see `MrSnapshot.notes`.
   */
  readonly read: (ref: MrRef, notesAfter?: string) => Effect.Effect<MrSnapshot, MrError>
}

export class Forge extends Context.Service<Forge, ForgeShape>()("lak/merge-request/Forge") {}
