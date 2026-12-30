package dbcore

import (
	"fmt"
	"strings"
)

// DeleteRows assembles the canonical DELETE statement shape:
//
//	DELETE FROM <quoted table> WHERE <predicate>
//
// It is the single point where that shape is written: the kernel's session
// deletes (sessioncore.buildDelete) and host-side builders (sqltext.DeleteRows)
// both come through here, so the two cannot drift. The module's import graph
// forces this home — sqltext imports dbcore, so the kernel cannot import
// sqltext back; sqltext adapts its Dialect to the quoted table and delegates.
//
// An empty predicate is refused: an unbounded delete must be an explicit
// Truncate, never a DELETE that lost its WHERE clause.
//
// freeze-exception (v6 kernel freeze): P14 dialect收口 requires one shared
// DELETE shape reachable from both sides of the sqltext import cycle. Pure
// string assembly with an error return: no driver surface, no signature
// change, byte-identical output for every caller whose predicate is non-empty
// (both kernel call sites guard len(pk) > 0 upstream).
func DeleteRows(quotedTable, where string) (string, error) {
	if strings.TrimSpace(where) == "" {
		return "", fmt.Errorf("dbcore: refusing DELETE without a WHERE predicate on %s", quotedTable)
	}
	return "DELETE FROM " + quotedTable + " WHERE " + where, nil
}
