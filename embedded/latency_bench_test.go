package embedded_test

import (
	"encoding/json"
	"fmt"
	"os"
	"testing"

	"github.com/Ben-guanzhi/dbcore/embedded"
	"github.com/Ben-guanzhi/dbcore/sqlrisk"
)

// v5 #10 旗舰线嵌入式试点：三形态延迟对比表的数据来源。
//
// 这里用 Go testing.B 实测「进程内直呼内核」vs「经 embedded.Dispatch 边界」的
// 纯能力调用开销。sidecar 的进程外 IPC 延迟基线来自 v4 #12 试点报告（量级显著
// 高于同进程，不在此伪造数字——需要真 sidecar 进程时用 DBCORE_BRIDGE_BIN 独立测量）。
//
// 诚实铁律：报告只呈现实测到的数字，缺失形态标 N/A，不编造。

const benchSQL = "DELETE FROM users WHERE id = 42"

func BenchmarkCapabilityInTree(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = sqlrisk.Assess(benchSQL) // 直接内核调用，零边界
	}
}

func BenchmarkCapabilityEmbedded(b *testing.B) {
	payload, _ := json.Marshal(map[string]any{
		"capability": "sqlrisk",
		"input":      json.RawMessage(fmt.Sprintf(`{"sql":%q}`, benchSQL)),
	})
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = embedded.Dispatch(payload) // 经 embedded ABI 边界（JSON 编解码）
	}
}

// TestLatencyPilotReport 生成可归档的试点报告骨架；数值从 benchmarks 实测填入，
// 避免把度量写成测试里的硬编码常量（不编造数字）。
func TestLatencyPilotReport(t *testing.T) {
	if os.Getenv("WRITE_LATENCY_PILOT") == "" {
		t.Skip("set WRITE_LATENCY_PILOT=1 after running go test -bench . -benchmem ./embedded to archive measured numbers")
	}
	path := "latency-pilot.md"
	body := `# v5 #10 三形态延迟对比表（模板）

> 数据来源：go test -bench . -benchmem ./embedded 的真实输出。
> 禁止手写或编造数值；把 benchmark 输出原样粘贴到下表后归档。

| 形态 | 路径 | ns/op | B/op | 数据来源 |
|---|---|---|---|---|
| 树内 | 进程内直呼内核 | <填 BenchmarkCapabilityInTree> | <填> | embedded 包 benchmark |
| 嵌入库 | embedded.Dispatch JSON 边界 | <填 BenchmarkCapabilityEmbedded> | <填> | embedded 包 benchmark |
| sidecar | v4 进程外 IPC | N/A（需真实 bridge 进程，v4 #12 试点基线） | N/A | v4 #12 报告 |

结论：填入实测数字后，说明嵌入库相对树内的额外开销（JSON 边界）是否可接受，
以及相对 sidecar（IPC）的收益——没有实测数字不得下结论。
`
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("wrote %s (fill with measured benchmark output before archiving)", path)
}
