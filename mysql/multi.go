package mysql

import (
	"context"

	"github.com/Ben-guanzhi/dbcore"
)

// ExecuteMulti answers every result set the statement emits: a batch of
// SELECTs, or a stored procedure's sets. The single-result Execute is unchanged
// and is what a caller that wants one grid keeps using.
//
// A statement that cannot answer with a grid goes through ExecContext instead,
// which is the one execution that also reports its affected count. Routing it
// through RunMulti first would run it once and throw the count away — and the
// fallback that re-ran it to recover the count executed every write twice
// (freeze-exception 2026-12-06; dbcore.WriteOnly).
func (d *MySQLDriver) ExecuteMulti(ctx context.Context, query string, args ...dbcore.Value) ([]*dbcore.QueryResult, error) {
	if dbcore.WriteOnly(query) {
		affected, lastID, err := dbcore.RunExec(ctx, d.db, query, args)
		if err != nil {
			return nil, err
		}
		return []*dbcore.QueryResult{{AffectedRows: affected, LastInsertID: lastID}}, nil
	}
	sets, err := dbcore.RunMulti(ctx, d.db, query, args, 0)
	if err != nil {
		return sets, err
	}
	if len(sets) == 0 {
		// Executed once, answered with no grid: the affected count is not
		// observable through QueryContext. Report the execution without
		// running the statement a second time.
		return []*dbcore.QueryResult{{}}, nil
	}
	return sets, nil
}
