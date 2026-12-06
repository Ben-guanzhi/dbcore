package mssql

// The SQL Server side of the double-executed write, pinned the same way as the
// MySQL one: a fake database/sql driver counts QueryContext and ExecContext
// calls, so the routing rule is executable without a server.

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"sync/atomic"
	"testing"

	"github.com/Ben-guanzhi/dbcore"
)

type countingDriver struct{ counts countingCounts }

type countingCounts struct{ queries, execs int }

var countingDriverSeq int64

func (d *countingDriver) Open(string) (driver.Conn, error) { return &countingConn{d: d}, nil }

type countingConn struct{ d *countingDriver }

func (c *countingConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("countingConn: prepared statements are not supported")
}
func (c *countingConn) Close() error              { return nil }
func (c *countingConn) Begin() (driver.Tx, error) { return nil, errors.New("countingConn: no tx") }

// QueryContext answers like a DML answer: a result set with no columns.
func (c *countingConn) QueryContext(context.Context, string, []driver.NamedValue) (driver.Rows, error) {
	c.d.counts.queries++
	return zeroColumnRows{}, nil
}

func (c *countingConn) ExecContext(context.Context, string, []driver.NamedValue) (driver.Result, error) {
	c.d.counts.execs++
	return driver.RowsAffected(1), nil
}

type zeroColumnRows struct{}

func (zeroColumnRows) Columns() []string         { return nil }
func (zeroColumnRows) Close() error              { return nil }
func (zeroColumnRows) Next([]driver.Value) error { return io.EOF }

func newCountingDriver(t *testing.T) (*MSSQLDriver, *countingDriver) {
	t.Helper()
	drv := &countingDriver{}
	name := fmt.Sprintf("dbcore_mssql_counting_%d", atomic.AddInt64(&countingDriverSeq, 1))
	sql.Register(name, drv)
	db, err := sql.Open(name, "")
	if err != nil {
		t.Fatalf("open counting driver: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return NewFromDB(db), drv
}

func TestExecuteMultiRunsAWriteOnce(t *testing.T) {
	ctx := context.Background()
	d, counts := newCountingDriver(t)
	res, err := d.ExecuteMulti(ctx, "DELETE FROM t WHERE id = 1")
	if err != nil {
		t.Fatal(err)
	}
	if counts.counts.execs != 1 || counts.counts.queries != 0 {
		t.Errorf("a write: %d Query, %d Exec; want 0 Query and exactly 1 Exec", counts.counts.queries, counts.counts.execs)
	}
	if len(res) != 1 || res[0].AffectedRows != 1 {
		t.Errorf("a write: %+v, want one set with AffectedRows 1", res)
	}
}

// A T-SQL batch, a procedure call and an OUTPUT clause all answer with grids,
// so none of them may take the Exec route.
func TestExecuteMultiKeepsGridAnsweringStatementsOnQuery(t *testing.T) {
	ctx := context.Background()
	for _, query := range []string{
		"SELECT id FROM t",
		"EXEC proc",
		"INSERT INTO t (id) OUTPUT inserted.id VALUES (1)",
		"UPDATE t SET v = 1; SELECT 1",
	} {
		d, counts := newCountingDriver(t)
		if _, err := d.ExecuteMulti(ctx, query); err != nil {
			t.Errorf("%s: %v", query, err)
			continue
		}
		if counts.counts.queries != 1 || counts.counts.execs != 0 {
			t.Errorf("%q: %d Query, %d Exec; want exactly 1 Query and no Exec", query, counts.counts.queries, counts.counts.execs)
		}
	}
}

var _ dbcore.MultiResultReader = (*MSSQLDriver)(nil)
