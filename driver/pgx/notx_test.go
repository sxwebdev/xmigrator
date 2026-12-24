package pgx

import (
	"errors"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	x "github.com/sxwebdev/xmigrator"
)

func TestExecNoTx(t *testing.T) {
	const index = "CREATE INDEX CONCURRENTLY i ON t(a)"
	noTx := x.Script{NoTransaction: true}
	for _, tt := range []struct {
		name      string
		script    x.Script
		statement string
		setup     func(*fakeConnection)
		want      error
		restored  bool
	}{
		{"ok", noTx, index, func(*fakeConnection) {}, nil, true},
		{"transactional_script", x.Script{}, index, func(*fakeConnection) {}, x.ErrUnsafeSQL, false},
		{"transaction_control", noTx, "COMMIT", func(*fakeConnection) {}, x.ErrUnsafeSQL, false},
		{"open_transaction", noTx, index, func(c *fakeConnection) { c.state = 'T' }, x.ErrUnsafeSQL, false},
		{"read_settings", noTx, index, func(c *fakeConnection) { c.queryFail = "current_setting('standard_conforming_strings')" }, errFault, false},
		{"apply_settings", noTx, index, func(c *fakeConnection) { c.execFail = "'on',false)" }, errFault, false},
		{"statement", noTx, index, func(c *fakeConnection) { c.execFail = index }, errFault, true},
		{"restore", noTx, index, func(c *fakeConnection) { c.execFail = "set_config('standard_conforming_strings',$1,false)" }, errFault, false},
		{"left_transaction_open", noTx, index, func(c *fakeConnection) { c.openOn = index }, x.ErrUnsafeSQL, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, c := connectionFor(t)
			c.state = 'I'
			tt.setup(c)
			e := d.WithSession(t.Context(), func(s x.Session[pgx.Tx]) error {
				return s.(x.NoTxSession).ExecNoTx(t.Context(), tt.script, tt.statement)
			})
			if !errors.Is(e, tt.want) {
				t.Fatalf("%v, want %v", e, tt.want)
			}
			if restored := slices.Equal(c.restored, []any{"off"}); restored != tt.restored {
				t.Fatalf("session settings restored=%v: %v", restored, c.restored)
			}
		})
	}
}
