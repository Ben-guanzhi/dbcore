// v8 #2：压力证据管道——公共面演进压力事件的采集器（只观测不改代码）。
//
// 诚实边界（v8 风险 3）：探针只看得见「被绕过的」看不见「没被使用的」——
// 采集器只记录压力事件，双轴（绕过热点 + 零调用面）由调用方在季度报告中并排呈现。
// 本采集器是 opt-in：默认不采集，不插入生产路径零开销。
package pressure

import (
	"fmt"
	"sync"
	"time"
)

// Event 是单条压力证据事件（镜像 schema/evolution-pressure.json 形状）。
type Event struct {
	EventID         string    `json:"event_id"`
	OccurredAt      string    `json:"occurred_at"`
	Layer           string    `json:"layer"`
	Capability      string    `json:"capability"`
	Category        string    `json:"category"`
	Scenario        string    `json:"scenario"`
	Cost            string    `json:"cost"`
	EvidenceRef     string    `json:"evidence_ref"`
	Status          string    `json:"status"`
	FirstSeenAt     string    `json:"first_seen_at"`
}

// sink 是可选的外部存储（本地文件/上报），nil = 仅内存（默认关闭采集）。
type sink interface {
	Append(e Event)
}

// Collector 是可选的压力证据采集器。Enabled=false 时零开销（不采集）。
type Collector struct {
	enabled bool
	mu      sync.Mutex
	events  []Event
	// sink 为可选的外部存储（本地文件），nil = 仅内存（默认关闭采集）。
	sink sink
}

// NewCollector 返回采集器。enabled=true 开启采集（仍需 sink 落盘/上报）。
func NewCollector(enabled bool, sink sink) *Collector {
	return &Collector{enabled: enabled, sink: sink}
}

// Enabled 报告是否开启采集。
func (c *Collector) Enabled() bool { return c != nil && c.enabled }

// Record 记录一条压力事件（opt-in）。不开启时直接返回（零开销）。
func (c *Collector) Record(e Event) {
	if !c.enabled {
		return
	}
	e.FirstSeenAt = nowRFC3339()
	c.mu.Lock()
	c.events = append(c.events, e)
	c.mu.Unlock()
	if c.sink != nil {
		c.sink.Append(e)
	}
}

// Events 返回当前全部事件（拷贝，便于展示/报告）。
func (c *Collector) Events() []Event {
	if c == nil || !c.enabled {
		return []Event{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]Event, len(c.events))
	copy(out, c.events)
	return out
}

// Count 返回已记录事件数。
func (c *Collector) Count() int {
	if c == nil || !c.enabled {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.events)
}

// Category 枚举（镜像 schema）。
const (
	CategoryBypass                   = "bypass"
	CategoryCoupling                 = "coupling"
	CategoryInsufficientContract     = "insufficient-contract"
	CategoryScenarioGap              = "scenario-gap"
	StatusPending                    = "pending"
	StatusMeasured                   = "measured"
	StatusRecorded                   = "recorded"
)

// CategoryLiteral 返回与 schema 枚举值一致的稳定串。
func CategoryLiteral(cat string) string { return cat }

// 与 schema 枚举一致的内联枚举值（供 Record 使用）。
var EventCategory = []string{CategoryBypass, CategoryCoupling, CategoryInsufficientContract, CategoryScenarioGap}

func nowRFC3339() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// String 是报告用的可读摘要。
func (c *Collector) Summary() string {
	out := make([]string, 0, len(c.Events()))
	for _, e := range c.Events() {
		out = append(out, fmt.Sprintf("%s/%s/%s: %s", e.EventID, e.Category, e.Layer, e.Scenario))
	}
	return "events=" + fmt.Sprint(len(out))
}
