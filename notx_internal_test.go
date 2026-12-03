package xmigrator

import (
	"context"
	"errors"
	"testing"
)

type splitSession struct{}

func (splitSession) EnsureMetadata(context.Context) error                  { return nil }
func (splitSession) ReadExistingHistory(context.Context) ([]Record, error) { return nil, nil }
func (splitSession) ReadHistory(context.Context) ([]Record, error)         { return nil, nil }
func (splitSession) Drop(context.Context) error                            { return nil }
func (splitSession) ExecNoTx(context.Context, Script, string) error        { return nil }
func (splitSession) InTx(context.Context, Script, func(Transaction[int]) error) (TxOutcome, error) {
	return TxNotCommitted, nil
}

// Snapshot validation rejects unlexable SQL first; the step still refuses to guess statement boundaries.
func TestStepNoTxRejectsUnlexableScript(t *testing.T) {
	m := &Migrator[int]{logger: nopLogger{}}
	outcome, e := m.stepNoTx(t.Context(), splitSession{}, splitSession{}, Migration{Version: 1, Name: "m"}, Up, Script{SQL: "SELECT '", NoTransaction: true}, Record{})
	failure, ok := errors.AsType[*MigrationError](e)
	if outcome != TxNotCommitted || !ok || failure.Stage != "sql" || !errors.Is(e, ErrUnsafeSQL) || errors.Is(e, ErrNoTxIncomplete) {
		t.Fatalf("%v %v", outcome, e)
	}
}
