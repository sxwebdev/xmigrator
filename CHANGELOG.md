# Changelog

## v0.1.2 — 2026-12-25

- Homebrew now installs the prebuilt CLI on macOS and Linux for arm64 and x86_64. The install command remains `brew install sxwebdev/tap/xmigrator`.
- Update the SQLite engine bundled with the CLI to `modernc.org/sqlite` v1.64.0 and the CLI framework to `urfave/cli` v3.16.2.
- Extend the PostgreSQL integration test matrix to PostgreSQL 19.

## v0.1.1 — 2026-12-03

- Add the `-- xmigrator:no-transaction` header directive for migrations that cannot run in a transaction: PostgreSQL `CREATE`/`DROP INDEX CONCURRENTLY`, `REINDEX ... CONCURRENTLY`, and `VACUUM`. The script runs statement by statement in autocommit mode under the run lock, and history is recorded afterwards in its own transaction. A partial failure keeps earlier statements, leaves the migration pending, wraps `ErrNoTxIncomplete`, and reports the failed statement in `MigrationError.Statement`; such scripts must be safe to rerun.
- Add the optional `NoTxSession` driver interface, implemented by the pgx and SQLite drivers. Drivers without it fail with `ErrUnsupported` before any step runs. PostgreSQL no-transaction statements inherit the session's `lock_timeout` and `statement_timeout` instead of `DDLLockTimeout` and `StatementTimeout`.
- Add `CreateOptions.NoTransaction` and `create --no-transaction` to start both new files with the directive.
- Install the CLI with `brew install sxwebdev/tap/xmigrator`: a source formula with bottles for macOS on Apple Silicon and Linux x86_64 replaces the macOS cask in this repository. Move an existing cask installation with `brew uninstall --cask xmigrator && brew untap sxwebdev/xmigrator`.
- Update pgx to v5.13.0, urfave/cli to v3.14.0, and golang.org/x modules.

## v0.1.0 — 2026-10-01

Initial release:

- Dependency-free Go core with separately installed PostgreSQL, SQLite, and CLI modules.
- PostgreSQL support through native pgx v5 and SQLite through an application-owned database/sql connection pool.
- Transactional up/down migrations with step limits, run locking, and support for late migration versions.
- Typed transaction hooks with explicit revisions, optional checksum verification, and pluggable logging.
- Migration file creation, source validation, read-only status, scoped drop, and explicit down metadata repair.
- urfave/cli v3 adapter and installable xmigrator command with PostgreSQL and SQLite engines.
- Manual GitHub Actions releases with coordinated module tags, GoReleaser CLI archives, and SHA-256 checksums.
