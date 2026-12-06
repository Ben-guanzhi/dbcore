package dbcore

import "testing"

func TestIsReadQuery(t *testing.T) {
	cases := []struct {
		query string
		want  bool
	}{
		// read-keyword prefixes
		{"SELECT 1", true},
		{"  select * from t", true},
		{"WITH cte AS (SELECT 1) SELECT * FROM cte", true},
		{"PRAGMA table_info(t)", true},
		{"SHOW DATABASES", true},
		{"EXPLAIN ANALYZE SELECT 1", true},
		{"VALUES ROW(1)", true},
		{"TABLE t", true},
		{"DESC t", true},
		{"describe t", true},
		{"(SELECT 1) UNION (SELECT 2)", true},
		// mutations
		{"INSERT INTO t VALUES (1)", false},
		{"UPDATE t SET a = 1", false},
		{"delete from t where id = 1", false},
		{"CREATE TABLE t (a int)", false},
		{"DROP TABLE t", false},
		{"", false},
		// RETURNING routes mutations to the query path
		{"INSERT INTO t (a) VALUES (1) RETURNING id", true},
		{"UPDATE t SET a = 1 RETURNING *", true},
		{"DELETE FROM t WHERE id = 1 RETURNING id", true},
		{"INSERT INTO t (a) VALUES (1) returning id", true},
		// 'returning' inside a literal / comment / identifier is not a clause
		{"UPDATE t SET note = 'returning'", false},
		{"UPDATE t SET note = 'x''returning y'", false},
		{"UPDATE t SET note = \"returning\"", false},
		{"UPDATE t SET note = `returning`", false},
		{"UPDATE t SET note = [returning]", false},
		{"-- returning\nUPDATE t SET a = 1", false},
		{"/* returning */ UPDATE t SET a = 1", false},
		{"UPDATE t SET a = 1 -- trailing returning comment", false},
		{"UPDATE returning_tbl SET a = 1", false},
		{"UPDATE t SET a = 1 WHERE b IN (SELECT c FROM returning_log)", false},
		// leading trivia (Oracle hints are the everyday case): a read must not
		// misroute to Exec because a comment hides the keyword
		{"/*+ FULL(t) */ SELECT * FROM t", true},
		{"-- a note\nSELECT 1", true},
		{"/* block */ WITH x AS (SELECT 1) SELECT * FROM x", true},
		{" /* c */ (SELECT 1)", true},
		{"/*+ index */ UPDATE t SET a = 1", false},
		{"-- only a comment", false},
		// a value ending in a backslash must not swallow the closing quote
		{"UPDATE t SET note = 'trailing\\'", false},
		// the backslash escapes the quote, so "returning" stays inside the
		// literal and the unterminated quote swallows the rest of the statement
		{"UPDATE t SET note = 'returning\\'", false},
	}
	for _, c := range cases {
		if got := IsReadQuery(c.query); got != c.want {
			t.Errorf("IsReadQuery(%q) = %v, want %v", c.query, got, c.want)
		}
	}
}

func TestHasReturningClause(t *testing.T) {
	cases := []struct {
		sql  string
		want bool
	}{
		{"INSERT INTO t VALUES (1) RETURNING id", true},
		{"UPDATE t SET note = 'returning'", false},
		{"UPDATE t SET note = 'x''RETURNING'", false},
		{"UPDATE t SET note = \"RETURNING\"", false},
		{"UPDATE t SET note = `RETURNING`", false},
		{"UPDATE t SET note = [RETURNING]", false},
		{"-- RETURNING\nDELETE FROM t", false},
		{"/* RETURNING */ DELETE FROM t", false},
		{"DELETE FROM t WHERE id = 1 -- returning", false},
		{"DELETE FROM t WHERE id = 1 /* returning */", false},
		{"UPDATE returning_log SET a = 1", false},
		{"UPDATE t SET a = 1 WHERE b = 'x' AND c = 'y' RETURNING a", true},
		{"", false},
		{"SELECT 'unterminated", false},
	}
	for _, c := range cases {
		if got := HasReturningClause(c.sql); got != c.want {
			t.Errorf("HasReturningClause(%q) = %v, want %v", c.sql, got, c.want)
		}
	}
}

// WriteOnly decides which statements a multi-capable driver may run through
// ExecContext. Misrouting a statement that answers with a grid loses the grid;
// misrouting a write into QueryContext is what made MySQL run every write twice.
func TestWriteOnly(t *testing.T) {
	cases := []struct {
		sql  string
		want bool
	}{
		{"INSERT INTO t VALUES (1)", true},
		{"UPDATE t SET a = 1", true},
		{"DELETE FROM t", true},
		{"CREATE TABLE t (id INT)", true},
		{"DROP TABLE t", true},
		{"ALTER TABLE t ADD c INT", true},
		{"TRUNCATE TABLE t", true},
		{"SET @x = 1", true},
		{"  -- lead\nUPDATE t SET a = 1", true},
		{"/*+ hint */ UPDATE t SET a = 1", true},
		{"UPDATE t SET a = 'x;y'", true},
		{"UPDATE t SET a = 1 -- trailing;comment", true},
		// Not writes: they answer with a grid.
		{"SELECT 1", false},
		{"WITH x AS (SELECT 1) SELECT * FROM x", false},
		{"SHOW TABLES", false},
		{"EXPLAIN SELECT 1", false},
		{"ANALYZE TABLE t", false},
		{"OPTIMIZE TABLE t", false},
		{"CALL proc()", false},
		{"HANDLER t OPEN", false},
		// A write that answers with a grid, or a batch that may.
		{"INSERT INTO t VALUES (1) RETURNING id", false},
		{"UPDATE t SET a = 1 RETURNING a", false},
		{"INSERT INTO t VALUES (1); SELECT 1", false},
		{"UPDATE t SET a = 1; INSERT INTO u VALUES (2)", false},
		{"", false},
		{"-- just a comment", false},
	}
	for _, c := range cases {
		if got := WriteOnly(c.sql); got != c.want {
			t.Errorf("WriteOnly(%q) = %v, want %v", c.sql, got, c.want)
		}
	}
}

// OUTPUT (SQL Server) makes a write answer with a grid, exactly like RETURNING.
func TestWriteOnlyExcludesOutputAndMerge(t *testing.T) {
	cases := []struct {
		sql  string
		want bool
	}{
		{"MERGE INTO t USING s ON t.id = s.id WHEN MATCHED THEN UPDATE SET v = 1", true},
		{"INSERT INTO t (id) OUTPUT inserted.id VALUES (1)", false},
		{"UPDATE t SET v = 1 OUTPUT inserted.v", false},
		{"DELETE FROM t OUTPUT deleted.id", false},
		{"UPDATE t SET output = 1", false},     // a column named output, conservatively routed
		{"UPDATE t SET v = 'OUTPUT'", true},    // a string literal, not a clause
		{"UPDATE t SET v = 1 -- OUTPUT", true}, // a comment, not a clause
		{"UPDATE t SET v = 1 /* OUTPUT */", true},
	}
	for _, c := range cases {
		if got := WriteOnly(c.sql); got != c.want {
			t.Errorf("WriteOnly(%q) = %v, want %v", c.sql, got, c.want)
		}
	}
}
