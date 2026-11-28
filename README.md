# local-agent-kit (`lak`)

`lak` starts a coding agent (Claude Code, Codex or pi) in a new Rex window and tells the parent agent when that agent needs attention. It reports lifecycle only. What the agent produced, the parent checks itself.

## Development

Node comes from mise (`.mise.toml`). All dependencies are pinned exactly.

```sh
mise exec -- npm ci            # install
mise exec -- npm run typecheck # tsc over src, test, vitest.config.ts
mise exec -- npm test          # unit tests (test/unit)
mise exec -- npm run test:live # live tests (test/live); none yet
mise exec -- npm run build     # tsc → dist/
mise exec -- node dist/bin.js --help
```

## Notes

- **SQLite migrator with `.sql` files: none.** `@effect/sql-sqlite-node@4.1.5` exports `run` and `fromFileSystem` (`node_modules/@effect/sql-sqlite-node/src/SqliteMigrator.ts`), built on `Migrator.make` in `node_modules/effect/src/sql/Migrator.ts`. The loaders (`fromFileSystem` in `node_modules/effect/src/sql/MigratorFileSystem.ts`, `fromGlob`, `fromBabelGlob`) only match `<id>_<name>.{js,ts,mjs,mts}` and `import()` them. `.sql` files are not supported. `run` accepts any custom `Loader`, so `shared/sqlite.ts` needs a small loader that reads `.sql` files.
- **Build:** TypeScript 7.0.2 `tsc` emits Node ESM (`module: nodenext`) with no workaround.
