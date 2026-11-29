// Oxlint JS plugin (alpha): enforces the file naming rule from the design's code-structure page.
//   PascalCase stem  -> the file must export a binding with exactly that name.
//   Any other file   -> kebab-case, and test files drop `.test` from the stem rule's view.
import { basename } from "node:path"

const KEBAB = /^[a-z0-9]+(-[a-z0-9]+)*$/
const PASCAL = /^[A-Z][A-Za-z0-9]*$/

const exportedNames = (body: ReadonlyArray<any>): Set<string> => {
  const names = new Set<string>()
  for (const node of body) {
    if (node.type === "ExportNamedDeclaration") {
      const d = node.declaration
      if (d?.id?.name !== undefined) names.add(d.id.name)
      for (const v of d?.declarations ?? []) if (v.id?.name !== undefined) names.add(v.id.name)
      for (const s of node.specifiers ?? []) names.add(s.exported.name ?? s.exported.value)
    } else if (node.type === "ExportDefaultDeclaration" && node.declaration?.id?.name !== undefined) {
      names.add(node.declaration.id.name)
    }
  }
  return names
}

const fileName = {
  meta: { type: "problem", schema: [] },
  create(context: any) {
    return {
      Program(node: any) {
        const file = basename(context.filename)
        const stem = file.slice(0, file.indexOf("."))
        const isTest = /\.test\.[cm]?[jt]sx?$/.test(file)
        if (isTest) {
          if (!KEBAB.test(stem)) {
            context.report({
              node,
              message: `Test file "${file}" must be kebab-case with ".test" as the only extra part (file-naming rule).`,
            })
          }
          return
        }
        if (PASCAL.test(stem)) {
          if (!exportedNames(node.body).has(stem)) {
            context.report({
              node,
              message: `PascalCase file "${file}" must export a binding named "${stem}"; otherwise rename it to kebab-case (file-naming rule).`,
            })
          }
        } else if (!KEBAB.test(stem) || file.slice(stem.length).split(".").length > 2) {
          context.report({
            node,
            message: `File "${file}" must be kebab-case, or PascalCase named after the one export (file-naming rule).`,
          })
        }
      },
    }
  },
}

export default { meta: { name: "naming" }, rules: { "file-name": fileName } }
