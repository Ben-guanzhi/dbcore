package sqltext

import (
	"fmt"

	"github.com/Ben-guanzhi/dbcore"
)

// DeleteRows renders `DELETE FROM <table> WHERE <where>`, quoting the table
// with d. The WHERE fragment is pre-rendered by the caller — the same literal
// model as BuildSelect (values already quoted or bound by the caller's own
// dialect), so this builder never touches bind parameters.
//
// The statement shape itself is dbcore.DeleteRows, shared with the kernel's
// session deletes so host-side builders and kernel execution cannot drift
// apart; an empty WHERE is refused (an unbounded delete is a Truncate).
func DeleteRows(d *Dialect, table, where string) (string, error) {
	if d == nil {
		return "", fmt.Errorf("sqltext: DeleteRows: nil dialect")
	}
	quoted, err := d.QuoteIdent(table)
	if err != nil {
		return "", fmt.Errorf("sqltext: delete table: %w", err)
	}
	return dbcore.DeleteRows(quoted, where)
}
