package spec

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func openTempHistory(t *testing.T) (*HistoryRecorder, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), HistoryDefaultFile)
	h, err := OpenHistory(path)
	if err != nil {
		t.Fatalf("OpenHistory: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h, path
}

func readLines(t *testing.T, path string) []string {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	text := strings.TrimSuffix(string(raw), "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}

func TestHistoryAppendRoundTrip(t *testing.T) {
	h, path := openTempHistory(t)

	entries := []HistoryEntry{
		{Timestamp: "2026-12-29T08:00:00Z", Origin: "user", Purpose: "interactive", SQL: "SELECT 1", Outcome: "success", DurationMs: 3},
		{Timestamp: "2026-12-29T08:01:00Z", Origin: "app", Purpose: "metadata", SQL: "SELECT 2", SessionID: "s-1"},
	}
	for i, e := range entries {
		if err := h.Append(e); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}

	lines := readLines(t, path)
	if len(lines) != 2 {
		t.Fatalf("lines = %d, want 2", len(lines))
	}
	for i, line := range lines {
		var m map[string]any
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			t.Fatalf("line %d not JSON: %v", i, err)
		}
		// 必填键与 L0 history schema 一致（required_fields 逐个在场）。
		for _, key := range []string{"schemaVersion", "timestamp", "origin", "purpose", "sql"} {
			if _, ok := m[key]; !ok {
				t.Errorf("line %d missing required key %q: %s", i, key, line)
			}
		}
		if got := m["schemaVersion"].(float64); got != HistorySchemaVersion {
			t.Errorf("line %d schemaVersion = %v, want %d", i, got, HistorySchemaVersion)
		}
	}
	var first map[string]any
	if err := json.Unmarshal([]byte(lines[0]), &first); err != nil {
		t.Fatal(err)
	}
	if first["origin"] != "user" || first["purpose"] != "interactive" || first["sql"] != "SELECT 1" {
		t.Errorf("first line = %s", lines[0])
	}

	// 追加不改写：重新打开后旧记录仍在，新记录续在尾部。
	if err := h.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	h2, err := OpenHistory(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer h2.Close()
	if err := h2.Append(HistoryEntry{Timestamp: "2026-12-29T08:02:00Z", Origin: "user", Purpose: "interactive", SQL: "SELECT 3"}); err != nil {
		t.Fatalf("append after reopen: %v", err)
	}
	lines = readLines(t, path)
	if len(lines) != 3 {
		t.Fatalf("after reopen lines = %d, want 3", len(lines))
	}
	if !strings.Contains(lines[0], "SELECT 1") || !strings.Contains(lines[2], "SELECT 3") {
		t.Errorf("history rewritten: %v", lines)
	}
}

func TestHistoryRejectsInvalidEntries(t *testing.T) {
	h, path := openTempHistory(t)

	cases := []struct {
		name string
		e    HistoryEntry
		want string
	}{
		{"origin not in L0 enum", HistoryEntry{Timestamp: "2026-12-29T08:00:00Z", Origin: "browser", Purpose: "p", SQL: "SELECT 1"}, "origin"},
		{"origin unattributed", HistoryEntry{Timestamp: "2026-12-29T08:00:00Z", Purpose: "p", SQL: "SELECT 1"}, "origin"},
		{"timestamp not RFC3339", HistoryEntry{Origin: "user", Purpose: "p", SQL: "SELECT 1"}, "timestamp"},
		{"outcome not in enum", HistoryEntry{Timestamp: "2026-12-29T08:00:00Z", Origin: "user", Purpose: "p", SQL: "SELECT 1", Outcome: "maybe"}, "outcome"},
		{"foreign schemaVersion", HistoryEntry{SchemaVersion: 99, Timestamp: "2026-12-29T08:00:00Z", Origin: "user", Purpose: "p", SQL: "SELECT 1"}, "schemaVersion"},
	}
	for _, c := range cases {
		if err := h.Append(c.e); err == nil {
			t.Errorf("%s: want error", c.name)
		} else if !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %q should mention %q", c.name, err, c.want)
		}
	}
	if lines := readLines(t, path); len(lines) != 0 {
		t.Errorf("rejected entries wrote %d lines, want 0", len(lines))
	}
}

func TestHistoryStopsAtCap(t *testing.T) {
	h, path := openTempHistory(t)
	e := HistoryEntry{Timestamp: "2026-12-29T08:00:00Z", Origin: "user", Purpose: "interactive", SQL: "SELECT 1"}
	if err := h.Append(e); err != nil {
		t.Fatalf("first append: %v", err)
	}
	// 内部测试：把上限压到当前已写字节数，走与 1 MiB 契约上限相同的拒绝路径。
	h.maxBytes = h.written
	if err := h.Append(e); !errors.Is(err, ErrHistoryCapped) {
		t.Fatalf("second append: err = %v, want ErrHistoryCapped", err)
	}
	if !h.Capped() {
		t.Fatal("Capped() = false after cap")
	}
	// 到顶即停：文件不再增长，既有行原样保留。
	before := readLines(t, path)
	if len(before) != 1 {
		t.Fatalf("lines = %d, want 1", len(before))
	}
	if err := h.Append(e); !errors.Is(err, ErrHistoryCapped) {
		t.Fatalf("append after cap: %v", err)
	}
	if after := readLines(t, path); len(after) != len(before) {
		t.Errorf("history grew past cap: %d -> %d", len(before), len(after))
	}
}

func TestHistoryContractMatchesCode(t *testing.T) {
	c, err := LoadHistoryContract(filepath.Join("history-baseline.json"))
	if err != nil {
		t.Fatalf("LoadHistoryContract: %v", err)
	}
	if c.Version != HistorySchemaVersion {
		t.Errorf("contract version = %d, code HistorySchemaVersion = %d", c.Version, HistorySchemaVersion)
	}
	if c.Storage.Format != "ndjson" {
		t.Errorf("storage.format = %q, want ndjson", c.Storage.Format)
	}
	if c.Storage.DefaultFile != HistoryDefaultFile {
		t.Errorf("storage.default_file = %q, code = %q", c.Storage.DefaultFile, HistoryDefaultFile)
	}
	if c.Storage.MaxBytes != HistoryMaxBytes {
		t.Errorf("storage.max_bytes = %d, code = %d", c.Storage.MaxBytes, HistoryMaxBytes)
	}
	wantFields := []string{"schemaVersion", "timestamp", "origin", "purpose", "sql"}
	if len(c.RequiredFields) != len(wantFields) {
		t.Fatalf("required_fields = %v, want %v", c.RequiredFields, wantFields)
	}
	for i, f := range wantFields {
		if c.RequiredFields[i] != f {
			t.Errorf("required_fields[%d] = %q, want %q", i, c.RequiredFields[i], f)
		}
	}
	if len(c.Origins) != 2 || c.Origins[0] != "user" || c.Origins[1] != "app" {
		t.Errorf("origins = %v, want [user app]", c.Origins)
	}
}
