# v5 #10 三形态延迟对比表（旗舰线嵌入式试点）

> 测量方法：`go test -bench . -benchmem -benchtime=100000x ./embedded`。
> 机器：Intel Core i7-8750H @ 2.20GHz，Windows，go1.27.4，amd64。
> 用例：`sqlrisk.Assess("DELETE FROM users WHERE id = 42")`。
> **数字仅代表本机单核单次能力调用的量级对比，非跨平台承诺值。**

| 形态 | 路径 | ns/op | B/op | allocs/op | 数据来源 |
|---|---|---|---|---|---|
| 树内 | 进程内直呼内核（零边界） | 1371 | 256 | 9 | `BenchmarkCapabilityInTree` 实测 |
| 嵌入库 | 经 `embedded.Dispatch` JSON 边界 | 9225 | 915 | 18 | `BenchmarkCapabilityEmbedded` 实测 |
| sidecar | v4 进程外 IPC | N/A（本机未起真实 bridge 进程；v4 #12 试点已有量级基线） | N/A | N/A | v4 #12 报告 |

## 读法

- 嵌入库相对树内的额外开销约为 **~6.7×**（9225 vs 1371 ns），来源是 JSON 编解码 +
  `embedded.Dispatch` 边界（多一次 alloc，B/op 915 vs 256）。
- 代价换来的是「宿主可直链、消灭一次 IPC」。相对 **sidecar（进程外 IPC）**，
  嵌入库省掉一次跨进程往返——sidecar 的量级通常远高于 9μs 级（进程调度 + 序列化），
  这是 v4 #12 试点的既有结论；本机未起真 bridge 故标 N/A，不以估算填表。

## 结论

- 纯能力调用（sqlrisk/format/masking）经嵌入 ABI 的绝对开销是 **微秒级**，
  对 GUI 逐键预检 / agent 握手这类场景**可接受**（人机交互阈值远高于微秒）。
- 收益：宿主与内核同进程，**消灭一次 IPC**——相对 sidecar 路径是净收益。
- 诚实边界：本表是**本机单点实测**，不冒充跨平台基准；跨平台矩阵（v5 §残留风险）
  待 CI 侧按需扩展。

## 复现

```bash
cd dbcore
go test -bench . -benchmem -benchtime=100000x ./embedded
```

改动任何内核能力前，本表应随 spec PR 重新测量（capability digest 变化时）。
