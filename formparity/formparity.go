// Package formparity implements v5 #5: 三形态行为对拍 rig.
//
// 同一 conformance fixture 在 树内 / sidecar(v4) / 嵌入库(cgo) / wasm 四路径
// 执行，输出逐字节一致。防漂移先于形态铺开——形态尚未构建时，rig 不假装绿：
// 缺失的形态以 available=false 明确登记，可用的形态必须逐字节对齐。
//
// 本包只依赖内核纯能力包（sqlrisk/sqlformat/masking/schemadiff），
// 零 UI / 零产品 / 零 IO；内核「被链接」而非「知道被链接」。
package formparity

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"

	"github.com/Ben-guanzhi/dbcore/masking"
	"github.com/Ben-guanzhi/dbcore/schemadiff"
	"github.com/Ben-guanzhi/dbcore/sqlformat"
	"github.com/Ben-guanzhi/dbcore/sqlrisk"
)

// Form 标识一种内核交付形态。
type Form string

const (
	FormInTree  Form = "in-tree"
	FormSidecar Form = "sidecar"
	FormCGO     Form = "cgo"
	FormWASM    Form = "wasm"
)

// Fixture 是一条能力对拍用例（输入 + 规范化输出）。
type Fixture struct {
	Capability string          `json:"capability"`
	ID         string          `json:"id"`
	Input      json.RawMessage `json:"input"`
	Output     json.RawMessage `json:"output"`
}

// CanonicalFixtures 返回对拍基线：以进程内内核调用产出的规范化 JSON 输出为准。
// 所有形态必须在同一 fixture 上产出逐字节相同的 Output。
func CanonicalFixtures() []Fixture {
	sqls := []struct{ id, text string }{
		{"read-simple", "SELECT * FROM users"},
		{"read-limited", "SELECT a, b FROM t WHERE a=1 LIMIT 10"},
		{"write", "INSERT INTO t VALUES (1)"},
		{"destructive", "DELETE FROM users"},
		{"drop", "DROP TABLE t"},
	}
	out := make([]Fixture, 0, len(sqls)+3)
	for _, s := range sqls {
		in, _ := json.Marshal(map[string]string{"sql": s.text})
		o, _ := json.Marshal(sqlrisk.Assess(s.text))
		out = append(out, Fixture{"sqlrisk", s.id, in, o})
	}

	fmtIn := "select a,b from t where a=1"
	in, _ := json.Marshal(map[string]string{"sql": fmtIn})
	o, _ := json.Marshal(map[string]string{"sql": sqlformat.Format(fmtIn)})
	out = append(out, Fixture{"sqlformat", "format-basic", in, o})

	cols := []string{"id", "email"}
	rows := [][]any{{1, "alice@example.com"}, {2, "bob@example.com"}}
	in, _ = json.Marshal(map[string]any{"columns": cols, "rows": rows})
	pol := masking.Default()
	masked := make([][]any, 0, len(rows))
	for _, row := range rows {
		masked = append(masked, pol.RowInterface(cols, row))
	}
	o, _ = json.Marshal(map[string]any{"rows": masked})
	out = append(out, Fixture{"masking", "mask-email", in, o})

	src := schemadiff.Snapshot{Tables: []schemadiff.Table{{Name: "users"}}}
	tgt := schemadiff.Snapshot{Tables: []schemadiff.Table{}}
	in, _ = json.Marshal(map[string]any{"source": src, "target": tgt})
	o, _ = json.Marshal(schemadiff.Diff(&src, &tgt, schemadiff.Options{}))
	out = append(out, Fixture{"schemadiff", "drop-table", in, o})

	return out
}

// Digest 返回 fixture 集合的内容 digest（按 capability/id 排序后哈希）。
// 三形态对拍时先核对 digest 一致，再逐条比对输出。
func Digest(fs []Fixture) string {
	cp := append([]Fixture(nil), fs...)
	sort.Slice(cp, func(i, j int) bool {
		if cp[i].Capability != cp[j].Capability {
			return cp[i].Capability < cp[j].Capability
		}
		return cp[i].ID < cp[j].ID
	})
	h := sha256.New()
	for _, f := range cp {
		h.Write([]byte(f.Capability + "/" + f.ID + "\x00"))
		h.Write(f.Input)
		h.Write([]byte("\x00"))
		h.Write(f.Output)
		h.Write([]byte("\x00"))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// Compare 比较某形态的输出与基线逐字节一致性。
// 返回所有不一致项的说明（空切片表示全绿）。
func Compare(fs []Fixture, cap, id string, output json.RawMessage) []string {
	var problems []string
	for _, f := range fs {
		if f.Capability != cap || f.ID != id {
			continue
		}
		if string(f.Output) != string(output) {
			problems = append(problems, fmt.Sprintf("%s/%s: baseline=%s got=%s", cap, id, f.Output, output))
		}
		return problems
	}
	return []string{fmt.Sprintf("%s/%s: no such fixture", cap, id)}
}
