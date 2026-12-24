package xmigrator_test

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	x "github.com/sxwebdev/xmigrator"
	"github.com/sxwebdev/xmigrator/internal/contracttest"
)

const noTx = "-- xmigrator:no-transaction\n"

func TestNoTransactionDirective(t *testing.T) {
	for _, tt := range []struct {
		name, up, dialect string
		want              error
	}{
		{"valid", noTx + "CREATE INDEX CONCURRENTLY i ON t(a);", "pgx", nil},
		{"value", "-- xmigrator:no-transaction=on\nSELECT 1;", "pgx", x.ErrInvalidSource},
		{"repeated", noTx + noTx + "SELECT 1;", "pgx", x.ErrInvalidSource},
		{"hooks", noTx + "-- xmigrator:hooks=r1\nSELECT 1;", "pgx", x.ErrInvalidSource},
		{"noop", noTx + "-- xmigrator:noop\n", "pgx", x.ErrInvalidSource},
		{"empty", noTx, "pgx", x.ErrInvalidSource},
		{"foreign_keys", noTx + "-- xmigrator:sqlite-foreign-keys=off\nSELECT 1;", "sqlite", x.ErrInvalidSource},
		{"outside_header", "SELECT 1;\n" + noTx + "SELECT 2;", "pgx", x.ErrInvalidSource},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			files := fstest.MapFS{}
			contracttest.Pair(files, 1, tt.up, "SELECT 1;")
			s, _ := x.NewSource(files, ".", x.WithDialect(tt.dialect))
			migrations, e := s.Snapshot(t.Context())
			if !errors.Is(e, tt.want) {
				t.Fatalf("%v, want %v", e, tt.want)
			}
			if e == nil && (!migrations[0].Up.NoTransaction || migrations[0].Down.NoTransaction) {
				t.Fatalf("directive not parsed per file: %+v", migrations[0])
			}
		})
	}
	irreversible := fstest.MapFS{}
	contracttest.Pair(irreversible, 1, "SELECT 1;", noTx+"-- xmigrator:irreversible\n")
	s, _ := x.NewSource(irreversible, ".")
	if _, e := s.Snapshot(t.Context()); !errors.Is(e, x.ErrInvalidSource) {
		t.Fatal(e)
	}
}

func TestNoTransactionValidation(t *testing.T) {
	for _, tt := range []struct {
		name, sql, dialect string
		want               error
	}{
		{"create_concurrently", "CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS i ON t(a);", "pgx", nil},
		{"drop_concurrently", "DROP INDEX CONCURRENTLY IF EXISTS i;", "pgx", nil},
		{"reindex_concurrently", "REINDEX (VERBOSE) TABLE CONCURRENTLY t;", "pgx", nil},
		{"vacuum_pgx", "VACUUM (ANALYZE) t;", "pgx", nil},
		{"vacuum_sqlite", "VACUUM;", "sqlite", nil},
		{"set_local", "SET LOCAL lock_timeout='1s';CREATE INDEX CONCURRENTLY i ON t(a);", "pgx", x.ErrUnsafeSQL},
		{"set_constraints", "SET CONSTRAINTS ALL DEFERRED;", "pgx", x.ErrUnsafeSQL},
		{"set_session", "SET lock_timeout='1s';", "pgx", x.ErrUnsafeSQL},
		{"begin", "BEGIN;CREATE INDEX CONCURRENTLY i ON t(a);COMMIT;", "pgx", x.ErrUnsafeSQL},
		{"alter_system", "ALTER SYSTEM SET work_mem='1MB';", "pgx", x.ErrUnsafeSQL},
		{"pragma", "PRAGMA foreign_keys=OFF;", "sqlite", x.ErrUnsafeSQL},
		{"attach", "ATTACH 'a' AS b;", "sqlite", x.ErrUnsafeSQL},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if e := x.ValidateSQL(x.Script{SQL: tt.sql, NoTransaction: true}, tt.dialect); !errors.Is(e, tt.want) {
				t.Fatalf("%v, want %v", e, tt.want)
			}
		})
	}
	for _, s := range []x.Script{{Kind: x.DownNoop, NoTransaction: true}, {SQL: "SELECT 1;", HookRevision: "r1", NoTransaction: true}} {
		if e := x.ValidateSQL(s, "pgx"); !errors.Is(e, x.ErrUnsafeSQL) {
			t.Fatalf("%+v: %v", s, e)
		}
	}
	off := false
	if e := x.ValidateSQL(x.Script{SQL: "SELECT 1;", ForeignKeys: &off, NoTransaction: true}, "sqlite"); !errors.Is(e, x.ErrUnsafeSQL) {
		t.Fatal(e)
	}
	for _, sql := range []string{"CREATE INDEX CONCURRENTLY i ON t(a);", "VACUUM;"} {
		e := x.ValidateSQL(x.Script{SQL: sql}, "pgx")
		if !errors.Is(e, x.ErrUnsafeSQL) || !strings.Contains(e.Error(), "xmigrator:no-transaction") {
			t.Fatalf("transactional %q: %v", sql, e)
		}
	}
}

func noTxFiles() fstest.MapFS {
	files := fstest.MapFS{}
	contracttest.Pair(files, 1, "SELECT 1;", "SELECT 2;")
	contracttest.Pair(files, 2, noTx+"DROP INDEX CONCURRENTLY IF EXISTS i;\n-- between statements\nCREATE INDEX CONCURRENTLY i ON t(a) ;\n\nCREATE FUNCTION f() RETURNS int AS $$ SELECT 1; $$ LANGUAGE sql", noTx+"DROP INDEX CONCURRENTLY IF EXISTS i;")
	return files
}

func TestNoTransactionRun(t *testing.T) {
	d := fake(t)
	m := makeMigrator(t, d, noTxFiles())
	r, e := m.Up(t.Context(), 0)
	if e != nil || len(r.Actions) != 2 || r.Actions[0].NoTransaction || !r.Actions[1].NoTransaction || len(d.records) != 2 {
		t.Fatalf("up: %+v %v", r, e)
	}
	want := []string{"DROP INDEX CONCURRENTLY IF EXISTS i", "CREATE INDEX CONCURRENTLY i ON t(a)", "CREATE FUNCTION f() RETURNS int AS $$ SELECT 1; $$ LANGUAGE sql"}
	if !slices.Equal(d.noTx, want) {
		t.Fatalf("statements %q", d.noTx)
	}
	d.noTx = nil
	r, e = m.Down(t.Context(), 1)
	if e != nil || len(r.Actions) != 1 || r.Actions[0].Version != 2 || !r.Actions[0].NoTransaction || len(d.records) != 1 || !slices.Equal(d.noTx, want[:1]) {
		t.Fatalf("down: %+v %v %q", r, e, d.noTx)
	}
}

type (
	plainDriver  struct{ *fakeDriver }
	plainSession struct{ x.Session[*fakeDriver] }
)

func (d plainDriver) WithSession(ctx context.Context, fn func(x.Session[*fakeDriver]) error) error {
	return d.fakeDriver.WithSession(ctx, func(s x.Session[*fakeDriver]) error { return fn(plainSession{s}) })
}

func TestNoTransactionUnsupportedDriverFailsBeforeEffects(t *testing.T) {
	d := fake(t)
	s, _ := x.NewSource(noTxFiles(), ".")
	m, e := x.New[*fakeDriver](s, plainDriver{d})
	if e != nil {
		t.Fatal(e)
	}
	r, e := m.Up(t.Context(), 0)
	failure, ok := errors.AsType[*x.MigrationError](e)
	if !errors.Is(e, x.ErrUnsupported) || !ok || failure.Version != 2 || failure.Stage != "planning" || len(r.Actions) != 0 || len(d.records) != 0 {
		t.Fatalf("%+v %v", r, e)
	}
}

func TestNoTransactionFailures(t *testing.T) {
	for _, tt := range []struct {
		name       string
		setup      func(*fakeDriver, context.CancelFunc)
		stage      string
		statement  int
		executed   int
		incomplete bool
		cause      error
		recorded   bool
	}{
		{"exec", func(d *fakeDriver, _ context.CancelFunc) { d.fail = "notx" }, "sql", 1, 0, true, errBoundaryFailure, false},
		{"cancel_between_statements", func(d *fakeDriver, cancel context.CancelFunc) { d.onNoTx = cancel }, "sql", 2, 1, true, context.Canceled, false},
		{"cancel_before_first_statement", func(d *fakeDriver, cancel context.CancelFunc) {
			reads := 0
			d.afterRead = func() {
				if reads++; reads == 2 {
					cancel()
				}
			}
		}, "sql", 1, 0, false, context.Canceled, false},
		{"read_before_sql", func(d *fakeDriver, _ context.CancelFunc) {
			d.afterRead = func() { d.fail = "read" }
		}, "history_read", 0, 0, false, errBoundaryFailure, false},
		{"conflict_before_sql", func(d *fakeDriver, _ context.CancelFunc) {
			reads := 0
			d.afterRead = func() {
				if reads++; reads == 2 {
					d.records = append(d.records, x.Record{Version: 2, Name: "m2", ApplyOrder: 99, DownKind: x.DownSQL})
				}
			}
		}, "history_read", 0, 0, false, x.ErrHistoryConflict, false},
		{"begin", func(d *fakeDriver, _ context.CancelFunc) { d.onNoTx = func() { d.fail = "begin" } }, "begin", 0, 3, true, errBoundaryFailure, false},
		{"txread", func(d *fakeDriver, _ context.CancelFunc) { d.onNoTx = func() { d.fail = "txread" } }, "history_read", 0, 3, true, errBoundaryFailure, false},
		{"conflict_after_sql", func(d *fakeDriver, _ context.CancelFunc) {
			d.txEdit = func(d *fakeDriver) {
				d.records = append(d.records, x.Record{Version: 2, Name: "m2", ApplyOrder: 99, DownKind: x.DownSQL})
			}
		}, "history_read", 0, 3, true, x.ErrHistoryConflict, false},
		{"insert", func(d *fakeDriver, _ context.CancelFunc) { d.onNoTx = func() { d.fail = "insert" } }, "history_write", 0, 3, true, errBoundaryFailure, false},
		{"silent_rollback", func(d *fakeDriver, _ context.CancelFunc) {
			d.onNoTx = func() { d.fail = "commit"; d.silent = true }
		}, "commit", 0, 3, true, x.ErrHistoryConflict, false},
		{"unknown_commit", func(d *fakeDriver, _ context.CancelFunc) { d.onNoTx = func() { d.fail = "commit_wrapped" } }, "commit", 0, 3, true, x.ErrCommitOutcomeUnknown, false},
		{"cleanup_after_commit", func(d *fakeDriver, _ context.CancelFunc) { d.onNoTx = func() { d.fail = "txcleanup" } }, "commit", 0, 3, false, errBoundaryFailure, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			d := fake(t)
			files := fstest.MapFS{}
			contracttest.Pair(files, 2, noTx+"SELECT 1;SELECT 2;SELECT 3;", noTx+"SELECT 4;")
			m := makeMigrator(t, d, files)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			tt.setup(d, cancel)
			r, e := m.Up(ctx, 0)
			failure, ok := errors.AsType[*x.MigrationError](e)
			if !ok || failure.Version != 2 || failure.Stage != tt.stage || failure.Statement != tt.statement || !errors.Is(e, tt.cause) || errors.Is(e, x.ErrNoTxIncomplete) != tt.incomplete {
				t.Fatalf("%+v: %v", failure, e)
			}
			if len(d.noTx) != tt.executed || (len(r.Actions) == 1) != tt.recorded {
				t.Fatalf("executed %q, actions %+v", d.noTx, r.Actions)
			}
		})
	}
}

func TestMigrationErrorNamesStatement(t *testing.T) {
	e := &x.MigrationError{Version: 2, Name: "index", Direction: x.Up, Stage: "sql", Statement: 3, Err: errBoundaryFailure}
	if got := e.Error(); !strings.Contains(got, "sql statement 3: boundary failed") {
		t.Fatal(got)
	}
}

func TestCreateNoTransaction(t *testing.T) {
	dir := t.TempDir()
	r, e := x.Create(t.Context(), x.CreateOptions{Dir: dir, Name: "add_index", Version: 7, NoTransaction: true})
	if e != nil {
		t.Fatal(e)
	}
	for _, file := range []string{r.Up, r.Down} {
		b, e := os.ReadFile(file)
		if e != nil || string(b) != noTx+"-- TODO: implement migration\n" {
			t.Fatalf("template %q %v", b, e)
		}
	}
}
