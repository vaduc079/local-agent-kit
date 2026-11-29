import { basename, extname } from "node:path"

const KEBAB = /^[a-z0-9]+(-[a-z0-9]+)*$/
const PASCAL = /^[A-Z][A-Za-z0-9]*$/

interface Named {
  readonly name?: string
  readonly value?: string
}

interface ExportNode {
  readonly type: string
  readonly declaration?: {
    readonly id?: Named | null
    readonly declarations?: ReadonlyArray<{ readonly id: Named }>
  } | null
  readonly specifiers?: ReadonlyArray<{ readonly exported: Named }>
}

interface Program {
  readonly body: ReadonlyArray<ExportNode>
}

interface Context {
  readonly filename: string
  report(problem: { node: Program; message: string }): void
}

const hasExport = (body: Program["body"], name: string): boolean =>
  body.some((node) => {
    if (node.type !== "ExportNamedDeclaration") return false
    const d = node.declaration
    return (
      d?.id?.name === name ||
      (d?.declarations ?? []).some((v) => v.id.name === name) ||
      (node.specifiers ?? []).some((s) => (s.exported.name ?? s.exported.value) === name)
    )
  })

const fileName = {
  meta: { type: "problem", schema: [] },
  create(context: Context) {
    return {
      Program(node: Program) {
        const file = basename(context.filename)
        const base = file.slice(0, file.length - extname(file).length)
        const isTest = base.endsWith(".test")
        const stem = isTest ? base.slice(0, -".test".length) : base
        const report = (message: string) => context.report({ node, message: `${message} (file-naming rule).` })
        if (isTest) {
          if (!KEBAB.test(stem)) report(`Test file "${file}" must be kebab-case with ".test" as the only extra part`)
        } else if (PASCAL.test(stem)) {
          if (!hasExport(node.body, stem)) {
            report(`PascalCase file "${file}" must export a binding named "${stem}"; otherwise rename it to kebab-case`)
          }
        } else if (!KEBAB.test(stem)) {
          report(`File "${file}" must be kebab-case, or PascalCase named after the one export`)
        }
      },
    }
  },
}

export default { meta: { name: "naming" }, rules: { "file-name": fileName } }
