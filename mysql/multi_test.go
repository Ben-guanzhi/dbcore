package mysql

// The double-executed write, pinned without a server.
//
// The bug was a routing mistake: a write went through RunMulti (QueryContext)
// and the driver then re-ran it through ExecContext to recover the affected
// count. A fake database/sql driver that counts both calls makes the contract
// executable: a write is Exec'd exactly once and never Query'd, while anything
// that may answer with a grid stays on Query and is not re-run either.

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

// countingDriverSeq names each test's driver registration uniquely.
var countingDriverSeq int64

type countingCounts struct{ queries, execs int }

func (d *countingDriver) Open(string) (driver.Conn, error) { return &countingConn{d: d}, nil }

type countingConn struct{ d *countingDriver }

func (c *countingConn) Prepare(string) (driver.Stmt, error) {
	return nil, errors.New("countingConn: prepared statements are not supported")
}
func (c *countingConn) Close() error              { return nil }
func (c *countingConn) Begin() (driver.Tx, error) { return nil, errors.New("countingConn: no tx") }

// QueryContext answers like a DML OK packet: a result set with no columns.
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

func newCountingDriver(t *testing.T) (*MySQLDriver, *countingDriver) {
	t.Helper()
	drv := &countingDriver{}
	// Registered per test: database/sql keeps the driver value, and the test
	// needs the one instance the connection actually counts into.
	name := fmt.Sprintf("dbcore_mysql_counting_%d", atomic.AddInt64(&countingDriverSeq, 1))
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
	res, err := d.ExecuteMulti(ctx, "INSERT INTO t (id) VALUES (1)")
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

// Anything that may answer with a grid stays on the query path, and a statement
// that answers with no grid is not re-run to recover a count it cannot have.
func TestExecuteMultiDoesNotRerunTheQueryPath(t *testing.T) {
	ctx := context.Background()
	for _, query := range []string{
		"SELECT id FROM t",
		"CALL proc()",                        // a procedure's sets
		"ANALYZE TABLE t",                    // maintenance that answers with a grid
		"INSERT INTO t VALUES (1); SELECT 1", // a batch
		"EXECUTE stmt",                       // not a classified write; must not run twice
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

// The single-result Execute keeps its own behaviour — the multi path is an
// addition, not a replacement.
func TestExecuteStillReportsAffected(t *testing.T) {
	ctx := context.Background()
	d, counts := newCountingDriver(t)
	res, err := d.Execute(ctx, "DELETE FROM t WHERE id = 1")
	if err != nil {
		t.Fatal(err)
	}
	if counts.counts.execs != 1 || counts.counts.queries != 0 {
		t.Errorf("Execute: %d Query, %d Exec; want 0 Query and 1 Exec", counts.counts.queries, counts.counts.execs)
	}
	if res.AffectedRows != 1 {
		t.Errorf("Execute: affected = %d, want 1", res.AffectedRows)
	}
}

var _ dbcore.MultiResultReader = (*MySQLDriver)(nil)
