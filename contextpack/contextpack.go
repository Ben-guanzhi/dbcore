// Package contextpack 把 schema 事实压成「token 预算内的 agent 上下文」。
//
// 契约在 workspace-spec/proto/context.proto（v3 #2，L0 先行）。本包是 L1 内核
// 实现：纯数据变换，无 IO、无 UI、不持有连接——调用方把已经取到的 schema 结构
// 传进来，本包只负责按预算裁断。
//
// 设计的核心不是「怎么裁」，而是**裁断必须可观测**：
//
//	静默截断会让 agent 对残缺结构产生错误确信——它看到 3 张表就以为库里只有
//	3 张表，据此写出的迁移脚本会漏掉全部其余表。所以每一处裁断都必须进
//	Truncations，让调用方能把「这是全部」与「这是被裁剪过的」区分开。
//
// 确定性同样重要：同一输入必须产出同一上下文（优先级 → 名称的稳定排序），
// 否则 agent 的行为不可复现，replay 评测集也就失去意义。
package contextpack

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

// Priority 是表的裁断优先级（context.proto TablePriority）。
type Priority int

const (
	// PriorityNormal 是缺省优先级。
	PriorityNormal Priority = iota
	// PriorityCore 是核心表（迁移目标/业务主表），裁断时最后才被裁。
	PriorityCore
	// PriorityAuxiliary 是辅助表（日志/归档/临时），最先被裁。
	PriorityAuxiliary
)

// rank 返回裁断排序用的数值：越小越优先保留。
func (p Priority) rank() int {
	switch p {
	case PriorityCore:
		return 0
	case PriorityNormal:
		return 1
	case PriorityAuxiliary:
		return 2
	default:
		return 1
	}
}

// String 返回契约里的枚举名，便于日志与测试断言。
func (p Priority) String() string {
	switch p {
	case PriorityCore:
		return "TABLE_PRIORITY_CORE"
	case PriorityAuxiliary:
		return "TABLE_PRIORITY_AUXILIARY"
	default:
		return "TABLE_PRIORITY_NORMAL"
	}
}

// Column 是列的上下文形态。
type Column struct {
	Name       string
	TypeName   string
	Nullable   bool
	PrimaryKey bool
	Comment    string
}

// ForeignKey 是外键的上下文形态。
type ForeignKey struct {
	Name       string
	Columns    []string
	RefTable   string
	RefColumns []string
}

// Table 是输入的单表结构（调用方从 catalog 读取后传入）。
type Table struct {
	Name        string
	Schema      string
	Columns     []Column
	ForeignKeys []ForeignKey
	Priority    Priority
}

// Sample 是采样约束（context.proto SampleConstraint）。
type Sample struct {
	MaxRows      uint32
	MaxCellBytes uint32
}

// Request 是构造上下文包的输入。
type Request struct {
	Schema           string
	Tables           []string
	TokenBudget      uint32
	IncludeComments  bool
	Sample           *Sample
	PriorityOverride map[string]Priority
}

// TruncationReason 说明「为什么这个包是不完整的」。
type TruncationReason int

const (
	ReasonTables TruncationReason = iota + 1
	ReasonColumns
	ReasonComments
	ReasonForeignKeys
)

// String 返回契约里的枚举名。
func (r TruncationReason) String() string {
	switch r {
	case ReasonTables:
		return "TRUNCATION_REASON_TABLES"
	case ReasonColumns:
		return "TRUNCATION_REASON_COLUMNS"
	case ReasonComments:
		return "TRUNCATION_REASON_COMMENTS"
	case ReasonForeignKeys:
		return "TRUNCATION_REASON_FOREIGN_KEYS"
	default:
		return "TRUNCATION_REASON_UNSPECIFIED"
	}
}

// Truncation 记录一处裁断。
type Truncation struct {
	Reason   TruncationReason
	Detail   string
	Affected []string
}

// TableSummary 是输出里的单表。
type TableSummary struct {
	Name             string
	Schema           string
	Columns          []Column
	ForeignKeys      []ForeignKey
	Priority         Priority
	TruncatedColumns uint32
}

// Pack 是构造结果。
type Pack struct {
	Tables            []TableSummary
	EstimatedTokens   uint32
	Truncations       []Truncation
	SchemaFingerprint string
}

// ErrInvalidBudget 表示 token 预算非法。
//
// 预算 = 0 **不是**「无限制」：那会让调用方以为有保护而实际没有，最终在
// prompt 里塞进整库 schema。要无限制请显式传一个足够大的值。
var ErrInvalidBudget = fmt.Errorf("contextpack: token_budget must be > 0")

// tokensPerColumn 是每列的固定估算开销（名字 + 类型 + 少量标点）。
//
// 为什么用固定值而不是真 tokenizer：内核不能依赖任何特定模型的分词器
// （那是 L2/产品层的选择），但预算裁断必须有一个**稳定、可测、跨语言一致**
// 的估算口径。固定值满足这三条；精确计数由调用方在自己那侧做。
const tokensPerColumn = 8

// tokensPerTable 是每张表的固定开销（表名 + 结构标点）。
const tokensPerTable = 12

// tokensPerComment 是列注释的固定开销（有注释才算）。
const tokensPerComment = 6

// tokensPerForeignKey 是每条外键的固定开销。
const tokensPerForeignKey = 10

// Build 按预算构造上下文包。
//
// 裁断顺序（确定性，且从「最该保」到「最可弃」）：
//  1. 表级：按 (优先级, 名称) 排序后，从低优先级开始整表裁掉；
//  2. 表内：注释 → 外键 → 列（列内主键列留到最后）。
//
// 表级判据用「表 + 主键列」的最小成本，而不是全量成本：列本来就可裁，用全量
// 成本筛表会把「列多」错判成「表放不下」，让一张本可进上下文的表整个出局。
//
// 每一处裁断都进 Truncations，绝不静默。
func Build(tables []Table, req Request) (Pack, error) {
	if req.TokenBudget == 0 {
		return Pack{}, ErrInvalidBudget
	}
	// 1) 选表：req.Tables 非空时只保留列出的；否则全部。
	want := map[string]bool{}
	for _, n := range req.Tables {
		want[n] = true
	}
	selected := make([]Table, 0, len(tables))
	for _, t := range tables {
		if req.Schema != "" && t.Schema != req.Schema {
			continue
		}
		if len(want) > 0 && !want[t.Name] {
			continue
		}
		if p, ok := req.PriorityOverride[t.Name]; ok {
			t.Priority = p
		}
		selected = append(selected, t)
	}
	// 2) 稳定排序：优先级升序（core 在前），同优先级按名称。
	sort.SliceStable(selected, func(i, j int) bool {
		if selected[i].Priority.rank() != selected[j].Priority.rank() {
			return selected[i].Priority.rank() < selected[j].Priority.rank()
		}
		return selected[i].Name < selected[j].Name
	})

	pack := Pack{
		Tables:            []TableSummary{},
		Truncations:       []Truncation{},
		SchemaFingerprint: fingerprint(selected),
	}
	budget := int(req.TokenBudget)

	// 3) 表级裁断：从尾部（最低优先级）往前裁。
	//
	// 判据用「该表的最小成本」（表开销 + 主键列）而不是全量成本：全量成本会
	// 让一张宽表因为列多而整表出局，但列本来就可以裁——先用全量筛表，等于
	// 把「列多」错判成「表放不下」，结果是一张本来能进上下文的表被整个丢掉。
	// 表能进就先进，列超了在下面第 4 步裁。
	keep := len(selected)
	for keep > 0 {
		cost := minTablesCost(selected[:keep])
		if cost <= budget {
			break
		}
		keep--
	}
	if keep < len(selected) {
		dropped := make([]string, 0, len(selected)-keep)
		for _, t := range selected[keep:] {
			dropped = append(dropped, t.Name)
		}
		sort.Strings(dropped)
		pack.Truncations = append(pack.Truncations, Truncation{
			Reason:   ReasonTables,
			Detail:   fmt.Sprintf("裁掉 %d 张表（预算不足，低优先级优先）", len(dropped)),
			Affected: dropped,
		})
	}
	if keep == 0 {
		// 连一张表都放不下：返回空包 + 裁断说明，而不是报错——调用方需要知道
		// 「预算是真的不够」，而不是「调用失败」。
		pack.EstimatedTokens = 0
		return pack, nil
	}

	// 4) 逐表构造；预算仍紧时裁列 / 注释 / 外键。
	for _, t := range selected[:keep] {
		sum := TableSummary{
			Name:        t.Name,
			Schema:      t.Schema,
			Priority:    t.Priority,
			Columns:     append([]Column(nil), t.Columns...),
			ForeignKeys: append([]ForeignKey(nil), t.ForeignKeys...),
		}
		if !req.IncludeComments {
			// 调用方没要注释：清空但不算「裁断」（这是请求语义，不是预算妥协）。
			for i := range sum.Columns {
				sum.Columns[i].Comment = ""
			}
		}
		used := pack.EstimatedTokens + tableCost(sum)
		if used > uint32(budget) {
			// 裁断顺序按「信息价值从低到高」：注释 → 外键 → 列。
			//
			// 注释最先牺牲：它常有价值但不是结构本身，清空后列仍在，agent 至少
			// 知道「有这一列」。外键次之：跨表关系重要，但单表结构仍完整。列最后
			// 裁，且主键列留到最末——少了主键，agent 就无法关联任何数据。
			if sum.Columns != nil {
				had := false
				for i := range sum.Columns {
					if sum.Columns[i].Comment != "" {
						used -= tokensPerComment
						sum.Columns[i].Comment = ""
						had = true
					}
				}
				if had {
					pack.Truncations = append(pack.Truncations, Truncation{
						Reason:   ReasonComments,
						Detail:   fmt.Sprintf("%s 清空列注释（预算不足）", t.Name),
						Affected: []string{t.Name},
					})
				}
			}
			if used > uint32(budget) && len(sum.ForeignKeys) > 0 {
				n := len(sum.ForeignKeys)
				used -= uint32(n * tokensPerForeignKey)
				sum.ForeignKeys = nil
				pack.Truncations = append(pack.Truncations, Truncation{
					Reason:   ReasonForeignKeys,
					Detail:   fmt.Sprintf("%s 裁掉 %d 条外键（预算不足）", t.Name, n),
					Affected: []string{t.Name},
				})
			}
			if used > uint32(budget) {
				// 列级裁断：从尾部裁，主键列留到最后。
				order := truncationOrder(sum.Columns)
				dropped := uint32(0)
				for _, idx := range order {
					if used <= uint32(budget) {
						break
					}
					c := sum.Columns[idx]
					used -= columnCost(c)
					sum.Columns = removeAt(sum.Columns, idx)
					dropped++
				}
				if dropped > 0 {
					sum.TruncatedColumns = dropped
					pack.Truncations = append(pack.Truncations, Truncation{
						Reason:   ReasonColumns,
						Detail:   fmt.Sprintf("%s 裁掉 %d 列（预算不足）", t.Name, dropped),
						Affected: []string{t.Name},
					})
				}
			}
		}
		pack.EstimatedTokens += tableCost(sum)
		pack.Tables = append(pack.Tables, sum)
	}
	return pack, nil
}

// minTablesCost 估算一组表的**最小** token 开销：表开销 + 主键列。
//
// 这是「这张表能不能进上下文」的下界。用它筛表、再在构造阶段裁列，比用全量
// 成本筛表更符合调用方意图——调用方给预算时想要的是「尽量多给结构」，
// 而不是「只保留恰好整表放得下的那几张」。
func minTablesCost(tables []Table) int {
	total := 0
	for _, t := range tables {
		total += tokensPerTable
		// 至少保留主键列；没有主键时保留第一列（空表无意义）。
		pk := 0
		for _, c := range t.Columns {
			if c.PrimaryKey {
				pk++
			}
		}
		if pk == 0 && len(t.Columns) > 0 {
			pk = 1
		}
		total += pk * tokensPerColumn
	}
	return total
}

// tableCost 估算单表的 token 开销（按已构造的 summary）。
func tableCost(t TableSummary) uint32 {
	total := uint32(tokensPerTable)
	for _, c := range t.Columns {
		total += columnCost(c)
	}
	total += uint32(len(t.ForeignKeys) * tokensPerForeignKey)
	return total
}

// columnCost 估算单列开销。
func columnCost(c Column) uint32 {
	n := uint32(tokensPerColumn)
	if c.Comment != "" {
		n += tokensPerComment
	}
	return n
}

// truncationOrder 返回裁列的索引顺序：非主键列从后往前，主键列最后。
//
// 主键放最后是因为它是「这行是什么」的唯一标识——agent 少了主键就完全无法
// 关联数据；而少了某个普通列，至少还能知道它存在（truncated_columns 会说明）。
func truncationOrder(cols []Column) []int {
	var normal, pk []int
	for i, c := range cols {
		if c.PrimaryKey {
			pk = append(pk, i)
		} else {
			normal = append(normal, i)
		}
	}
	// 非主键：从尾部开始裁。
	order := make([]int, 0, len(cols))
	for i := len(normal) - 1; i >= 0; i-- {
		order = append(order, normal[i])
	}
	order = append(order, pk...)
	return order
}

// removeAt 删除切片中指定索引的元素（保持顺序）。
func removeAt(cols []Column, idx int) []Column {
	out := make([]Column, 0, len(cols)-1)
	out = append(out, cols[:idx]...)
	out = append(out, cols[idx+1:]...)
	return out
}

// fingerprint 计算 schema 结构的稳定摘要。
//
// 只包含结构（schema/表名/列名/类型/主键/外键指向），**不含注释与优先级**：
// 前者是内容不是结构，后者是调用方的策略选择——把它们算进去会让「同结构、
// 不同策略」的两次调用指纹不同，agent 就会误以为结构变了。
func fingerprint(tables []Table) string {
	h := sha256.New()
	// 按名称排序，消除输入顺序的影响。
	sorted := make([]Table, len(tables))
	copy(sorted, tables)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	for _, t := range sorted {
		fmt.Fprintf(h, "T|%s|%s\n", t.Schema, t.Name)
		cols := make([]Column, len(t.Columns))
		copy(cols, t.Columns)
		sort.SliceStable(cols, func(i, j int) bool { return cols[i].Name < cols[j].Name })
		for _, c := range cols {
			fmt.Fprintf(h, "C|%s|%s|%t|%t\n", c.Name, c.TypeName, c.Nullable, c.PrimaryKey)
		}
		fks := make([]ForeignKey, len(t.ForeignKeys))
		copy(fks, t.ForeignKeys)
		sort.SliceStable(fks, func(i, j int) bool { return fks[i].Name < fks[j].Name })
		for _, fk := range fks {
			fmt.Fprintf(h, "F|%s|%s|%s|%s\n", fk.Name,
				strings.Join(fk.Columns, ","), fk.RefTable, strings.Join(fk.RefColumns, ","))
		}
	}
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}
