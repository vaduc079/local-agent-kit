import { dirname, relative, resolve } from "node:path"
import { fileURLToPath } from "node:url"

const SRC = fileURLToPath(new URL("../src/", import.meta.url))
const CLIENT = /^(client|[A-Z][A-Za-z0-9]*Client)\.ts$/

// Integration targets resolve to "own" or "other integration" relative to the importer.
const ALLOWED: Readonly<Record<string, ReadonlyArray<string>>> = {
  "agent/domain": ["agent/domain", "shared"],
  agent: ["agent", "agent/domain", "shared"],
  mcp: ["mcp", "agent", "agent/domain", "app", "merge-request", "shared"],
  "integration adapter": [
    "own integration",
    "agent",
    "agent/domain",
    "merge-request",
    "merge-request/domain",
    "shared",
  ],
  "integration client": ["own integration", "shared"],
  "merge-request/domain": ["merge-request/domain", "shared"],
  "merge-request": ["merge-request", "merge-request/domain", "shared"],
  shared: ["shared"],
  app: ["app", "mcp", "agent", "agent/domain", "merge-request", "shared"],
  "app/layers.ts": [
    "app",
    "mcp",
    "agent",
    "agent/domain",
    "merge-request",
    "merge-request/domain",
    "own integration",
    "other integration",
    "shared",
  ],
}

interface Place {
  readonly layer: string
  readonly tool?: string
}

const placeOf = (file: string): Place => {
  const path = relative(SRC, file)
  const [top = "", sub = "", name = ""] = path.split("/")
  if (path.startsWith("..")) return { layer: "outside src" }
  if (top === "bin.ts") return { layer: "app" }
  if (top === "agent" || top === "merge-request") return { layer: sub === "domain" ? `${top}/domain` : top }
  if (top === "integrations") {
    return { layer: CLIENT.test(name) ? "integration client" : "integration adapter", tool: sub }
  }
  return { layer: top }
}

interface ImportNode {
  readonly source?: { readonly value?: unknown } | null
}

interface Context {
  readonly filename: string
  report(problem: { node: ImportNode; message: string }): void
}

const imports = {
  meta: { type: "problem", schema: [] },
  create(context: Context) {
    const from = placeOf(context.filename)
    // The wiring exception applies to the importer only; targets stay in `app`.
    const fromLayer = relative(SRC, context.filename) === "app/layers.ts" ? "app/layers.ts" : from.layer
    const check = (node: ImportNode) => {
      const spec = node.source?.value
      if (typeof spec !== "string" || !spec.startsWith(".")) return
      const to = placeOf(resolve(dirname(context.filename), spec))
      const isIntegration = to.tool !== undefined
      const target = isIntegration ? (to.tool === from.tool ? "own integration" : "other integration") : to.layer
      if (ALLOWED[fromLayer]?.includes(target)) return
      context.report({
        node,
        message: `${fromLayer} must not import ${isIntegration ? `integrations/${to.tool}` : target} ("${spec}"); see "Layout and layers" in AGENTS.md (layer rule).`,
      })
    }
    return {
      ImportDeclaration: check,
      ExportNamedDeclaration: check,
      ExportAllDeclaration: check,
      ImportExpression: check,
    }
  },
}

export default { meta: { name: "layers" }, rules: { imports } }
