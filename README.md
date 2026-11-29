# local-agent-kit (`lak`)

`lak` starts a coding agent (Claude Code, Codex or pi) in a new Rex window and tells the parent agent when that agent needs attention. It reports lifecycle only. What the agent produced, the parent checks itself.

## Development

Node and pnpm come from mise (`.mise.toml`). All dependencies are pinned exactly. `pnpm-workspace.yaml` sets `minimumReleaseAge` to 7 days.

The unit suite needs a managed pi install, because the harness test loads pi's real parser: the first `pi` on PATH must be pi's managed launcher, or, with no `pi` on PATH, `~/.pi/agent` must hold the install.

```sh
mise exec -- pnpm install --frozen-lockfile # install
mise exec -- pnpm lint         # oxlint (non-type-aware)
mise exec -- pnpm lint:fix     # oxlint --fix
mise exec -- pnpm format       # oxfmt: write formatting
mise exec -- pnpm format:check # oxfmt --check
mise exec -- pnpm typecheck    # effect-tsgo tsc (tsc + Effect diagnostics) over src, test, vitest.config.ts
mise exec -- pnpm check        # format:check, lint, typecheck, test
mise exec -- pnpm test         # unit tests (test/unit)
mise exec -- pnpm test:live    # live tests (test/live); none yet
mise exec -- pnpm build        # tsc → dist/
mise exec -- node dist/bin.js --help
```

## Notes

- **SQLite migrator with `.sql` files: none.** `@effect/sql-sqlite-node@4.1.5` exports `run` and `fromFileSystem` (`node_modules/@effect/sql-sqlite-node/src/SqliteMigrator.ts`), built on `Migrator.make` in `node_modules/effect/src/sql/Migrator.ts`. The loaders (`fromFileSystem` in `node_modules/effect/src/sql/MigratorFileSystem.ts`, `fromGlob`, `fromBabelGlob`) only match `<id>_<name>.{js,ts,mjs,mts}` and `import()` them. `.sql` files are not supported. `run` accepts any custom `Loader`, so `shared/sqlite.ts` needs a small loader that reads `.sql` files.
- **Build:** TypeScript 7.0.2 `tsc` emits Node ESM (`module: nodenext`) with no workaround.
