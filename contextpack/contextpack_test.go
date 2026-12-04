package contextpack

import (
	"errors"
	"strings"
	"testing"
)

func col(name, typ string, pk bool, comment string) Column {
	return Column{Name: name, TypeName: typ, PrimaryKey: pk, Comment: comment}
}

func sampleTables() []Table {
	return []Table{
		{
			Name:   "users",
			Schema: "public",
			Columns: []Column{
				col("id", "INT4", true, "主键"),
				col("email", "VARCHAR", false, "登录邮箱"),
			},
			ForeignKeys: []ForeignKey{{Name: "fk_users_org", Columns: []string{"org_id"}, RefTable: "orgs", RefColumns: []string{"id"}}},
			Priority:    PriorityCore,
		},
		{
			Name:     "audit_log",
			Schema:   "public",
			Columns:  []Column{col("id", "INT8", true, ""), col("payload", "TEXT", false, "")},
			Priority: PriorityAuxiliary,
		},
		{
			Name:     "orders",
			Schema:   "public",
			Columns:  []Column{col("id", "INT8", true, ""), col("total", "NUMERIC", false, ""), col("note", "TEXT", false, "")},
			Priority: PriorityNormal,
		},
	}
}

// TestBuildCompletePackHasNoTruncations 验证预算充足时包完整、裁断列表为空。
func TestBuildCompletePackHasNoTruncations(t *testing.T) {
	pack, err := Build(sampleTables(), Request{TokenBudget: 10000, IncludeComments: true})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(pack.Tables) != 3 {
		t.Fatalf("want 3 tables, got %d", len(pack.Tables))
	}
	if len(pack.Truncations) != 0 {
		t.Fatalf("complete pack must have empty truncations, got %v", pack.Truncations)
	}
	if pack.EstimatedTokens == 0 {
		t.Fatal("estimated tokens must be non-zero for a non-empty pack")
	}
	if pack.EstimatedTokens > 10000 {
		t.Fatalf("estimated tokens %d exceeds budget", pack.EstimatedTokens)
	}
}

// TestBuildZeroBudgetIsRejected 验证预算 0 是非法参数，而不是「无限制」。
func TestBuildZeroBudgetIsRejected(t *testing.T) {
	if _, err := Build(sampleTables(), Request{TokenBudget: 0}); !errors.Is(err, ErrInvalidBudget) {
		t.Fatalf("want ErrInvalidBudget, got %v", err)
	}
}

// TestBuildTruncatesTablesByPriority 验证表级裁断按优先级：先裁辅助表，核心表最后。
func TestBuildTruncatesTablesByPriority(t *testing.T) {
	// 最小成本：每张表 12 + 主键 8 = 20。预算 25 只够一张表 → 必须留核心表。
	pack, err := Build(sampleTables(), Request{TokenBudget: 25, IncludeComments: false})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(pack.Tables) != 1 {
		t.Fatalf("want 1 table, got %d (%v)", len(pack.Tables), tableNames(pack))
	}
	// 留下的必须是核心表。
	if pack.Tables[0].Name != "users" {
		t.Fatalf("want the CORE table kept, got %q", pack.Tables[0].Name)
	}
	// 裁断必须可观测。
	found := false
	for _, tr := range pack.Truncations {
		if tr.Reason == ReasonTables {
			found = true
			if len(tr.Affected) != 2 {
				t.Fatalf("want 2 affected tables, got %v", tr.Affected)
			}
		}
	}
	if !found {
		t.Fatal("table truncation must be reported in truncations")
	}
}

// TestBuildTruncatesColumnsKeepsPrimaryKey 验证列级裁断优先保留主键列。
func TestBuildTruncatesColumnsKeepsPrimaryKey(t *testing.T) {
	tables := []Table{{
		Name:   "wide",
		Schema: "public",
		Columns: []Column{
			col("c1", "TEXT", false, ""),
			col("id", "INT8", true, ""),
			col("c2", "TEXT", false, ""),
			col("c3", "TEXT", false, ""),
		},
		Priority: PriorityNormal,
	}}
	// wide: 12 + 4*8 = 44。预算 36 够表 + 3 列（12+24=36），必裁 1 列。
	pack, err := Build(tables, Request{TokenBudget: 36})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(pack.Tables) != 1 {
		t.Fatalf("want 1 table, got %d", len(pack.Tables))
	}
	sum := pack.Tables[0]
	if sum.TruncatedColumns == 0 {
		t.Fatalf("expected column truncation, got %+v", sum)
	}
	// 主键必须在。
	hasPK := false
	for _, c := range sum.Columns {
		if c.Name == "id" && c.PrimaryKey {
			hasPK = true
		}
	}
	if !hasPK {
		t.Fatalf("primary key column must survive truncation, got %v", colNames(sum.Columns))
	}
	// 裁断可观测。
	found := false
	for _, tr := range pack.Truncations {
		if tr.Reason == ReasonColumns {
			found = true
		}
	}
	if !found {
		t.Fatal("column truncation must be reported")
	}
}

// TestBuildTruncatesCommentsBeforeColumns 验证注释比列先被牺牲。
func TestBuildTruncatesCommentsBeforeColumns(t *testing.T) {
	tables := []Table{{
		Name:   "t",
		Schema: "public",
		Columns: []Column{
			col("id", "INT8", true, "主键注释"),
			col("a", "TEXT", false, "注释A"),
		},
		Priority: PriorityNormal,
	}}
	// 表 12 + 2 列 16 = 28（无注释）；加 2 条注释 = 40。预算 32 够结构不够注释，
	// 因此注释被清空、列全部保留。
	pack, err := Build(tables, Request{TokenBudget: 32, IncludeComments: true})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	sum := pack.Tables[0]
	if len(sum.Columns) != 2 {
		t.Fatalf("columns must survive when only comments need trimming, got %v", colNames(sum.Columns))
	}
	for _, c := range sum.Columns {
		if c.Comment != "" {
			t.Fatalf("comments must be cleared before columns are dropped, %q kept", c.Name)
		}
	}
	found := false
	for _, tr := range pack.Truncations {
		if tr.Reason == ReasonComments {
			found = true
		}
	}
	if !found {
		t.Fatal("comment truncation must be reported")
	}
}

// TestBuildDeterministic 验证同输入同输出（含指纹）。
func TestBuildDeterministic(t *testing.T) {
	a, err := Build(sampleTables(), Request{TokenBudget: 10000, IncludeComments: true})
	if err != nil {
		t.Fatalf("build a: %v", err)
	}
	b, err := Build(sampleTables(), Request{TokenBudget: 10000, IncludeComments: true})
	if err != nil {
		t.Fatalf("build b: %v", err)
	}
	if a.SchemaFingerprint != b.SchemaFingerprint {
		t.Fatalf("fingerprint not stable: %q vs %q", a.SchemaFingerprint, b.SchemaFingerprint)
	}
	if len(a.Tables) != len(b.Tables) {
		t.Fatalf("table count differs between identical calls")
	}
	for i := range a.Tables {
		if a.Tables[i].Name != b.Tables[i].Name {
			t.Fatalf("table order not deterministic at %d: %q vs %q", i, a.Tables[i].Name, b.Tables[i].Name)
		}
	}
}

// TestFingerprintIgnoresCommentsAndPriority 验证指纹只反映结构。
func TestFingerprintIgnoresCommentsAndPriority(t *testing.T) {
	a := sampleTables()
	b := sampleTables()
	// 改注释与优先级：结构未变，指纹必须相同。
	b[0].Columns[1].Comment = "完全不同的注释"
	b[1].Priority = PriorityCore
	if fingerprint(a) != fingerprint(b) {
		t.Fatal("fingerprint must ignore comments and priority (they are content/policy, not structure)")
	}
	// 改结构：指纹必须变。
	c := sampleTables()
	c[0].Columns = append(c[0].Columns, col("extra", "TEXT", false, ""))
	if fingerprint(a) == fingerprint(c) {
		t.Fatal("fingerprint must change when structure changes")
	}
}

// TestBuildFiltersBySchemaAndTableList 验证 schema / tables 过滤。
func TestBuildFiltersBySchemaAndTableList(t *testing.T) {
	tables := sampleTables()
	tables = append(tables, Table{Name: "other", Schema: "archive", Columns: []Column{col("id", "INT8", true, "")}})
	pack, err := Build(tables, Request{Schema: "public", TokenBudget: 10000})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	for _, s := range pack.Tables {
		if s.Schema != "public" {
			t.Fatalf("schema filter leaked %q", s.Schema)
		}
	}
	pack2, err := Build(tables, Request{Tables: []string{"users"}, TokenBudget: 10000})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(pack2.Tables) != 1 || pack2.Tables[0].Name != "users" {
		t.Fatalf("table filter failed: %v", tableNames(pack2))
	}
}

// TestBuildPriorityOverride 验证调用方可覆盖优先级。
func TestBuildPriorityOverride(t *testing.T) {
	pack, err := Build(sampleTables(), Request{
		TokenBudget:      20,
		PriorityOverride: map[string]Priority{"audit_log": PriorityCore},
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	// audit_log 被提升为核心，与 users 同级，按名称排序 audit_log 在前。
	if len(pack.Tables) == 0 {
		t.Fatal("expected at least one table")
	}
	if pack.Tables[0].Name != "audit_log" {
		t.Fatalf("override not honored: first kept table is %q", pack.Tables[0].Name)
	}
}

// TestBuildEmptyResultWhenBudgetTooSmall 验证连一张表都放不下时返回空包 + 说明。
func TestBuildEmptyResultWhenBudgetTooSmall(t *testing.T) {
	pack, err := Build(sampleTables(), Request{TokenBudget: 1})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	if len(pack.Tables) != 0 {
		t.Fatalf("want empty pack, got %v", tableNames(pack))
	}
	if len(pack.Truncations) == 0 {
		t.Fatal("empty pack must explain why it is empty")
	}
	if pack.EstimatedTokens != 0 {
		t.Fatalf("empty pack must report 0 tokens, got %d", pack.EstimatedTokens)
	}
}

func tableNames(p Pack) []string {
	out := make([]string, 0, len(p.Tables))
	for _, t := range p.Tables {
		out = append(out, t.Name)
	}
	return out
}

func colNames(cols []Column) string {
	names := make([]string, 0, len(cols))
	for _, c := range cols {
		names = append(names, c.Name)
	}
	return strings.Join(names, ",")
}
