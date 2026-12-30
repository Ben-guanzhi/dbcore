package plugindriver_test

// Regression tests for issue #6 (defect 5): ConnBrowseParams carried no page
// or offset, so Conn.BrowseRows dropped req.Page and every browse loop read
// page 1 forever — no error, just repeated rows. The fake plugin echoes the
// {page, offset, limit} it received back as row values, so each assertion
// reads the wire from the plugin's side: a broken translation cannot pass.

import (
	"context"
	"testing"

	"github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/dbcore/plugindriver"
)

// browseEcho opens one connection and runs BrowseRows, returning the
// {page, offset, limit} triplet the plugin reported receiving.
func browseEcho(t *testing.T, req *dbcore.TableRowsRequest) (page, offset, limit int) {
	t.Helper()
	binary := buildFakePlugin(t)
	ctx := context.Background()
	host, err := plugindriver.StartConn(ctx, binary, nil)
	if err != nil {
		t.Fatalf("start conn: %v", err)
	}
	defer host.Close()

	id, _, err := host.Open(ctx, plugindriver.ConnectParams{Name: "b"})
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	res, err := host.Bind(id, "b").BrowseRows(ctx, "public", "zz", req)
	if err != nil {
		t.Fatalf("BrowseRows: %v", err)
	}
	if len(res.Rows) != 1 || len(res.Rows[0]) != 3 {
		t.Fatalf("echo shape = %v, want one row of three ints", res.Rows)
	}
	return int(res.Rows[0][0].I), int(res.Rows[0][1].I), int(res.Rows[0][2].I)
}

// TestBrowseRowsSendsPageAndOffset: a plain offset-paged request must carry
// its page and the computed skip count.
func TestBrowseRowsSendsPageAndOffset(t *testing.T) {
	page, offset, limit := browseEcho(t, &dbcore.TableRowsRequest{Page: 3, PageSize: 5})
	if page != 3 {
		t.Errorf("page = %d, want 3 (req.Page dropped)", page)
	}
	if offset != 10 {
		t.Errorf("offset = %d, want 10 ((3-1)*5)", offset)
	}
	if limit != 5 {
		t.Errorf("limit = %d, want 5", limit)
	}
}

// TestBrowseRowsFirstPageNeedsNoOffset: page 1 renders no skip.
func TestBrowseRowsFirstPageNeedsNoOffset(t *testing.T) {
	page, offset, limit := browseEcho(t, &dbcore.TableRowsRequest{Page: 1, PageSize: 5})
	if page != 1 || offset != 0 || limit != 5 {
		t.Errorf("got page=%d offset=%d limit=%d, want 1/0/5", page, offset, limit)
	}
}

// TestBrowseRowsKeysetSuppressesOffset pins the AppendSortLimit rule: a
// keyset request (one cursor, one sort key) skips by cursor, so sending an
// offset as well would make the plugin skip twice.
func TestBrowseRowsKeysetSuppressesOffset(t *testing.T) {
	req := &dbcore.TableRowsRequest{
		Page:     2,
		PageSize: 5,
		Sort:     []dbcore.SortKey{{Column: "id"}},
		After:    []dbcore.Value{{Kind: dbcore.ValInt, I: 42}},
	}
	page, offset, limit := browseEcho(t, req)
	if page != 2 {
		t.Errorf("page = %d, want 2", page)
	}
	if offset != 0 {
		t.Errorf("offset = %d, want 0 for a keyset request (double skip)", offset)
	}
	if limit != 5 {
		t.Errorf("limit = %d, want 5", limit)
	}
}
