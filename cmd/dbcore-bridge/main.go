// Command dbcore-bridge is the kernel capability sidecar: a newline-JSON
// plugin process (plugindriver protocol) that exposes the kernel's
// non-SQL-catalog capabilities — data generation, row transfer and server
// session management — as console actions, so a non-Go host (sqlgpui's Rust
// workbench) can share them without a language binding.
//
// 设计（§360 决策 B 最小版）：
//   - 无状态：每个 RunAction 自带连接参数（DSN），sidecar 现场拨号、执行、
//     关闭。连接不复用——Rust 宿主的 sqlx 池仍是数据的常驻通道，sidecar
//     只承载「内核逻辑」这一段。
//   - 凭据走 stdin 协议（同机进程，与 TableProGo 插件同级安全面），不进 argv。
//   - 能力随内核增长：sidecar 升级 = Rust 宿主免费获得新版本的能力。
package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	// 各引擎包 import 即注册工厂（sidecar 支持全部内置引擎的拨号）。
	_ "github.com/Ben-guanzhi/dbcore/dm"
	_ "github.com/Ben-guanzhi/dbcore/mssql"
	_ "github.com/Ben-guanzhi/dbcore/mysql"
	_ "github.com/Ben-guanzhi/dbcore/oracle"
	_ "github.com/Ben-guanzhi/dbcore/postgres"
	_ "github.com/Ben-guanzhi/dbcore/sqlite"

	"github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/dbcore/plugindriver"
)

const sidecarVersion = "0.2.0"

// bridgeBanner 是 sidecar 的握手自证：在共享 banner（plugindriver）之上
// 增加可选 binarySha256——启动时对自身可执行文件取哈希并随 banner 上送，
// Rust 宿主（sqlgpui）拿它与磁盘上的文件哈希比对（P7 attestation）。
// 加性 JSON 字段，旧宿主解析不受影响。
type bridgeBanner struct {
	plugindriver.Banner
	BinarySha256 string `json:"binarySha256,omitempty"`
}

// fileSHA256 返回文件内容的 sha256 十六进制摘要。
func fileSHA256(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

func main() {
	out := bufio.NewWriter(os.Stdout)
	banner := bridgeBanner{
		Banner: plugindriver.Banner{
			Proto:         plugindriver.ProtocolName,
			Version:       plugindriver.ProtocolVersion,
			Kind:          "dbcore-bridge",
			Name:          "内核能力桥接 sidecar",
			PluginVersion: sidecarVersion, // v1 §4：插件版本随 banner 发布
		},
	}
	// 自证失败（极端环境读不到自身文件）只省略字段，不拦启动——
	// 宿主侧按 fail-closed 处理缺字段，降级到直连路径。
	if exe, err := os.Executable(); err == nil {
		if sum, err := fileSHA256(exe); err == nil {
			banner.BinarySha256 = sum
		}
	}
	raw, _ := json.Marshal(banner)
	fmt.Fprintf(out, "%s\n", raw)
	out.Flush()

	in := bufio.NewReader(os.Stdin)
	for {
		line, err := in.ReadBytes('\n')
		if len(line) > 0 {
			var req plugindriver.Request
			if json.Unmarshal(line, &req) == nil {
				resp := handle(req)
				resp.ID = req.ID
				b, _ := json.Marshal(resp)
				fmt.Fprintf(out, "%s\n", b)
				out.Flush()
			}
		}
		if err != nil {
			return
		}
	}
}

// bridgeActions 是 sidecar 声明的能力清单（ListActions 返回）。
func bridgeActions() []plugindriver.ConnAction {
	return []plugindriver.ConnAction{
		{
			ID:     "transfer",
			Title:  "整表数据传输",
			Group:  "内核能力",
			Danger: true,
			Params: []plugindriver.ConnActionParam{
				{Name: "src_kind", Label: "源引擎", Required: true},
				{Name: "src_file", Label: "源文件（SQLite）"},
				{Name: "src_host", Label: "源主机"},
				{Name: "src_port", Label: "源端口", Kind: "number"},
				{Name: "src_user", Label: "源用户"},
				{Name: "src_password", Label: "源密码"},
				{Name: "src_database", Label: "源库"},
				{Name: "dst_kind", Label: "目标引擎", Required: true},
				{Name: "dst_file", Label: "目标文件（SQLite）"},
				{Name: "dst_host", Label: "目标主机"},
				{Name: "dst_port", Label: "目标端口", Kind: "number"},
				{Name: "dst_user", Label: "目标用户"},
				{Name: "dst_password", Label: "目标密码"},
				{Name: "dst_database", Label: "目标库"},
				{Name: "table", Label: "表名", Required: true},
				{Name: "batch", Label: "每批行数", Kind: "number", Default: "200"},
			},
		},
		{
			ID:    "sessions",
			Title: "服务器会话列表",
			Group: "内核能力",
			Params: []plugindriver.ConnActionParam{
				{Name: "kind", Label: "引擎", Required: true, Options: []string{"mysql", "postgres", "mssql", "sqlite", "oracle", "dm"}},
				{Name: "host", Label: "主机", Required: true},
				{Name: "port", Label: "端口", Kind: "number"},
				{Name: "user", Label: "用户"},
				{Name: "password", Label: "密码"},
				{Name: "database", Label: "数据库"},
			},
		},
		{
			ID:     "kill",
			Title:  "终止服务器会话",
			Group:  "内核能力",
			Danger: true,
			Params: []plugindriver.ConnActionParam{
				{Name: "kind", Label: "引擎", Required: true},
				{Name: "host", Label: "主机", Required: true},
				{Name: "port", Label: "端口", Kind: "number"},
				{Name: "user", Label: "用户"},
				{Name: "password", Label: "密码"},
				{Name: "database", Label: "数据库"},
				{Name: "pid", Label: "会话 ID", Required: true},
			},
		},
		{
			ID:    "datagen",
			Title: "生成测试数据",
			Group: "内核能力",
			Params: []plugindriver.ConnActionParam{
				{Name: "kind", Label: "引擎", Required: true, Options: []string{"mysql", "postgres", "mssql", "sqlite", "oracle", "dm"}},
				{Name: "host", Label: "主机", Required: true},
				{Name: "port", Label: "端口", Kind: "number"},
				{Name: "user", Label: "用户"},
				{Name: "password", Label: "密码"},
				{Name: "database", Label: "数据库"},
				{Name: "table", Label: "表名", Required: true},
				{Name: "rows", Label: "行数", Kind: "number", Default: "10"},
				{Name: "seed", Label: "种子", Kind: "number", Default: "0"},
			},
		},
	}
}

// openDriver 按结构化连接参数拨号（内核工厂表——引擎包已 import 注册）。
func openDriver(ctx context.Context, args map[string]any) (dbcore.SQLDriver, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	port := 0
	if p := argInt(args, "port", 0); p > 0 {
		port = int(p)
	}
	spec := dbcore.ConnSpec{
		Kind:     dbcore.DatabaseKind(argString(args, "kind")),
		Host:     argString(args, "host"),
		Port:     port,
		User:     argString(args, "user"),
		Password: argString(args, "password"),
		Database: argString(args, "database"),
	}
	// SQLite 是文件型引擎：连接参数里没有 host/user，path 就是库本身。
	if spec.Kind == dbcore.KindSQLite {
		if f := argString(args, "file"); f != "" {
			spec.File = f
		} else {
			spec.File = spec.Database
		}
		spec.Database = ""
	}
	drv, err := dbcore.Open(ctx, spec, dbcore.PoolConfig{MaxOpen: 1})
	if err != nil {
		return nil, err
	}
	sqlDrv, ok := drv.AsSQL()
	if !ok {
		drv.Close()
		return nil, fmt.Errorf("引擎 %s 不提供 SQL 面（KV 引擎不支持本能力）", spec.Kind)
	}
	return sqlDrv, nil
}

// handle 分发请求：v1 永久方法（ping/close/execute）+ 声明式动作方法。
//
// v1 §3 启动握手要求 ping 回 Pong 方法列表；§6 要求 ping/close/execute 永久可用。
// 未声明的方法必须回 ERR_NOT_SUPPORTED（§3），不能是裸字符串错误——宿主据此降级。
func handle(req plugindriver.Request) plugindriver.Response {
	// v4 #5: additive capability methods first; unknown methods fall through
	// to the v1 switch below and still answer ERR_NOT_SUPPORTED.
	if resp, handled := handleCapability(req); handled {
		return resp
	}
	switch req.Method {
	case v1MethodPing:
		// 能力协商：返回方法清单，宿主据此裁剪能力面。
		return plugindriver.Response{Result: mustJSON(pongPayload{Methods: supportedMethods()})}
	case v1MethodClose:
		// sidecar 无状态，没有连接要关；返回空结果即合规。
		return plugindriver.Response{Result: json.RawMessage(`{}`)}
	case v1MethodExecute:
		return execute(req)
	case plugindriver.MethodConnListActions:
		return plugindriver.Response{Result: mustJSON(bridgeActions())}
	case plugindriver.MethodConnRunAction:
		return runAction(req)
	}
	return plugindriver.Response{
		Error: "unsupported method: " + req.Method,
		Code:  v1ErrNotSupported,
	}
}

// execute 是 v1 唯一的执行口：从 params 取连接参数 + sql，现场拨号、执行、关闭。
// sidecar 无状态（设计如此），所以每次 execute 自带连接信息，与 RunAction 同形。
//
// 这是 v1 二进制门禁的硬性要求（caps 必须含 execute）；借内核的 openDriver 与
// ConnQueryResult，不复制执行语义，也不引入任何 L2 依赖。
func execute(req plugindriver.Request) plugindriver.Response {
	// execute 把连接字段与 sql 平铺在 params 顶层（与 RunAction 的连接参数同形）。
	var args map[string]any
	if err := json.Unmarshal(req.Params, &args); err != nil {
		return plugindriver.Response{Error: "invalid execute params: " + err.Error(), Code: v1ErrInvalidArgument}
	}
	sqlText := argString(args, "sql")
	if strings.TrimSpace(sqlText) == "" {
		return plugindriver.Response{Error: "sql is required", Code: v1ErrInvalidArgument}
	}
	if argString(args, "kind") == "" {
		return plugindriver.Response{Error: "kind is required", Code: v1ErrInvalidArgument}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	drv, err := openDriver(ctx, args)
	if err != nil {
		return plugindriver.Response{Error: "拨号失败: " + err.Error(), Code: v1ErrConnection}
	}
	defer drv.Close()
	qr, err := drv.Execute(ctx, sqlText)
	if err != nil {
		return plugindriver.Response{Error: "execute failed: " + err.Error(), Code: v1ErrInternal}
	}
	cols := make([]plugindriver.ConnColumn, 0, len(qr.Columns))
	for _, c := range qr.Columns {
		cols = append(cols, plugindriver.ConnColumn{Name: c.Name})
	}
	rows := make([][]any, 0, len(qr.Rows))
	for _, row := range qr.Rows {
		cells := make([]any, 0, len(row))
		for _, cell := range row {
			cells = append(cells, dbValueAny(cell))
		}
		rows = append(rows, cells)
	}
	return plugindriver.Response{Result: mustJSON(&plugindriver.ConnQueryResult{Columns: cols, Rows: rows})}
}

// dbValueAny maps one kernel cell to a JSON-friendly scalar for the wire result.
func dbValueAny(v dbcore.Value) any {
	switch v.Kind {
	case dbcore.ValNull:
		return nil
	case dbcore.ValInt:
		return v.I
	case dbcore.ValFloat:
		return v.F
	case dbcore.ValBool:
		return v.Bool
	case dbcore.ValText, dbcore.ValDecimal:
		return v.S
	case dbcore.ValTime:
		return v.T.Format(time.RFC3339Nano)
	case dbcore.ValBlob:
		return fmt.Sprintf("<blob %d bytes>", len(v.B))
	default:
		return v.String()
	}
}

// runAction 执行一个能力：解析参数 → 拨号 → 调内核 → 结果作为网格返回。
func runAction(req plugindriver.Request) plugindriver.Response {
	var p plugindriver.ConnRunActionParams
	if err := json.Unmarshal(mustJSON(req.Params), &p); err != nil {
		return plugindriver.Response{Error: err.Error(), Code: v1ErrInvalidArgument}
	}
	// transfer 用源/目标两套连接参数（src_/dst_ 前缀），不经外层的单连接
	// kind 检查与拨号。
	if p.Action == "transfer" {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		return actionTransfer(ctx, p.Args)
	}
	if argString(p.Args, "kind") == "" {
		return plugindriver.Response{Error: "缺少 kind 参数（mysql/postgres/mssql/sqlite/oracle/dm）", Code: v1ErrInvalidArgument}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	// （transfer 已在上方特判分发。）
	drv, err := openDriver(ctx, p.Args)
	if err != nil {
		return plugindriver.Response{Error: "拨号失败: " + err.Error(), Code: v1ErrConnection}
	}
	defer drv.Close()

	switch p.Action {
	case "datagen":
		return actionDataGen(ctx, drv, p.Args)
	case "sessions":
		return actionSessions(ctx, drv)
	case "kill":
		return actionKill(ctx, drv, p.Args)
	default:
		return plugindriver.Response{Error: "unknown action: " + p.Action, Code: v1ErrNotSupported}
	}
}

// actionDataGen 用内核 GenerateInserts 造数并写回同一连接的表。
func actionDataGen(ctx context.Context, drv dbcore.SQLDriver, args map[string]any) plugindriver.Response {
	table := argString(args, "table")
	if table == "" {
		return plugindriver.Response{Error: "缺少 table 参数", Code: v1ErrInvalidArgument}
	}
	rows := int(argInt(args, "rows", 10))
	seed := uint64(argInt(args, "seed", 0))
	cols, err := drv.ListColumns(ctx, "", table)
	if err != nil {
		return plugindriver.Response{Error: "读取列失败: " + err.Error(), Code: v1ErrInternal}
	}
	stmts := dbcore.GenerateInserts(cols, dbcore.GenOptions{
		Rows: rows, Seed: seed, Table: table, SkipPrimaryKey: true,
	})
	executed := 0
	for _, stmt := range stmts {
		if _, err := drv.Execute(ctx, stmt); err != nil {
			return plugindriver.Response{Error: fmt.Sprintf("第 %d 条失败: %v（已执行 %d 条）", executed+1, err, executed)}
		}
		executed++
	}
	return plugindriver.Response{Result: mustJSON(&plugindriver.ConnQueryResult{
		Columns: []plugindriver.ConnColumn{{Name: "inserted"}, {Name: "table"}, {Name: "seed"}},
		Rows:    [][]any{{executed, table, seed}},
	})}
}

// actionSessions 列出活动会话（ProcessLister 能力；SQLite 无此能力——
// 能力断言失败返回明确信息）。
// actionTransfer 用内核 TransferTable 把源表数据搬到目标同名表：
// 源/目标各拨一个连接（sidecar 无状态——连接生命周期就在这次 action 里）。
func actionTransfer(ctx context.Context, args map[string]any) plugindriver.Response {
	table := argString(args, "table")
	if table == "" {
		return plugindriver.Response{Error: "缺少 table 参数", Code: v1ErrInvalidArgument}
	}
	srcArgs := prefixedArgs(args, "src_")
	dstArgs := prefixedArgs(args, "dst_")
	if argString(srcArgs, "kind") == "" || argString(dstArgs, "kind") == "" {
		return plugindriver.Response{Error: "缺少 src_kind / dst_kind 参数", Code: v1ErrInvalidArgument}
	}
	src, err := openDriver(ctx, srcArgs)
	if err != nil {
		return plugindriver.Response{Error: "源连接失败: " + err.Error(), Code: v1ErrConnection}
	}
	defer src.Close()
	dst, err := openDriver(ctx, dstArgs)
	if err != nil {
		return plugindriver.Response{Error: "目标连接失败: " + err.Error(), Code: v1ErrConnection}
	}
	defer dst.Close()

	batch := int(argInt(args, "batch", 0))
	transferred, err := dbcore.TransferTable(ctx, src, dst,
		dbcore.TransferSpec{Table: table, BatchSize: batch}, nil)
	if err != nil {
		return plugindriver.Response{Error: fmt.Sprintf("传输中止（已传 %d 行）: %v", transferred, err)}
	}
	return plugindriver.Response{Result: mustJSON(&plugindriver.ConnQueryResult{
		Columns: []plugindriver.ConnColumn{{Name: "transferred"}, {Name: "table"}},
		Rows:    [][]any{{transferred, table}},
	})}
}

// prefixedArgs 抽出带前缀的参数子集（去掉前缀），供第二组连接参数复用
// openDriver 的同一套解析。
func prefixedArgs(args map[string]any, prefix string) map[string]any {
	out := map[string]any{}
	for k, v := range args {
		if strings.HasPrefix(k, prefix) {
			out[strings.TrimPrefix(k, prefix)] = v
		}
	}
	return out
}

func actionSessions(ctx context.Context, drv dbcore.SQLDriver) plugindriver.Response {
	pl, ok := dbcore.AsProcessLister(drv)
	if !ok {
		return plugindriver.Response{Error: "该引擎不支持会话管理（ProcessLister 未实现）", Code: v1ErrNotSupported}
	}
	procs, err := pl.Processes(ctx)
	if err != nil {
		return plugindriver.Response{Error: err.Error()}
	}
	cols := []plugindriver.ConnColumn{
		{Name: "id"}, {Name: "user"}, {Name: "client"}, {Name: "db"},
		{Name: "state"}, {Name: "command"}, {Name: "time"},
	}
	var rows [][]any
	for _, pr := range procs {
		rows = append(rows, []any{pr.ID, pr.User, pr.Client, pr.DB, pr.State, pr.Command, pr.Time})
	}
	return plugindriver.Response{Result: mustJSON(&plugindriver.ConnQueryResult{
		Columns: cols, Rows: rows,
	})}
}

// actionKill 终止一个会话：内核对「杀自己」返回错误（客户端无需自判）。
func actionKill(ctx context.Context, drv dbcore.SQLDriver, args map[string]any) plugindriver.Response {
	pl, ok := dbcore.AsProcessLister(drv)
	if !ok {
		return plugindriver.Response{Error: "该引擎不支持会话管理（ProcessLister 未实现）", Code: v1ErrNotSupported}
	}
	pid := argString(args, "pid")
	if pid == "" {
		return plugindriver.Response{Error: "缺少 pid 参数", Code: v1ErrInvalidArgument}
	}
	if err := pl.KillProcess(ctx, pid); err != nil {
		return plugindriver.Response{Error: err.Error()}
	}
	return plugindriver.Response{Result: mustJSON(&plugindriver.ConnQueryResult{
		Columns: []plugindriver.ConnColumn{{Name: "killed"}},
		Rows:    [][]any{{pid}},
	})}
}

// ---- 小工具 ----

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func argString(args map[string]any, key string) string {
	if v, ok := args[key].(string); ok {
		return v
	}
	return ""
}

func argInt(args map[string]any, key string, def int64) int64 {
	if v, ok := args[key].(float64); ok {
		return int64(v)
	}
	return def
}
