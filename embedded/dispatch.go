// Package embedded 是 v5 #4 嵌入构建面的能力出口。
//
// 设计纪律（宪法）：
//   - 这里只加「构建面」——平台无关的 JSON 能力分派 + 握手；内核能力代码零改动；
//   - 驱动 IO 面不进 embedded（wasm 只覆盖纯计算能力）；
//   - 内核「被链接」而非「知道被链接」——本包不引入任何宿主/嵌入概念到能力包。
//
// 导出符号由 build-tag 门控的 shim 提供（cgo.go / wasm.go），
// 它们只调用本包的 Dispatch，不复制任何语义。
package embedded

import (
	"encoding/json"
	"fmt"

	"github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/dbcore/formparity"
	"github.com/Ben-guanzhi/dbcore/fuzzy"
	"github.com/Ben-guanzhi/dbcore/keyset"
	"github.com/Ben-guanzhi/dbcore/masking"
	"github.com/Ben-guanzhi/dbcore/schemadiff"
	"github.com/Ben-guanzhi/dbcore/sqlformat"
	"github.com/Ben-guanzhi/dbcore/sqlrisk"
)

// ABI 主版本；破坏性 ABI 变更才 +1（走 spec PR）。
const AbiVersion = 1

// capabilityRequest 是所有能力入口的统一 JSON 请求形状。
type capabilityRequest struct {
	Capability string          `json:"capability"`
	Input      json.RawMessage `json:"input"`
}

// capabilityResponse 是统一 JSON 响应；拒绝时不返回内容。
type capabilityResponse struct {
	Capability string          `json:"capability"`
	Output     json.RawMessage `json:"output"`
	Error      string          `json:"error,omitempty"`
}

// allowedCapabilities 是允许进入嵌入形态的纯计算能力白名单。
// 驱动 / 连接 / 执行等 IO 能力不在其中（wasm 目标硬约束）。
var allowedCapabilities = map[string]bool{
	"sqlformat": true, "sqlrisk": true, "masking": true,
	"datagen": true, "schemadiff": true, "fuzzy": true, "keyset": true,
}

// Dispatch 是 cgo 与 wasm 导出共享的唯一能力分派入口。
// 入参/出参都是 UTF-8 JSON 字节（内存约定见 workspace-spec/docs/embedded-abi.md）。
func Dispatch(requestJSON []byte) []byte {
	var req capabilityRequest
	resp := capabilityResponse{Capability: req.Capability}
	if err := json.Unmarshal(requestJSON, &req); err != nil {
		resp.Error = fmt.Sprintf("invalid request: %v", err)
		return marshal(resp)
	}
	resp.Capability = req.Capability

	if !allowedCapabilities[req.Capability] {
		resp.Error = "EMBEDDED_ERR_CAPABILITY_NOT_PURE: " + req.Capability
		return marshal(resp)
	}

	out, err := run(req.Capability, req.Input)
	if err != nil {
		resp.Error = err.Error()
		return marshal(resp)
	}
	resp.Output = out
	return marshal(resp)
}

// Handshake 返回 ABI 描述符 JSON（版本 + fixture digest + 导出清单）。
// 宿主据此核对「链接的库与契约同源」，避免三形态漂移。
func Handshake() []byte {
	exports := make([]exportEntry, 0, len(allowedCapabilities))
	for cap := range allowedCapabilities {
		exports = append(exports, exportEntry{
			Symbol:     "dbcore_" + cap,
			Capability: cap,
			Signature:  "(ptr,len)->ptr",
			Pure:       true,
		})
	}
	doc := map[string]any{
		"abiVersion":       AbiVersion,
		"minAbiVersion":    AbiVersion,
		"capabilityDigest": formparity.Digest(formparity.CanonicalFixtures()),
		"exports":          exports,
		"memory":           map[string]any{"ownership": "caller-alloc", "encoding": "utf-8-json"},
	}
	b, _ := json.Marshal(doc)
	return b
}

type exportEntry struct {
	Symbol     string `json:"symbol"`
	Capability string `json:"capability"`
	Signature  string `json:"signature"`
	Pure       bool   `json:"pure"`
}

func marshal(v any) []byte {
	b, _ := json.Marshal(v)
	return b
}

// run 把纯能力调用分派到内核既有函数；无一处复制语义。
func run(cap string, input json.RawMessage) (json.RawMessage, error) {
	switch cap {
	case "sqlrisk":
		var q struct {
			SQL string `json:"sql"`
		}
		if err := json.Unmarshal(input, &q); err != nil {
			return nil, err
		}
		return json.Marshal(sqlrisk.Assess(q.SQL))
	case "sqlformat":
		var q struct {
			SQL string `json:"sql"`
		}
		if err := json.Unmarshal(input, &q); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]string{"sql": sqlformat.Format(q.SQL)})
	case "masking":
		var q struct {
			Columns []string `json:"columns"`
			Rows    [][]any  `json:"rows"`
		}
		if err := json.Unmarshal(input, &q); err != nil {
			return nil, err
		}
		pol := masking.Default()
		out := make([][]any, 0, len(q.Rows))
		for _, row := range q.Rows {
			out = append(out, pol.RowInterface(q.Columns, row))
		}
		return json.Marshal(map[string]any{"rows": out})
	case "schemadiff":
		var q struct {
			Source schemadiff.Snapshot `json:"source"`
			Target schemadiff.Snapshot `json:"target"`
		}
		if err := json.Unmarshal(input, &q); err != nil {
			return nil, err
		}
		return json.Marshal(schemadiff.Diff(&q.Source, &q.Target, schemadiff.Options{}))
	case "datagen":
		var q struct {
			Columns []dbcore.ColumnInfo `json:"columns"`
			Opt     dbcore.GenOptions   `json:"opt"`
		}
		if err := json.Unmarshal(input, &q); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"rows": dbcore.GenerateRows(q.Columns, q.Opt)})
	case "fuzzy":
		var q struct {
			Needle   string   `json:"needle"`
			Haystack []string `json:"haystack"`
		}
		if err := json.Unmarshal(input, &q); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"indices": fuzzy.MatchIndices(q.Needle, q.Haystack)})
	case "keyset":
		var q struct {
			DBType  string              `json:"dbType"`
			Columns []dbcore.ColumnInfo `json:"columns"`
		}
		if err := json.Unmarshal(input, &q); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"keys": keyset.Keys(q.DBType, q.Columns, nil)})
	default:
		return nil, fmt.Errorf("EMBEDDED_ERR_CAPABILITY_NOT_PURE: %s export not wired", cap)
	}
}
