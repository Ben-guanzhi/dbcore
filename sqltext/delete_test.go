package sqltext

import (
	"strings"
	"testing"
)

// TestDeleteRows pins the shared DELETE shape across dialects and the empty-
// WHERE refusal (the shape itself lives in dbcore.DeleteRows; these are the
// sqltext-side quoting and error contracts).
func TestDeleteRows(t *testing.T) {
	pg, ok := DialectFor("postgres")
	if !ok {
		t.Fatal("postgres dialect missing")
	}
	my, ok := DialectFor("mysql")
	if !ok {
		t.Fatal("mysql dialect missing")
	}

	got, err := DeleteRows(pg, "orders", `"id" = $1`)
	if err != nil {
		t.Fatalf("postgres: %v", err)
	}
	if want := `DELETE FROM "orders" WHERE "id" = $1`; got != want {
		t.Errorf("postgres = %q, want %q", got, want)
	}

	got, err = DeleteRows(my, "orders", "id = ?")
	if err != nil {
		t.Fatalf("mysql: %v", err)
	}
	if want := "DELETE FROM `orders` WHERE id = ?"; got != want {
		t.Errorf("mysql = %q, want %q", got, want)
	}

	// Empty / whitespace-only WHERE must be refused — a DELETE that lost its
	// predicate is never the caller's intent.
	for _, where := range []string{"", "   ", "\t\n"} {
		if got, err := DeleteRows(pg, "orders", where); err == nil {
			t.Errorf("where=%q: got %q, want error", where, got)
		} else if !strings.Contains(err.Error(), "WHERE") {
			t.Errorf("where=%q: error %q should name the missing WHERE", where, err)
		}
	}

	// Quoting errors surface instead of producing a half-built statement.
	if _, err := DeleteRows(nil, "orders", "id = 1"); err == nil {
		t.Error("nil dialect: want error")
	}
}
