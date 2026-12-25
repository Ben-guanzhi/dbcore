package plugindriver_test

// Regression tests for issue #4 (defect 3): the connection-oriented host used
// to stub ListIndexes/ListForeignKeys as ErrNotSupported, so a plugin
// connection reported no structure metadata even when the plugin serves it.
// The kernel now carries the viva.indexes / viva.foreignkeys channels, and the
// tests read back the plugin's own answer — including the {connId, schema,
// name} params, echoed into the payload, so a broken translation cannot pass.

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/dbcore/plugindriver"
)

// TestConnListIndexesOverChannel proves the channel end to end: the plugin
// receives {connId, schema, name} and its answer reaches the caller intact.
func TestConnListIndexesOverChannel(t *testing.T) {
	binary := buildFakePlugin(t)
	t.Setenv("FAKE_NO_META", "")

	ctx := context.Background()
	host, err := plugindriver.StartConn(ctx, binary, nil)
	if err != nil {
		t.Fatalf("start conn: %v", err)
	}
	defer host.Close()

	id, _, err := host.Open(ctx, plugindriver.ConnectParams{Name: "meta"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	conn := host.Bind(id, "meta")

	indexes, err := conn.ListIndexes(ctx, "public", "zz_idx")
	if err != nil {
		t.Fatalf("ListIndexes: %v", err)
	}
	if len(indexes) != 1 {
		t.Fatalf("len(indexes) = %d, want 1", len(indexes))
	}
	// The plugin echoes schema.name and connId into the payload: these three
	// assertions prove the params travelled, not merely that a reply arrived.
	if indexes[0].Name != "public.zz_idx" {
		t.Errorf("Name = %q, want %q (schema/name params dropped)", indexes[0].Name, "public.zz_idx")
	}
	if indexes[0].Method != id {
		t.Errorf("Method = %q, want the conn id %q (connId param dropped)", indexes[0].Method, id)
	}
	if !indexes[0].Unique || indexes[0].Kind != dbcore.IndexKindUnique {
		t.Errorf("Kind/Unique = %q/%v, want unique/true", indexes[0].Kind, indexes[0].Unique)
	}
	if len(indexes[0].Columns) != 2 || indexes[0].Columns[0] != "a" || indexes[0].Columns[1] != "b" {
		t.Errorf("Columns = %v, want [a b]", indexes[0].Columns)
	}

	fks, err := conn.ListForeignKeys(ctx, "public", "zz_idx")
	if err != nil {
		t.Fatalf("ListForeignKeys: %v", err)
	}
	if len(fks) != 1 {
		t.Fatalf("len(fks) = %d, want 1", len(fks))
	}
	if fks[0].Name != "fk_zz_idx" {
		t.Errorf("Name = %q, want %q", fks[0].Name, "fk_zz_idx")
	}
	if fks[0].RefSchema != "public" || fks[0].RefTable != "t2" {
		t.Errorf("ref = %s.%s, want public.t2 (schema param dropped)", fks[0].RefSchema, fks[0].RefTable)
	}
	if fks[0].OnDelete != dbcore.FKActionCascade {
		t.Errorf("OnDelete = %q, want %q", fks[0].OnDelete, dbcore.FKActionCascade)
	}
	if len(fks[0].RefColumns) != 1 || fks[0].RefColumns[0] != "id" {
		t.Errorf("RefColumns = %v, want [id]", fks[0].RefColumns)
	}
}

// TestConnMetadataUnknownMethodIsNotSupported pins the refusal contract from
// issue #4: a plugin without the channels answers unknown-method, and the host
// reports ErrNotSupported — the plugin's own words preserved in the message —
// so the caller can degrade instead of hanging or inventing an empty list.
func TestConnMetadataUnknownMethodIsNotSupported(t *testing.T) {
	binary := buildFakePlugin(t)
	t.Setenv("FAKE_NO_META", "1")

	ctx := context.Background()
	host, err := plugindriver.StartConn(ctx, binary, nil)
	if err != nil {
		t.Fatalf("start conn: %v", err)
	}
	defer host.Close()

	id, _, err := host.Open(ctx, plugindriver.ConnectParams{Name: "legacy"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	conn := host.Bind(id, "legacy")

	if _, err := conn.ListIndexes(ctx, "public", "t"); !errors.Is(err, dbcore.ErrNotSupported) {
		t.Fatalf("ListIndexes err = %v, want ErrNotSupported", err)
	} else if !strings.Contains(err.Error(), "unknown method") {
		t.Errorf("ListIndexes err = %v, want the plugin's unknown-method text preserved", err)
	}
	if _, err := conn.ListForeignKeys(ctx, "public", "t"); !errors.Is(err, dbcore.ErrNotSupported) {
		t.Fatalf("ListForeignKeys err = %v, want ErrNotSupported", err)
	}
}
