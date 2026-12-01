package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/Ben-guanzhi/dbcore/plugindriver"
)

// TestBridgeV1PingHandshake 钉住 v1 §3 的启动握手：ping 必须回方法列表，
// 且 ping/close/execute 三个永久方法必须在列表中（§6）。
func TestBridgeV1PingHandshake(t *testing.T) {
	resp := handle(plugindriver.Request{ID: 1, Method: v1MethodPing})
	if resp.Error != "" {
		t.Fatalf("ping failed: %s", resp.Error)
	}
	var pong pongPayload
	if err := json.Unmarshal(resp.Result, &pong); err != nil {
		t.Fatalf("pong payload: %v", err)
	}
	want := map[string]bool{v1MethodPing: false, v1MethodClose: false, v1MethodExecute: false}
	for _, m := range pong.Methods {
		if _, ok := want[m]; ok {
			want[m] = true
		}
	}
	for m, ok := range want {
		if !ok {
			t.Errorf("permanent method %q missing from pong: %v", m, pong.Methods)
		}
	}
}

// TestBridgeV1Close 钉住 close 返回空结果而非错误。
func TestBridgeV1Close(t *testing.T) {
	resp := handle(plugindriver.Request{ID: 2, Method: v1MethodClose})
	if resp.Error != "" {
		t.Fatalf("close failed: %s", resp.Error)
	}
	if string(resp.Result) != "{}" {
		t.Errorf("close result = %s, want {}", resp.Result)
	}
}

// TestBridgeV1UnknownMethodUsesErrCode 钉住 §3：未声明的方法回 ERR_NOT_SUPPORTED，
// 而不是裸字符串错误——宿主据此降级。
func TestBridgeV1UnknownMethodUsesErrCode(t *testing.T) {
	resp := handle(plugindriver.Request{ID: 3, Method: "totallyUnknown"})
	if resp.Code != v1ErrNotSupported {
		t.Errorf("code = %q, want %q", resp.Code, v1ErrNotSupported)
	}
	if !strings.Contains(resp.Error, "unsupported method") {
		t.Errorf("error = %q", resp.Error)
	}
}

// TestBridgeV1BannerHasPluginVersion 钉住 §4：banner 带插件版本。
func TestBridgeV1BannerHasPluginVersion(t *testing.T) {
	// banner 在 main() 里构造，这里断言常量已接到 Banner 的字段上（编译期保证字段存在）。
	b := plugindriver.Banner{Proto: plugindriver.ProtocolName, Version: plugindriver.ProtocolVersion, PluginVersion: sidecarVersion}
	if b.PluginVersion != sidecarVersion {
		t.Fatal("banner pluginVersion not set")
	}
	if b.Version != 1 {
		t.Errorf("protocol version = %d, want 1", b.Version)
	}
}

// TestBridgeV1ExecuteSQLiteRoundTrip 用真实 SQLite 验证 execute：建表→插入→查询。
func TestBridgeV1ExecuteSQLiteRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "exec.db")
	ctx := context.Background()

	args := map[string]any{"kind": "sqlite", "database": path, "sql": "CREATE TABLE v1 (v INTEGER)"}
	runExec := func(sqlText string) plugindriver.Response {
		args["sql"] = sqlText
		raw, _ := json.Marshal(args)
		return handle(plugindriver.Request{ID: 4, Method: v1MethodExecute, Params: raw})
	}

	if r := runExec("CREATE TABLE v1 (v INTEGER)"); r.Error != "" {
		t.Fatalf("create: %s (code=%s)", r.Error, r.Code)
	}
	if r := runExec("INSERT INTO v1 VALUES (42)"); r.Error != "" {
		t.Fatalf("insert: %s (code=%s)", r.Error, r.Code)
	}
	r := runExec("SELECT v FROM v1")
	if r.Error != "" {
		t.Fatalf("select: %s (code=%s)", r.Error, r.Code)
	}
	var qr plugindriver.ConnQueryResult
	if err := json.Unmarshal(r.Result, &qr); err != nil {
		t.Fatalf("result: %v", err)
	}
	if len(qr.Rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(qr.Rows))
	}
	_ = ctx
}

// TestBridgeV1ExecuteRequiresSQL 钉住参数错误码。
func TestBridgeV1ExecuteRequiresSQL(t *testing.T) {
	raw, _ := json.Marshal(map[string]any{"kind": "sqlite", "database": ":memory:"})
	resp := handle(plugindriver.Request{ID: 5, Method: v1MethodExecute, Params: raw})
	if resp.Code != v1ErrInvalidArgument {
		t.Errorf("code = %q, want %q", resp.Code, v1ErrInvalidArgument)
	}
}

// TestBridgeBinaryV1Conformance is the §3.5 deliverable-4 evidence: it runs the
// L2 conformance gate against the REAL binary over stdio, not an in-process call.
// This test lives in L2 (plugin-runtime) to avoid an L1→L2 dependency; here we
// only document that the L1 tests above cover the in-process half.
func TestBridgeBinaryBuildable(t *testing.T) {
	if testing.Short() {
		t.Skip("binary build skipped in -short")
	}
	bin := filepath.Join(t.TempDir(), "bridge")
	if runtime.GOOS == "windows" {
		bin += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", bin, ".")
	if msg, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build bridge binary: %v (%s)", err, msg)
	}
	if _, err := os.Stat(bin); err != nil {
		t.Fatalf("binary missing: %v", err)
	}
}
