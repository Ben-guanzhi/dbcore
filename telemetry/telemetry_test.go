package telemetry

import (
	"reflect"
	"sync"
	"testing"
)

// TestRecorderDisabledIsNoop：默认关闭时（nil sink）零上报。
func TestRecorderDisabledIsNoop(t *testing.T) {
	var r *Recorder
	r.Observe("sqlrisk", FormInTree) // nil receiver 不 panic
	if r.Enabled() {
		t.Fatal("nil recorder must be disabled")
	}
	r2 := New(nil)
	if r2.Enabled() {
		t.Fatal("nil sink must be disabled")
	}
	r2.Observe("sqlrisk", FormInTree) // 零开销路径
}

// TestRecorderCounts：开启后按 (能力, 形态) 计数。
func TestRecorderCounts(t *testing.T) {
	sink, total := NewCountingSink()
	r := New(sink)
	if !r.Enabled() {
		t.Fatal("must be enabled")
	}
	for i := 0; i < 5; i++ {
		r.Observe("sqlrisk", FormEmbedded)
	}
	r.Observe("sqlformat", FormInTree)
	if got := total(); got != 6 {
		t.Fatalf("total = %d, want 6", got)
	}
}

// TestRecorderConcurrent：并发计数不丢。
func TestRecorderConcurrent(t *testing.T) {
	sink, total := NewCountingSink()
	r := New(sink)
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); r.Observe("masking", FormSidecar) }()
	}
	wg.Wait()
	if got := total(); got != 50 {
		t.Fatalf("total = %d, want 50", got)
	}
}

// TestEventShapeHasNoContentFields —— v6 Gate 20 隐私红线。
// 事件字段恰为 {Capability, Form, Count}；不得出现任何内容/参数/时间/设备字段。
func TestEventShapeHasNoContentFields(t *testing.T) {
	typ := reflect.TypeOf(Event{})
	want := map[string]bool{"Capability": true, "Form": true, "Count": true}
	if typ.NumField() != len(want) {
		t.Fatalf("Event has %d fields, want exactly %d (capability/form/count)", typ.NumField(), len(want))
	}
	for i := 0; i < typ.NumField(); i++ {
		name := typ.Field(i).Name
		if !want[name] {
			t.Errorf("unexpected field %q in Event (privacy red line)", name)
		}
	}
	// 显式禁止常见泄漏字段名（防未来误加）。
	forbidden := []string{"SQL", "Query", "Params", "Text", "Timestamp", "Time", "Device", "User", "Session", "DSN", "Content"}
	have := map[string]bool{}
	for i := 0; i < typ.NumField(); i++ {
		have[typ.Field(i).Name] = true
	}
	for _, f := range forbidden {
		if have[f] {
			t.Errorf("forbidden field %q present", f)
		}
	}
}

// TestFormValues：形态枚举覆盖决策表四形态。
func TestFormValues(t *testing.T) {
	got := map[Form]bool{FormInTree: true, FormSidecar: true, FormEmbedded: true, FormWasm: true}
	if len(got) != 4 {
		t.Fatal("expected 4 forms")
	}
}
