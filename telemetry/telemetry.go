// Package telemetry 是 v6 #4 的能力使用 opt-in 遥测钩子。
//
// 张力（v6 §二 2）：v5 交付了形态决策表，但没有使用遥测回流——哪些形态
// 真被用、哪些场景选错，收敛评估（#7）缺实证。
//
// 隐私红线（与 v5 metering 同标准，Gate 20 独立守护）：
//   - 只计数：能力名 × 形态路径 × 调用次数；
//   - **无参数、无内容、无时间戳明细**、无 SQL 文本、无设备标识；
//   - 默认关闭（opt-in），关闭时零开销（nil sink 直接返回）。
//
// 这是 v6 唯一的内核生产代码改动（v6 #5 冻结承诺）。
package telemetry

import "sync/atomic"

// Form 是能力被调用的形态路径（对应嵌入决策表：树内/sidecar/嵌入库/wasm）。
type Form string

const (
	FormInTree   Form = "in-tree"
	FormSidecar  Form = "sidecar"
	FormEmbedded Form = "embedded"
	FormWasm     Form = "wasm"
)

// Event 是一次能力计数的聚合单元。
//
// 契约级约束（Gate 20）：字段集合恰为这三项；不得新增任何可承载内容/参数/
// 时间明细/设备标识的字段。conformance 用反射断言此形状。
type Event struct {
	Capability string `json:"capability"` // 能力名，例：sqlrisk
	Form       Form   `json:"form"`       // 形态路径
	Count      uint64 `json:"count"`      // 调用次数（仅计数）
}

// Sink 接收计数事件。实现由 L2（host-sdk telemetry）提供。
// nil Sink 表示功能关闭（默认）。
type Sink interface {
	Observe(capability string, form Form)
}

// Recorder 是内核侧的计数入口。零值即关闭状态（opt-in）。
//
// 并发安全：内部用原子计数；关闭时 Observe 是一个 nil 检查 + 返回。
type Recorder struct {
	sink Sink
}

// New 返回一个 Recorder。sink 为 nil 时功能关闭（零开销）。
func New(sink Sink) *Recorder { return &Recorder{sink: sink} }

// Enabled 报告是否开启了遥测。
func (r *Recorder) Enabled() bool { return r != nil && r.sink != nil }

// Observe 记录一次能力调用。关闭时直接返回（零开销）。
func (r *Recorder) Observe(capability string, form Form) {
	if r == nil || r.sink == nil {
		return
	}
	r.sink.Observe(capability, form)
}

// counter 是内置的内存计数 Sink（供测试与本地聚合）。
type counter struct {
	n atomic.Uint64
}

func (c *counter) Observe(string, Form) { c.n.Add(1) }

// total 读取计数（测试用）。
func (c *counter) total() uint64 { return c.n.Load() }

// NewCountingSink 返回一个内存计数 Sink 与其读取函数（测试/本地聚合用）。
func NewCountingSink() (Sink, func() uint64) {
	c := &counter{}
	return c, c.total
}
