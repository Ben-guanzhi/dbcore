// Package dbcore_test 里的这个文件把 "谁接入了共享内核、接到什么程度" 变成可执行断言。
//
// 背景: WORKSPACE.md / DB-CORE-CONTRACT.md 曾声称 fynequery 的目录读取"走
// dbcore.SQLDriver"、polydb "已消费 dbcore", 而代码里 SQLDriver 引用为 0、
// polydb 只有 SQLite 真正接入。文档漂移无法被 CI 发现, 于是把声称写成测试:
// 代码或文档任何一方变化, 这里就会红, 维护者必须同时改文档与断言。
//
// 断言只读同工作区里的兄弟目录 (../TableProGo 等); 单独 clone dbcore 时自动跳过。
package dbcore_test

import (
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// consumerClaim 描述一个消费者当前被文档承诺的接入程度。
type consumerClaim struct {
	name string
	dir  string // 相对 dbcore 目录
	doc  string // 对应文档位置, 漂移时用于定位

	// requires 必须出现在消费者源码 import 列表里的路径。
	requires []string
	// requiresSymbols 必须出现在消费者源码里的标识符 (证明真的用了, 不只是 import)。
	requiresSymbols []string
	// forbids 尚不应出现的标识符。接入程度提升时, 请同时修改本断言与文档。
	forbids []string

	// dbcoreImportDirs 非空时, 断言"只有这些目录 import 根包 dbcore",
	// 用来固化诸如 "polydb 仅 SQLite 接入" 这类有限接入的现状。
	dbcoreImportDirs []string
}

var claims = []consumerClaim{
	{
		name: "TableProGo",
		dir:  "TableProGo",
		doc:  "WORKSPACE.md §2 TableProGo 行 / DB-CORE-CONTRACT.md §8.3-8.6",
		requires: []string{
			"github.com/Ben-guanzhi/dbcore",
			"github.com/Ben-guanzhi/dbcore/sqltext",
			// 2026-11-29 起 keyset 算法经 L2 host-sdk 间接消费（06661e2）：
			// TableProGo internal/paging 是 host-sdk 的薄适配，不再直接 import
			// dbcore/keyset。断言随之更新——内核消费事实仍在，只是多了一层平台服务。
			"github.com/Ben-guanzhi/host-sdk/paging",
			"github.com/Ben-guanzhi/dbcore/mysql",
			"github.com/Ben-guanzhi/dbcore/postgres",
			"github.com/Ben-guanzhi/dbcore/mssql",
			"github.com/Ben-guanzhi/dbcore/oracle",
			"github.com/Ben-guanzhi/dbcore/sqlite",
			"github.com/Ben-guanzhi/dbcore/redis",
		},
		// keyset = P1-7：表浏览键集分页算法上移内核，经 host-sdk/paging 间接消费
		//（适配层不得长出引擎知识）。
		requiresSymbols: []string{"dbcore.SQLDriver", "dbcore.SQLTxDriver", "hostpaging.Keys"},
	},
	{
		name: "fynequery",
		dir:  "fynequery",
		doc:  "WORKSPACE.md §2 fynequery 行 (冻结: 目录/索引/KV 只读消费 + 插件协议经内核 plugindriver; Session/DML/连接不再迁入内核 — INTEGRATION-PLAN P1-6)",
		requires: []string{
			"github.com/Ben-guanzhi/dbcore",
			"github.com/Ben-guanzhi/dbcore/sqltext",
			"github.com/Ben-guanzhi/dbcore/mysql",
			"github.com/Ben-guanzhi/dbcore/postgres",
			"github.com/Ben-guanzhi/dbcore/mssql",
			"github.com/Ben-guanzhi/dbcore/oracle",
			"github.com/Ben-guanzhi/dbcore/redis",
			"github.com/Ben-guanzhi/dbcore/plugindriver",
		},
		// fynequery 的接入深度已定格 (P1-6 裁定, 对应 DECISION §2.5 "冻结为组件参考"):
		// 目录/索引经内核驱动只读消费, Redis 经 KVDriver, 方言字符串走 sqltext。
		// 插件协议 (NDJSON + banner) 已上游化进内核 plugindriver: fynequery 的
		// proto 是内核协议的类型别名视图, 线上 cell 用带标签结构体 (NULL 与空串
		// 不再同形)。
		// Session.Query/DML/连接生命周期不再迁入内核 —— 出现下列任一符号即说明
		// 冻结被打破, 请先更新 DECISION 再动代码。
		requiresSymbols: []string{"dbcore.IndexInfo", "plugindriver.ProtocolName"},
		forbids: []string{
			"dbcore.Open(",      // 连接生命周期迁内核的标志
			"dbcore.PoolConfig", // 连接池迁内核的标志
			"dbcore.TxManager",  // DML/事务迁内核的标志
		},
	},
	{
		name: "polydb",
		dir:  "polydb/go",
		doc:  "WORKSPACE.md §2 polydb 行 (实际: bridge 再导出 + 五引擎 Option B 原生契约化 + Redis KV 接内核 + appcore 事务注册表接 TxManager)",
		requires: []string{
			"github.com/Ben-guanzhi/dbcore",
			"github.com/Ben-guanzhi/dbcore/mysql",
			"github.com/Ben-guanzhi/dbcore/postgres",
			"github.com/Ben-guanzhi/dbcore/mssql",
			"github.com/Ben-guanzhi/dbcore/oracle",
			"github.com/Ben-guanzhi/dbcore/redis",
			"github.com/polydb/polydb/pkg/dbcore/bridge",
		},
		requiresSymbols: []string{"dbc.SQLTxDriver", "bridge.NewTxManager"},
		// 只有这些包的 import 列表会被检查 (见 dbcoreImportDirs)。Option B
		// (2026-10-24) 后五个 SQL 引擎的 *Conn 原生实现 dbc.SQLTxDriver (执行/
		// 事务/目录/DDL/浏览全委托内核驱动)，Redis 经 KVDriver 委托 (P1-5, 含
		// D5 续扫/结构化 RESP/流条目三个内核增值接口)；appcore 的事务注册表接
		// TxManager (经 ProtocolDriver.SQLTx 暴露的原生驱动)。protocol 面的表
		// 浏览分页仍是 polydb 自有实现 (见 polydb AGENTS.md 的边界声明)。
		dbcoreImportDirs: []string{
			"pkg/appcore", "pkg/dbcore/bridge", "pkg/dbsqlite",
			"pkg/dbmysql", "pkg/dbpostgres", "pkg/dbmssql", "pkg/dboracle",
			"pkg/dbredis",
		},
	},
	{
		name: "sqltui-main",
		dir:  "sqltui-main",
		doc:  "WORKSPACE.md §2 sqltui-main 行 (TUI 场景线: 连接/执行/目录/方言/KV 经内核; MSSQL 跨库目录与文件 loader 留在客户端)",
		requires: []string{
			"github.com/Ben-guanzhi/dbcore",
			"github.com/Ben-guanzhi/dbcore/sqltext",
			"github.com/Ben-guanzhi/dbcore/mysql",
			"github.com/Ben-guanzhi/dbcore/postgres",
			"github.com/Ben-guanzhi/dbcore/mssql",
			"github.com/Ben-guanzhi/dbcore/oracle",
			"github.com/Ben-guanzhi/dbcore/sqlite",
			"github.com/Ben-guanzhi/dbcore/redis",
		},
		// 2026-10-25 接入: 五个 SQL 引擎经 internal/db/core 适配器消费内核
		// (Open/Execute/ListXxx/sqltext 引用与限行), Redis 经 KVDriver
		// (ScanKeysEnriched/ExecCommandTyped/GetValue)。MSSQL 的跨库目录
		// (sys.databases / [db].dbo.[table]) 与 reader/ 文件 loader 留在
		// 客户端——内核尚无跨库目录能力, 文件 loader 按决策不进内核。
		// 事务 (TxManager) 与宽会话 (SessionCore) 不接入: TUI 用户手打
		// BEGIN/COMMIT, 不需要注册表式事务。
		requiresSymbols: []string{"dbcore.SQLDriver", "dbcore.Open(", "sqltext.QuoteIdent"},
		forbids: []string{
			"dbcore.TxManager",   // 事务管理迁内核的标志 (未接入)
			"dbcore.SessionCore", // 宽会话实现是内核驱动内部细节, 消费者不得引用
		},
		// 2026-11-18 接入: internal/ui/popup 引根包只为 ProcessLister/
		// ServerProcess 类型（:procs 会话面板的桥 internal/ui/procs.go）——
		// 能力消费仍走 internal/db/core 的适配器。
		dbcoreImportDirs: []string{
			"internal/db/core", "internal/db/mysqlbe", "internal/db/postgresbe",
			"internal/db/sqlserverbe", "internal/db/oraclebe", "internal/db/sqlitebe",
			"internal/db/redisbe", "internal/ui/popup", "internal/ui",
			// §328: internal/db 的 Backend.RunMulti 能力接入层直接引根包
			// （dbcore.AsMultiResult 检测驱动的多结果集能力）。
			"internal/db",
		},
	},
	{
		name: "db-dev",
		dir:  "db-dev",
		doc:  "WORKSPACE.md §2 db-dev 行 (2026-10-25 破例解冻: 仅 DSN 拼装收敛到内核 dbcoreX.DSN; 连接生命周期/应用级池/SSH/自定义 TLS 配置留客户端)",
		requires: []string{
			"github.com/Ben-guanzhi/dbcore",
			"github.com/Ben-guanzhi/dbcore/mysql",
			"github.com/Ben-guanzhi/dbcore/postgres",
			"github.com/Ben-guanzhi/dbcore/mssql",
			"github.com/Ben-guanzhi/dbcore/sqlite",
		},
		// 2026-10-25: db-dev (已归档, 只收安全/崩溃修复) 经用户裁定破例解冻, 仅把
		// "连接串拼装"这一处重复收敛到内核: 四个引擎的 DSN 改由 dbcoreX.DSN(ConnSpec)
		// 生成 (internal/db/kernelconn.go 的 Connection.ConnSpec + 各驱动 DSN 委托)。
		// 未迁入内核的边界 (出现即说明解冻被扩大, 请先更新 DECISION 再动代码):
		//   - 连接生命周期: DBHandle 需要 *sql.DB, 而 dbcore.Driver 不暴露底层 *sql.DB,
		//     故沿用"内核 DSN + 自有 sql.Open"(与 TableProGo/fynequery 同模式), 不走 dbcore.Open。
		//   - 应用级连接池 (引用计数/LRU/doomed)、SSH 隧道、MySQL 自定义 TLS 配置注册均留客户端。
		requiresSymbols: []string{"dbcore.ConnSpec", "dbcore.KindMySQL", "dbcoremysql.DSN("},
		forbids: []string{
			"dbcore.Open(",      // 连接生命周期迁内核的标志 (未迁: 需要 *sql.DB)
			"dbcore.PoolConfig", // 连接池旋钮迁内核的标志 (未迁: 应用级池留客户端)
			"dbcore.TxManager",  // 事务迁内核的标志 (未迁)
		},
		dbcoreImportDirs: []string{
			// "." 是根目录的 dictionary.go（数据字典导出）——用内核
			// ExportDictionary + NewFromDB 包装已开的 *sql.DB（只此一处，
			// 不扩展解冻边界：连接生命周期/池/隧道仍留客户端）。
			".",
			"internal/db", "internal/db/drivers/postgres",
			"internal/db/drivers/sqlite", "internal/db/drivers/sqlserver",
		},
	},
}

func TestConsumersKeepTheIntegrationTheyClaim(t *testing.T) {
	assertWorkspaceDocPointsHere(t)
	for _, c := range claims {
		c := c
		t.Run(c.name, func(t *testing.T) {
			root := filepath.Join("..", c.dir)
			if _, err := os.Stat(root); err != nil {
				t.Skipf("兄弟目录 %s 不存在 (单独 clone dbcore 时属正常): %v", root, err)
			}
			imports, sources, err := scanGo(root)
			if err != nil {
				t.Fatalf("scan %s: %v", root, err)
			}
			for _, want := range c.requires {
				if _, ok := imports[want]; !ok {
					t.Errorf("%s: 缺少必需 import %q (%s)\n文档声称的接入程度与代码不一致, 请同步更新 %s 或恢复代码",
						c.name, want, c.doc, c.doc)
				}
			}
			for _, sym := range c.requiresSymbols {
				if !strings.Contains(sources, sym) {
					t.Errorf("%s: 源码里找不到 %q (%s)", c.name, sym, c.doc)
				}
			}
			for _, sym := range c.forbids {
				if strings.Contains(sources, sym) {
					t.Errorf("%s: 出现 %q, 说明接入程度已提升; 请更新本断言并同步 %s", c.name, sym, c.doc)
				}
			}
			if len(c.dbcoreImportDirs) > 0 {
				got := dirsImportingDBCore(t, root)
				if !sameSet(got, c.dbcoreImportDirs) {
					t.Errorf("%s: import 根包 dbcore 的目录为 %v, 期望 %v (%s)",
						c.name, got, c.dbcoreImportDirs, c.doc)
				}
			}
			if err := requirePublishedDependency(root); err != nil {
				t.Errorf("%s: %v", c.name, err)
			}
		})
	}
}

// assertWorkspaceDocPointsHere 保证 WORKSPACE.md 仍然指向本断言文件:
// 文档若删掉这条指引, 读者就再也找不到"声称 vs 代码"的校验入口。
func assertWorkspaceDocPointsHere(t *testing.T) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "WORKSPACE.md"))
	if err != nil {
		t.Skipf("WORKSPACE.md 不可读 (单独 clone dbcore 时属正常): %v", err)
	}
	if !strings.Contains(string(b), "consumer_claims_test.go") {
		t.Errorf("WORKSPACE.md 未提及 consumer_claims_test.go: 接入程度声明失去了可执行校验入口")
	}
}

// scanGo 解析目录下所有 .go 文件的 import, 并返回拼接后的源码文本。
// 排除依赖目录与生成目录; 测试文件也算 (测试也会 import 内核)。
func scanGo(root string) (map[string]struct{}, string, error) {
	imports := map[string]struct{}{}
	var src strings.Builder
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", "vendor", "dist", "build", "target", ".git":
				if path != root {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		f, perr := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if perr != nil {
			return perr
		}
		for _, imp := range f.Imports {
			imports[strings.Trim(imp.Path.Value, `"`)] = struct{}{}
		}
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		src.Write(b)
		src.WriteByte('\n')
		return nil
	})
	return imports, src.String(), err
}

// dirsImportingDBCore 返回 (相对 root 的) 直接 import 根包 dbcore 的目录集合。
func dirsImportingDBCore(t *testing.T, root string) []string {
	t.Helper()
	const pkg = `"github.com/Ben-guanzhi/dbcore"`
	seen := map[string]struct{}{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "node_modules", "vendor", "dist", "build", "target", ".git":
				if path != root {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") {
			return nil
		}
		b, rerr := os.ReadFile(path)
		if rerr != nil {
			return rerr
		}
		if strings.Contains(string(b), pkg) {
			rel, _ := filepath.Rel(root, filepath.Dir(path))
			seen[filepath.ToSlash(rel)] = struct{}{}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	out := make([]string, 0, len(seen))
	for k := range seen {
		out = append(out, k)
	}
	return out
}

// requirePublishedDependency 校验消费者的 go.mod 依赖的是**已发布的版本化
// 内核**，而不是本地 replace。
//
// 波 100 续九之前内核声明的是占位路径 github.com/dbcore/dbcore，与托管地
// 不符，go get 永不成立，消费者只能靠 `replace ../dbcore` 在 CI 里克隆兄弟
// 目录。内核按真实路径发了 v0.2.0 之后，replace 反而成了缺陷：它让 CI 编译
// 的不是外人拿到的东西，也让 `go install` 不可能。所以断言从「必须有
// replace」翻转为「必须有带版本号的 require，且不得有 replace」。
func requirePublishedDependency(root string) error {
	b, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return err
	}
	src := string(b)

	if strings.Contains(src, "replace github.com/Ben-guanzhi/dbcore") {
		return fmt.Errorf("go.mod 仍用 `replace github.com/Ben-guanzhi/dbcore => ...`: 内核已发布 v0.2.0, " +
			"replace 会让 CI 编译的不是外人 clone 得到的东西")
	}

	// A real version looks like v0.2.0 / v1.2.3; the placeholder forms v0.0.0
	// and v0.0.0-00010101000000-000000000000 mean "unresolvable without replace".
	re := regexp.MustCompile(`github\.com/Ben-guanzhi/dbcore (v\d+\.\d+\.\d+(?:-[0-9A-Za-z.\-+]+)?)`)
	m := re.FindStringSubmatch(src)
	if m == nil {
		return fmt.Errorf("go.mod 缺少 `require github.com/Ben-guanzhi/dbcore vX.Y.Z`: 内核已发布, " +
			"应依赖版本化模块而不是占位版本")
	}
	if m[1] == "v0.0.0" || strings.Contains(m[1], "00010101000000") {
		return fmt.Errorf("go.mod 依赖的是占位版本 %s: 应改为已发布的真实 tag(如 v0.2.0)", m[1])
	}
	return nil
}

func sameSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	m := map[string]int{}
	for _, s := range a {
		m[s]++
	}
	for _, s := range b {
		m[s]--
	}
	for _, v := range m {
		if v != 0 {
			return false
		}
	}
	return true
}
