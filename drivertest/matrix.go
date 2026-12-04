package drivertest

// 驱动矩阵 rig 的入口与 skip 理由清单（v3 #5）。
//
// 这个文件只做两件事：
//  1. 从环境变量读出各引擎的连接串，决定「这次跑哪些引擎」；
//  2. 对不能跑/不该跑的引擎给出**书面的** skip 理由。
//
// 第 2 点是这个 rig 的核心价值。此前 live 测试是 env-gated skip，缺环境变量
// 就静默跳过——报告里看不出「这个驱动从来没被测过」。现在每个跳过都必须
// 说明原因，且理由清单本身有测试守着（TestSkipReasonsCoverAllKinds），
// 新增引擎时忘了写理由会红。

import (
	"os"
	"sort"
	"strings"

	"github.com/Ben-guanzhi/dbcore"
)

// Env 常量：矩阵 rig 用这些变量把连接信息传给测试。
const (
	EnvPostgres   = "POLYDB_MATRIX_POSTGRES"
	EnvMySQL      = "POLYDB_MATRIX_MYSQL"
	EnvRedis      = "POLYDB_MATRIX_REDIS"
	EnvClickHouse = "POLYDB_MATRIX_CLICKHOUSE"
	EnvTrino      = "POLYDB_MATRIX_TRINO"
	EnvMSSQL      = "POLYDB_MATRIX_MSSQL"
	EnvOracle     = "POLYDB_MATRIX_ORACLE"
	EnvDM         = "POLYDB_MATRIX_DM"
	EnvMongo      = "POLYDB_MATRIX_MONGO"
	EnvDuckDB     = "POLYDB_MATRIX_DUCKDB"
	EnvSQLite     = "POLYDB_MATRIX_SQLITE"
)

// SkipReason 说明某个引擎在矩阵 rig 里为什么没跑。
//
// 字段刻意分开：Reason 是给人看的一句话，Kind 让测试能机械校验覆盖率。
type SkipReason struct {
	Kind   dbcore.DatabaseKind
	Reason string
	// Containerizable 表示这个引擎**理论上**能容器化，只是当前没做。
	// false 表示它本质上不适合容器化（如需要外部 DSN 的 oracledsn）。
	Containerizable bool
}

// skipReasons 是全部「不跑」的书面理由。
//
// 维护规则：新增引擎必须在这里出现（跑或写明为何不跑），
// TestSkipReasonsCoverAllKinds 会检查覆盖。
var skipReasons = []SkipReason{
	{
		Kind:            dbcore.KindDM,
		Reason:          "DM8 官方镜像需要厂商授权下载，无法在公开 CI 拉取；需自建镜像并以 POLYDB_MATRIX_DM 注入连接串",
		Containerizable: false,
	},
	{
		Kind:            dbcore.KindMongo,
		Reason:          "Mongo 是文档数据库，drivertest 的 SQL 契约套件不适用；其 KV/文档面另有专项测试",
		Containerizable: true,
	},
}

// SkipReasonFor 返回某引擎的 skip 理由；第二个返回值表示是否登记过。
func SkipReasonFor(kind dbcore.DatabaseKind) (string, bool) {
	for _, s := range skipReasons {
		if s.Kind == kind {
			return s.Reason, true
		}
	}
	return "", false
}

// SkipReasons 返回全部登记的理由（按引擎名排序，便于稳定输出）。
func SkipReasons() []SkipReason {
	out := make([]SkipReason, len(skipReasons))
	copy(out, skipReasons)
	sort.Slice(out, func(i, j int) bool { return out[i].Kind < out[j].Kind })
	return out
}

// MatrixEndpoint 是一个可在矩阵 rig 里跑的引擎及其连接串来源。
type MatrixEndpoint struct {
	Kind dbcore.DatabaseKind
	Env  string
}

// matrixEndpoints 是矩阵 rig 支持的引擎（能容器化且契约套件适用）。
//
// sqlite 与 duckdb 不在这里：它们不需要容器，直接作为常规单测跑，
// 放进矩阵反而会让 nightly 的失败归因变模糊。
var matrixEndpoints = []MatrixEndpoint{
	{dbcore.KindPostgres, EnvPostgres},
	{dbcore.KindMySQL, EnvMySQL},
	{dbcore.KindRedis, EnvRedis},
	{dbcore.KindClickHouse, EnvClickHouse},
	{dbcore.KindTrino, EnvTrino},
	{dbcore.KindMSSQL, EnvMSSQL},
	{dbcore.KindOracle, EnvOracle},
}

// MatrixEndpoints 返回全部矩阵端点。
func MatrixEndpoints() []MatrixEndpoint {
	out := make([]MatrixEndpoint, len(matrixEndpoints))
	copy(out, matrixEndpoints)
	return out
}

// Configured 返回当前环境里**已配置连接串**的端点。
//
// 空字符串与未设置等价：CI 里 `docker compose up` 失败时变量会是空的，
// 那种情况应当跳过而不是拿空串去拨号（后者会产出一堆误导性的连接错误）。
func Configured() []MatrixEndpoint {
	var out []MatrixEndpoint
	for _, ep := range matrixEndpoints {
		if strings.TrimSpace(os.Getenv(ep.Env)) != "" {
			out = append(out, ep)
		}
	}
	return out
}

// Unconfigured 返回当前环境里**没有**连接串的端点及其说明。
func Unconfigured() []MatrixEndpoint {
	var out []MatrixEndpoint
	for _, ep := range matrixEndpoints {
		if strings.TrimSpace(os.Getenv(ep.Env)) == "" {
			out = append(out, ep)
		}
	}
	return out
}
