package integration_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	x "github.com/sxwebdev/xmigrator"
	pgdriver "github.com/sxwebdev/xmigrator/driver/pgx"
	sqdriver "github.com/sxwebdev/xmigrator/driver/sqlite"
	"github.com/sxwebdev/xmigrator/internal/contracttest"
)

func TestPGConcurrentIndexWithoutTransaction(t *testing.T) {
	b := pgBackend(t)
	files := fstest.MapFS{}
	contracttest.Pair(files, 1, "CREATE TABLE entries(id INT PRIMARY KEY, email TEXT);INSERT INTO entries SELECT g, 'u'||g FROM generate_series(1,100) g;", "DROP TABLE entries;")
	contracttest.Pair(files, 2, "-- xmigrator:no-transaction\nDROP INDEX CONCURRENTLY IF EXISTS entries_email_idx;\nCREATE INDEX CONCURRENTLY entries_email_idx ON entries(email);\nREINDEX INDEX CONCURRENTLY entries_email_idx;\nVACUUM entries;", "-- xmigrator:no-transaction\nDROP INDEX CONCURRENTLY IF EXISTS entries_email_idx;")
	source, _ := x.NewSource(files, ".")
	runner, err := x.New(source, b.Driver)
	if err != nil {
		t.Fatal(err)
	}
	result, err := runner.Up(t.Context(), 0)
	if err != nil || len(result.Actions) != 2 || result.Actions[0].NoTransaction || !result.Actions[1].NoTransaction {
		t.Fatalf("up: %+v %v", result, err)
	}
	valid := "SELECT count(*) FROM pg_index i JOIN pg_class c ON c.oid=i.indexrelid WHERE c.relname='entries_email_idx' AND c.relnamespace=current_schema()::regnamespace AND i.indisvalid"
	if n, err := b.Count(t.Context(), valid); err != nil || n != 1 {
		t.Fatalf("concurrent index is missing or invalid: %d %v", n, err)
	}
	if result, err = runner.Down(t.Context(), 1); err != nil || len(result.Actions) != 1 || !result.Actions[0].NoTransaction {
		t.Fatalf("down: %+v %v", result, err)
	}
	if n, err := b.Count(t.Context(), "SELECT count(*) FROM pg_class WHERE relname='entries_email_idx' AND relnamespace=current_schema()::regnamespace"); err != nil || n != 0 {
		t.Fatalf("index survived down: %d %v", n, err)
	}
}

func TestPGNoTransactionLockTimeoutAndRetry(t *testing.T) {
	b := pgBackend(t)
	pool := reviewPG(t)
	files := fstest.MapFS{}
	contracttest.Pair(files, 1, "CREATE TABLE entries(id INT PRIMARY KEY, email TEXT);", "DROP TABLE entries;")
	source, _ := x.NewSource(files, ".")
	runner, err := x.New(source, b.Driver)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = runner.Up(t.Context(), 0); err != nil {
		t.Fatal(err)
	}
	var schema string
	if err = b.Driver.WithSession(t.Context(), func(session x.Session[pgx.Tx]) error {
		_, err := session.InTx(t.Context(), x.Script{Kind: x.DownNoop}, func(tx x.Transaction[pgx.Tx]) error {
			return tx.Executor().QueryRow(t.Context(), "SELECT current_schema()").Scan(&schema)
		})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	config := pool.Config().ConnConfig.Copy()
	config.RuntimeParams["search_path"] = schema
	// No-transaction statements inherit the session lock_timeout; a configured DDLLockTimeout must not apply.
	config.RuntimeParams["lock_timeout"] = "100ms"
	driver, err := pgdriver.FromConfig(config, pgdriver.Config{MetadataSchema: "meta_" + schema, DDLLockTimeout: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	contracttest.Pair(files, 2, "-- xmigrator:no-transaction\nDROP INDEX CONCURRENTLY IF EXISTS entries_email_idx;\nCREATE INDEX CONCURRENTLY entries_email_idx ON entries(email);", "-- xmigrator:no-transaction\nDROP INDEX CONCURRENTLY IF EXISTS entries_email_idx;")
	runner, err = x.New(source, driver)
	if err != nil {
		t.Fatal(err)
	}
	blocker, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blocker.Rollback(context.WithoutCancel(t.Context())) })
	if _, err = blocker.Exec(t.Context(), "LOCK TABLE "+pgx.Identifier{schema, "entries"}.Sanitize()+" IN SHARE UPDATE EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	result, err := runner.Up(t.Context(), 0)
	failure, ok := errors.AsType[*x.MigrationError](err)
	pgerr, server := errors.AsType[*pgconn.PgError](err)
	if !ok || !server || pgerr.Code != "55P03" || failure.Statement != 2 || !errors.Is(err, x.ErrNoTxIncomplete) || len(result.Actions) != 0 {
		t.Fatalf("lock timeout: %+v %v", result, err)
	}
	if err = blocker.Rollback(t.Context()); err != nil {
		t.Fatal(err)
	}
	if result, err = runner.Up(t.Context(), 0); err != nil || len(result.Actions) != 1 {
		t.Fatalf("retry: %+v %v", result, err)
	}
}

func TestSQLiteVacuumWithoutTransaction(t *testing.T) {
	db, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "vacuum.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	driver, err := sqdriver.FromDB(db, sqdriver.Config{})
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	contracttest.Pair(files, 1, "CREATE TABLE entries(id INTEGER PRIMARY KEY);", "DROP TABLE entries;")
	contracttest.Pair(files, 2, "-- xmigrator:no-transaction\nDELETE FROM entries;\nVACUUM;", "-- xmigrator:noop\n")
	source, _ := x.NewSource(files, ".")
	runner, err := x.New(source, driver)
	if err != nil {
		t.Fatal(err)
	}
	result, err := runner.Up(t.Context(), 0)
	if err != nil || len(result.Actions) != 2 || !result.Actions[1].NoTransaction {
		t.Fatalf("vacuum: %+v %v", result, err)
	}
	files["2_m2.up.sql"] = &fstest.MapFile{Data: []byte("DELETE FROM entries;VACUUM;")}
	if _, err = x.Validate(t.Context(), source); !errors.Is(err, x.ErrUnsafeSQL) {
		t.Fatalf("transactional VACUUM accepted: %v", err)
	}
}
