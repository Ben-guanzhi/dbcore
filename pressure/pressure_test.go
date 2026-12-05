package pressure

import (
	"testing"
)

func TestCollectorDisabledIsNoop(t *testing.T) {
	c := NewCollector(false, nil)
	if c.Enabled() {
		t.Fatal("disabled collector must not be enabled")
	}
	c.Record(Event{EventID: "e", Category: CategoryBypass})
	if c.Count() != 0 {
		t.Errorf("disabled collector must record nothing, got %d", c.Count())
	}
}

func TestCollectorRecordsAndEvents(t *testing.T) {
	c := NewCollector(true, nil)
	if !c.Enabled() {
		t.Fatal("enabled collector must be enabled")
	}
	c.Record(Event{
		EventID: "e1", Category: CategoryBypass, Layer: "L1",
		Scenario: "API 被绕过", Cost: "增加维护成本", Status: StatusMeasured,
	})
	c.Record(Event{
		EventID: "e2", Category: CategoryInsufficientContract, Layer: "L0",
		Scenario: "场景契约不够用", Cost: "需补契约", Status: StatusPending,
	})
	if c.Count() != 2 {
		t.Fatalf("count = %d, want 2", c.Count())
	}
	events := c.Events()
	if len(events) != 2 {
		t.Fatalf("events = %d, want 2", len(events))
	}
	if events[0].FirstSeenAt == "" {
		t.Error("first_seen_at must be stamped on record")
	}
}

func TestCollectorNilSafe(t *testing.T) {
	var c *Collector
	if c.Enabled() {
		t.Error("nil collector must be safe default")
	}
	if len(c.Events()) != 0 {
		t.Error("nil collector events must be empty")
	}
	if c.Count() != 0 {
		t.Error("nil collector count must be 0")
	}
}

func TestCategoryLiterals(t *testing.T) {
	for _, cat := range []string{CategoryBypass, CategoryCoupling, CategoryInsufficientContract, CategoryScenarioGap} {
		if CategoryLiteral(cat) != cat {
			t.Errorf("category literal mismatch for %s", cat)
		}
	}
}
