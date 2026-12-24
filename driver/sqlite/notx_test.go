package sqlite

import (
	"errors"
	"testing"

	x "github.com/sxwebdev/xmigrator"
)

func TestExecNoTx(t *testing.T) {
	noTx := x.Script{NoTransaction: true}
	for _, tt := range []struct {
		name      string
		script    x.Script
		statement string
		failExec  string
		want      error
	}{
		{"ok", noTx, "VACUUM", "", nil},
		{"transactional_script", x.Script{}, "VACUUM", "", x.ErrUnsafeSQL},
		{"transaction_control", noTx, "BEGIN", "", x.ErrUnsafeSQL},
		{"foreign_keys", noTx, "VACUUM", "PRAGMA foreign_keys=ON", errFault},
		{"statement", noTx, "VACUUM", "VACUUM", errFault},
	} {
		t.Run(tt.name, func(t *testing.T) {
			d, f := engine(t)
			e := d.WithSession(t.Context(), func(s x.Session[Tx]) error {
				f.failExec = tt.failExec
				return s.(x.NoTxSession).ExecNoTx(t.Context(), tt.script, tt.statement)
			})
			if !errors.Is(e, tt.want) {
				t.Fatalf("%v, want %v", e, tt.want)
			}
		})
	}
}
