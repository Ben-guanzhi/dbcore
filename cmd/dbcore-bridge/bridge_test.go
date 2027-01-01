package main

// dbcore-bridge 的协议与造数验证（§360）：handle 直调 + 真实 SQLite
// 端到端——ListActions 清单、RunAction 现场拨号、内核 GenerateInserts
// 经 sidecar 真把行写进表。

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ben-guanzhi/dbcore/plugindriver"
	"github.com/Ben-guanzhi/dbcore/sqlite"
)

func TestBridgeListsActions(t *testing.T) {
	resp := handle(plugindriver.Request{Method: plugindriver.MethodConnListActions})
	if resp.Error != "" {
		t.Fatal(resp.Error)
	}
	var actions []struct{ ID string }
	if err := json.Unmarshal(resp.Result, &actions); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range actions {
		if a.ID == "datagen" {
			found = true
		}
	}
	if !found {
		t.Fatalf("datagen missing from %v", actions)
	}
}

func TestBridgeDataGenWritesRows(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bridge.db")
	drv, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := drv.Execute(ctx, "CREATE TABLE items (id INTEGER PRIMARY KEY, label TEXT)"); err != nil {
		t.Fatal(err)
	}
	drv.Close()

	args := map[string]any{
		"kind": "sqlite", "database": path, "table": "items",
		"rows": float64(5), "seed": float64(7),
	}
	resp := handle(plugindriver.Request{
		Method: plugindriver.MethodConnRunAction,
		Params: mustJSON(map[string]any{"action": "datagen", "args": args}),
	})
	if resp.Error != "" {
		t.Fatalf("datagen: %s", resp.Error)
	}

	// 验证行真的进了表（sidecar 拨的号已关，重新打开读）。
	drv2, err := sqlite.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer drv2.Close()
	res, err := drv2.Execute(ctx, "SELECT COUNT(*) FROM items")
	if err != nil {
		t.Fatal(err)
	}
	if n := res.Rows[0][0]; n.Kind != 1 || n.I != 5 { // Kind 1 = ValInt
		t.Fatalf("rows in table = %v, want 5", n)
	}
}

func TestBridgeBadKindErrors(t *testing.T) {
	resp := handle(plugindriver.Request{
		Method: plugindriver.MethodConnRunAction,
		Params: mustJSON(map[string]any{
			"action": "datagen",
			"args":   map[string]any{"kind": "oracle-nope", "table": "t"},
		}),
	})
	if resp.Error == "" || !strings.Contains(resp.Error, "拨号失败") {
		t.Fatalf("unknown kind must fail dialing, got %q", resp.Error)
	}
}

// TestFileSHA256 钉住 P7 自证哈希的宿主侧另一半：Rust 宿主用同一算法
// （sha256 文件内容）与 banner 的 binarySha256 比对，算法必须一致。
func TestFileSHA256(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "artifact.bin")
	if err := os.WriteFile(path, []byte("abc"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := fileSHA256(path)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256([]byte("abc"))
	if got != hex.EncodeToString(want[:]) {
		t.Fatalf("fileSHA256 = %s, want %s", got, hex.EncodeToString(want[:]))
	}
	if _, err := fileSHA256(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("missing file must error, not hash the empty string")
	}
}
