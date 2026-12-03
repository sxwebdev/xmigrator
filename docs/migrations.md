# Migration files and hooks

## Filenames and SQL

Place migration pairs in a single directory:

```text
100_create_users.up.sql
100_create_users.down.sql
```

A version is a positive int64, unique across the source. Names must match `[a-z][a-z0-9]*(?:_[a-z0-9]+)*`. Both files are required and must share the same version and name. Files without the `.sql` suffix are ignored; an invalid SQL filename or incomplete pair returns an error.

`100_create_users.up.sql`:

```sql
CREATE TABLE users (
    id BIGINT PRIMARY KEY,
    name TEXT NOT NULL
);
```

`100_create_users.down.sql`:

```sql
DROP TABLE users;
```

The complete SQL script is executed without splitting it at semicolons; only a [no-transaction](#no-transaction-migrations) script runs statement by statement. Empty SQL is only valid with an explicit directive. One leading UTF-8 BOM is removed; a repeated BOM is rejected. CRLF is normalized to LF, including repeated CR bytes immediately before LF. Standalone CR bytes are preserved because they do not terminate SQLite line comments. Normalizing an already normalized script leaves it unchanged. SHA-256 is computed over the complete normalized text, including comments and directives.

## Directives

Directives are standalone line comments before the first SQL token. Spaces or tabs may precede `--`. The prefix, keys, and values are case-sensitive; do not insert spaces within `key=value`. Each key may appear once; place different directives on separate lines. Ordinary comments may precede SQL. Unknown directives are rejected.

| Directive | Purpose |
| --- | --- |
| `-- xmigrator:noop` | Skip SQL for this phase; hooks may still run |
| `-- xmigrator:irreversible` | Down only: reject rollback |
| `-- xmigrator:hooks=seed-1` | Go hook revision for this phase |
| `-- xmigrator:sqlite-foreign-keys=off` | SQLite: disable FK enforcement before the transaction and check the entire database before commit |
| `-- xmigrator:sqlite-foreign-keys=on` | SQLite: explicitly enable FK enforcement for this phase |
| `-- xmigrator:no-transaction` | Run this phase outside a transaction, one statement at a time; see [No-transaction migrations](#no-transaction-migrations) |

`noop` and `irreversible` cannot be combined with SQL or with each other. An irreversible down cannot declare hooks or an FK directive. `no-transaction` requires SQL and cannot be combined with `noop`, `irreversible`, `hooks`, or `sqlite-foreign-keys`. Hook revisions must match `[A-Za-z0-9][A-Za-z0-9._-]{0,127}`.

For example, the down file of a migration with no reversible operation contains only:

```sql
-- xmigrator:irreversible
```

## Transaction ownership

Do not add BEGIN, COMMIT, ROLLBACK, SAVEPOINT, or their equivalents: the driver owns the transaction. Commands that violate this contract are rejected, including session SET/RESET, COPY STDIN/STDOUT, SQLite ATTACH/DETACH, and changes to critical PRAGMA settings. VACUUM and PostgreSQL CREATE/DROP INDEX CONCURRENTLY and REINDEX CONCURRENTLY cannot run in a transaction; they are rejected unless the script declares `no-transaction`.

PostgreSQL SET LOCAL and SET CONSTRAINTS are allowed, except for changes to standard_conforming_strings and session_replication_role. REFRESH MATERIALIZED VIEW CONCURRENTLY is allowed. PostgreSQL function bodies using BEGIN ATOMIC, SQLite trigger bodies using BEGIN/END, and CASE END are distinguished from outer transaction control.

Source validation is not a complete SQL parser or sandbox. Do not bypass transaction ownership through dynamic SQL, server functions, or hooks.

## No-transaction migrations

Some commands cannot run inside a transaction: PostgreSQL `CREATE INDEX CONCURRENTLY`, `DROP INDEX CONCURRENTLY`, `REINDEX ... CONCURRENTLY`, and `VACUUM` in both dialects. Declare `no-transaction` in the header of the file that needs it. Up and down are independent: an up file can build an index concurrently while its down file drops it in an ordinary transaction, or also concurrently.

```sql
-- 300_users_email_index.up.sql
-- xmigrator:no-transaction
DROP INDEX CONCURRENTLY IF EXISTS users_email_idx;
CREATE INDEX CONCURRENTLY users_email_idx ON users (email);
```

```sql
-- 300_users_email_index.down.sql
-- xmigrator:no-transaction
DROP INDEX CONCURRENTLY IF EXISTS users_email_idx;
```

`xmigrator create --no-transaction` (or `CreateOptions.NoTransaction`) writes the directive into both new files.

How it runs:

- The script is split into top-level statements by the same dialect-aware lexer that validates it, so function bodies, dollar quotes, and `BEGIN ATOMIC` stay intact. Each statement is sent on its own in autocommit mode. PostgreSQL would wrap several statements sent together in an implicit transaction, where `CONCURRENTLY` fails.
- The run lock is held for the whole step. The PostgreSQL lock is a session-level advisory lock on the same connection, not a transaction, so concurrent index builds do not wait for it.
- PostgreSQL `DDLLockTimeout` and `StatementTimeout` do not apply: they are meant for short transactional DDL, while a concurrent index build waits for every older transaction (a lock wait that `lock_timeout` would abort) and can run for a long time. Each statement inherits the session's own `lock_timeout` and `statement_timeout`, for example from the connection's runtime parameters. `standard_conforming_strings` is on for the statement and restored afterwards. SQLite enables foreign-key enforcement as in an ordinary migration.
- After the last statement, history is checked again and written in its own short transaction.
- Transaction control and every `SET`, including `SET LOCAL` and `SET CONSTRAINTS`, are rejected: outside a transaction they would either do nothing or leak into later steps.
- Hooks are not allowed because they receive a transaction executor.

There is no rollback. If a statement fails, the statements before it stay committed, the history does not record the migration, and the error wraps `ErrNoTxIncomplete`. `MigrationError.Statement` is the 1-based number of the failed statement. A failure while recording history after all statements succeeded also wraps `ErrNoTxIncomplete`, unless the commit outcome is known to be successful. A canceled context stops the run between statements, or interrupts the running one.

The migration stays pending and the next `Up` runs it again from the first statement, so write it to be repeatable: `IF EXISTS` / `IF NOT EXISTS`, and guarded data changes. A failed or interrupted `CREATE INDEX CONCURRENTLY` leaves an INVALID index that `CREATE INDEX ... IF NOT EXISTS` would silently keep. Drop it first, as in the example above. The same applies to down: if the history update fails after the down SQL ran, the migration stays applied and the next `Down` repeats the down SQL.

A driver must implement `NoTxSession` to run these migrations. With a driver that does not, `Up`/`Down` fail with `ErrUnsupported` during planning, before any step of the run executes. The bundled pgx and SQLite drivers implement it.

## Typed hooks

Use hooks for transformations that benefit from Go code, such as serialization, computing values, or validating data. Keep simple inserts in SQL.

Add `-- xmigrator:hooks=seed-1` before CREATE TABLE in `100_create_users.up.sql`, then register the callback:

```go
runner, err := xmigrator.New(source, driver,
    xmigrator.WithHooks[pgx.Tx](map[xmigrator.Version]xmigrator.Hooks[pgx.Tx]{
        100: {
            UpRevision: "seed-1",
            AfterUp: func(ctx context.Context, tx pgx.Tx) error {
                _, err := tx.Exec(ctx,
                    "INSERT INTO users (id, name) VALUES ($1, $2)",
                    1, "example",
                )
                return err
            },
        },
    }),
)
```

Here, `pgx.Tx` is imported from `github.com/jackc/pgx/v5`; SQLite uses `sqlite.Tx` from its driver. The down file with DROP TABLE needs no callback or hooks directive.

Execution order is BEGIN → BeforeUp/BeforeDown → SQL → AfterUp/AfterDown → history insert/delete → COMMIT. A callback error rolls back that step's SQL and history. Use the supplied executor, close Rows/Stmt, and do not call Commit/Rollback. External HTTP requests, messages, and filesystem writes do not roll back with the database.

UpRevision covers both up callbacks; DownRevision covers both down callbacks. A revision is a manually assigned identifier, not a function name or automatic hash. A callback requires a matching revision in the registry and its file; without callbacks, the revision is empty. Registering the same version more than once through WithHooks returns an error.

Up/Down check the registry for the entire source, including unselected steps. Revisions are stored in history. Changing code without changing its revision cannot be detected automatically. Accept a changed down definition through explicit [repair](operations.md#repairing-down).

The standalone CLI cannot execute application Go callbacks. Use application startup or an embedded CLI with the same registry for these migrations. Status, Validate, and repair work without callbacks; successful file validation does not prove that the standalone binary can execute a source with hooks.

## Creating files

```go
files, err := xmigrator.Create(ctx, xmigrator.CreateOptions{
    Dir: "./migrations",
    Name: "create_users",
})
```

The directory must already exist. Without Version, Create uses a UTC timestamp in YYYYMMDDhhmmss format. Both generated files contain TODO comments: fill them with SQL or directives before validate/up. A version collision returns ErrVersionExists, including equal versions with different names.

Create uses exclusive files and a directory recheck. A process crash may leave an incomplete pair; restore or remove it before validation. Use Validate in CI to detect collisions after merging branches.
