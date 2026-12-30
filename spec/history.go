// Package spec 是内核契约数据（spec/*.json 基线）的 Go 消费面。
//
// history-baseline.json + HistoryRecorder 实现 P11 的追加式执行历史：
//   - 追加不改写：O_APPEND，一行一条记录，历史文件永不回填；
//   - 版本戳：每条记录带 schemaVersion，读者遇到不认识的版本按「未知版本」处理；
//   - 上限 1 MiB（契约 storage.max_bytes），到顶即停（ErrHistoryCapped），不轮转；
//   - 字段与 L0 workspace-spec/schema/history.schema.json 逐一对齐。
//
// freeze-exception (v6 kernel freeze): P11 要求内核侧有历史/版本戳契约，否则
// 每个宿主自造一种 NDJSON 格式与版本语义（与 P4 的 ExecOptions 同理）。新增
// 独立包、纯本地文件 IO，零改动现有冻结面（驱动/构建面/纯能力面）。
package spec

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const (
	// HistorySchemaVersion 是当前写入方的 schema 版本，与
	// history-baseline.json 的 version 同步（契约变更时递增）。
	HistorySchemaVersion = 1
	// HistoryDefaultFile / HistoryMaxBytes 与 history-baseline.json 的
	// storage 段一致；TestHistoryContractMatchesCode 负责钉住这组对应关系。
	HistoryDefaultFile = "history.ndjson"
	HistoryMaxBytes    = int64(1 << 20)
)

// ErrHistoryCapped 报告历史文件已达契约上限。到顶即停：不轮转、不删除、
// 不覆盖——追加式日志的既有内容永远不被改写。
var ErrHistoryCapped = errors.New("spec: history log at capacity (1 MiB); append refused")

// HistoryEntry 是落盘的一行。字段名与 L0 schema/history.schema.json 一致
// （camelCase）。Origin 只允许 user/app：未指明来源的执行不写历史，由调用方
// 先完成分类，所以这里没有「未指明」值。
type HistoryEntry struct {
	SchemaVersion int    `json:"schemaVersion"`
	Timestamp     string `json:"timestamp"`
	SessionID     string `json:"sessionId,omitempty"`
	ConnectionID  string `json:"connectionId,omitempty"`
	Database      string `json:"database,omitempty"`
	Origin        string `json:"origin"`
	Purpose       string `json:"purpose"`
	SQL           string `json:"sql"`
	LogQuery      bool   `json:"logQuery,omitempty"`
	Outcome       string `json:"outcome,omitempty"`
	DurationMs    int64  `json:"durationMs,omitempty"`
	RowCount      int64  `json:"rowCount,omitempty"`
}

// historyOrigins / historyOutcomes 镜像 L0 枚举（schema/history.schema.json
// 引用的 ExecutionOrigin 与 outcome 枚举）。
var (
	historyOrigins  = map[string]bool{"user": true, "app": true}
	historyOutcomes = map[string]bool{"success": true, "failure": true, "rejected": true}
)

// HistoryRecorder 追加写一个执行历史文件。零值不可用，用 OpenHistory。
// 并发安全：宿主的 UI 线程与后台任务都会 Append。
type HistoryRecorder struct {
	mu       sync.Mutex
	path     string
	file     *os.File
	maxBytes int64
	written  int64
	capped   bool
}

// HistoryDefaultPath 返回默认落盘路径：<userConfig>/polydb/history.ndjson。
func HistoryDefaultPath() string {
	dir, err := os.UserConfigDir()
	if err != nil || dir == "" {
		return HistoryDefaultFile
	}
	return filepath.Join(dir, "polydb", HistoryDefaultFile)
}

// OpenHistory 打开（或创建）path 上的历史文件，以 O_APPEND 追加。path 为空
// 时用 HistoryDefaultPath。文件已达到上限的打开即为 capped 态：读旧记录可以，
// 追加一律返回 ErrHistoryCapped。
func OpenHistory(path string) (*HistoryRecorder, error) {
	if path == "" {
		path = HistoryDefaultPath()
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("spec: history dir: %w", err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, fmt.Errorf("spec: history open: %w", err)
	}
	h := &HistoryRecorder{path: path, file: f, maxBytes: HistoryMaxBytes}
	if st, statErr := f.Stat(); statErr == nil {
		h.written = st.Size()
	}
	if h.written >= h.maxBytes {
		h.capped = true
	}
	return h, nil
}

// Append 校验并追加一条记录。记录先补齐/校验版本戳与 L0 枚举，再整体写入
// （单次 Write，NDJSON 行不被交错）。已达上限返回 ErrHistoryCapped。
func (h *HistoryRecorder) Append(e HistoryEntry) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.capped {
		return ErrHistoryCapped
	}
	if e.SchemaVersion == 0 {
		e.SchemaVersion = HistorySchemaVersion
	}
	if e.SchemaVersion != HistorySchemaVersion {
		return fmt.Errorf("spec: history schemaVersion %d, writer only emits %d", e.SchemaVersion, HistorySchemaVersion)
	}
	if _, err := time.Parse(time.RFC3339, e.Timestamp); err != nil {
		return fmt.Errorf("spec: history timestamp %q is not RFC3339: %w", e.Timestamp, err)
	}
	if !historyOrigins[e.Origin] {
		return fmt.Errorf("spec: history origin %q not in L0 enum (user|app)", e.Origin)
	}
	if e.Outcome != "" && !historyOutcomes[e.Outcome] {
		return fmt.Errorf("spec: history outcome %q not in L0 enum (success|failure|rejected)", e.Outcome)
	}
	line, err := json.Marshal(e)
	if err != nil {
		return fmt.Errorf("spec: history marshal: %w", err)
	}
	line = append(line, '\n')
	if h.written+int64(len(line)) > h.maxBytes {
		h.capped = true
		return ErrHistoryCapped
	}
	n, err := h.file.Write(line)
	h.written += int64(n)
	if err != nil {
		return fmt.Errorf("spec: history append: %w", err)
	}
	return nil
}

// Path 返回落盘路径。
func (h *HistoryRecorder) Path() string {
	if h == nil {
		return ""
	}
	return h.path
}

// Capped 报告历史是否已达上限（到顶即停）。
func (h *HistoryRecorder) Capped() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.capped
}

// Close 关闭底层文件。
func (h *HistoryRecorder) Close() error {
	if h == nil || h.file == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	err := h.file.Close()
	h.file = nil
	return err
}

// HistoryContract 是 history-baseline.json 的反序列化形态。
type HistoryContract struct {
	Version int    `json:"version"`
	Comment string `json:"comment"`
	Storage struct {
		Format      string `json:"format"`
		DefaultFile string `json:"default_file"`
		MaxBytes    int64  `json:"max_bytes"`
	} `json:"storage"`
	RequiredFields []string `json:"required_fields"`
	Origins        []string `json:"origins"`
	Outcomes       []string `json:"outcomes"`
}

// LoadHistoryContract 读取并解析 history-baseline.json。供测试与宿主启动时
// 校验「代码常量 == 契约声明」。
func LoadHistoryContract(path string) (*HistoryContract, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("spec: history contract: %w", err)
	}
	var c HistoryContract
	if err := json.Unmarshal(raw, &c); err != nil {
		return nil, fmt.Errorf("spec: history contract parse: %w", err)
	}
	return &c, nil
}
