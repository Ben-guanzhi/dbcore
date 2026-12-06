package dbcore_test

// Live regression for the double-executed write (freeze-exception 2026-12-06).
//
// MySQL (and SQL Server, which shares the code path) used to run every write
// twice: RunMulti executed it through QueryContext, got no column-bearing set
// back, and the driver re-ran it through ExecContext to obtain the affected
// count. Against a real server that is observable: a CREATE TABLE fails with
// "already exists", an INSERT with a primary key fails with "duplicate key",
// and without a key the row simply appears twice.
//
// Skipped unless DBCORE_LIVE_MYSQL / DBCORE_LIVE_MSSQL is set, like the other
// live tests in this package.

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Ben-guanzhi/dbcore"
)

func TestLiveWriteExecutesOnce(t *testing.T) {
	cases := []struct {
		env  string
		kind dbcore.DatabaseKind
	}{
		{"DBCORE_LIVE_MYSQL", dbcore.KindMySQL},
		{"DBCORE_LIVE_MSSQL", dbcore.KindMSSQL},
	}
	ctx := context.Background()
	for _, c := range cases {
		c := c
		t.Run(string(c.kind), func(t *testing.T) {
			spec := specFromURL(t, liveURL(t, c.env), c.kind)
			d, err := dbcore.Open(ctx, spec, dbcore.PoolConfig{MaxOpen: 2, MaxIdle: 1, MaxLifetime: time.Minute})
			if err != nil {
				t.Fatalf("Open(%s): %v", c.kind, err)
			}
			defer d.Close()
			m, ok := dbcore.AsMultiResult(d)
			if !ok {
				t.Skipf("%s driver is not multi-capable", c.kind)
			}
			// A name no other run leaves behind, so the CREATE is a real create.
			table := fmt.Sprintf("dbcore_once_%d", time.Now().UnixNano()%1e9)
			if _, err := m.ExecuteMulti(ctx, fmt.Sprintf("CREATE TABLE %s (id INT PRIMARY KEY, v VARCHAR(20))", table)); err != nil {
				t.Fatalf("create %s: %v", table, err)
			}
			defer func() { _, _ = m.ExecuteMulti(ctx, "DROP TABLE "+table) }()

			res, err := m.ExecuteMulti(ctx, fmt.Sprintf("INSERT INTO %s (id, v) VALUES (1, 'a')", table))
			if err != nil {
				// The defect's signature: the row already exists because the
				// statement ran once already.
				t.Fatalf("insert ran more than once: %v", err)
			}
			if len(res) != 1 || res[0].AffectedRows != 1 {
				t.Errorf("affected = %+v, want one set with 1 row", res)
			}

			sets, err := m.ExecuteMulti(ctx, fmt.Sprintf("SELECT id, v FROM %s ORDER BY id", table))
			if err != nil {
				t.Fatalf("select: %v", err)
			}
			if len(sets) != 1 || len(sets[0].Rows) != 1 {
				t.Errorf("rows = %+v, want exactly one", sets)
			}
		})
	}
}
