package drivertest

import (
	"strings"
	"testing"

	"github.com/Ben-guanzhi/dbcore"
)

// allKinds 是契约套件应当覆盖的全部引擎。
//
// 新增引擎时**必须**在这里补一行——否则 TestSkipReasonsCoverAllKinds 会
// 因为「矩阵里没跑、skip 理由里也没写」而红。这正是这个测试存在的意义：
// 让「某个驱动从来没被验证过」变成一件必须显式面对的事，而不是默认状态。
var allKinds = []dbcore.DatabaseKind{
	dbcore.KindPostgres,
	dbcore.KindMySQL,
	dbcore.KindRedis,
	dbcore.KindClickHouse,
	dbcore.KindTrino,
	dbcore.KindMSSQL,
	dbcore.KindOracle,
	dbcore.KindDM,
	dbcore.KindMongo,
	dbcore.KindDuckDB,
	dbcore.KindSQLite,
}

// TestSkipReasonsCoverAllKinds 验证每个引擎要么在矩阵里能跑，要么有书面理由。
//
// 这是 v3 #5 的验收核心：不能容器化的驱动必须出**理由清单**，而不是默默
// 不测。缺一条就红。
func TestSkipReasonsCoverAllKinds(t *testing.T) {
	inMatrix := map[dbcore.DatabaseKind]bool{}
	for _, ep := range MatrixEndpoints() {
		inMatrix[ep.Kind] = true
	}
	// 非容器引擎（不需要容器，常规单测已覆盖）。
	nonContainer := map[dbcore.DatabaseKind]bool{
		dbcore.KindSQLite: true,
		dbcore.KindDuckDB: true,
	}
	for _, kind := range allKinds {
		if inMatrix[kind] || nonContainer[kind] {
			continue
		}
		reason, ok := SkipReasonFor(kind)
		if !ok {
			t.Errorf("%s: 既不在矩阵 rig 里、也没有 skip 理由——不能容器化的驱动必须出理由清单", kind)
			continue
		}
		if strings.TrimSpace(reason) == "" {
			t.Errorf("%s: skip 理由是空字符串", kind)
		}
	}
}

// TestSkipReasonsAreNotStale 验证理由清单里没有已经进了矩阵的引擎。
//
// 反过来的漂移同样有害：一个引擎已经能在矩阵里跑，却还挂着「不可容器化」
// 的理由，会让报告长期低估覆盖度。
func TestSkipReasonsAreNotStale(t *testing.T) {
	inMatrix := map[dbcore.DatabaseKind]bool{}
	for _, ep := range MatrixEndpoints() {
		inMatrix[ep.Kind] = true
	}
	for _, s := range SkipReasons() {
		if inMatrix[s.Kind] {
			t.Errorf("%s: 已在矩阵 rig 里，却仍登记为 skip——理由清单过期了", s.Kind)
		}
	}
}

// TestConfiguredRespectsEmptyEnv 验证空字符串等价于未配置。
//
// CI 里 `docker compose up` 失败时变量会是空的；拿空串去拨号会产出一堆
// 误导性的连接错误，掩盖真正的「容器没起来」。
func TestConfiguredRespectsEmptyEnv(t *testing.T) {
	for _, ep := range MatrixEndpoints() {
		t.Setenv(ep.Env, "")
	}
	if got := Configured(); len(got) != 0 {
		t.Fatalf("empty env must count as unconfigured, got %d configured", len(got))
	}
	if got := Unconfigured(); len(got) != len(MatrixEndpoints()) {
		t.Fatalf("want all %d unconfigured, got %d", len(MatrixEndpoints()), len(got))
	}

	// 只设一个，确认它单独生效。
	first := MatrixEndpoints()[0]
	t.Setenv(first.Env, "postgres://polydb:polydb@127.0.0.1:55432/polydb_test")
	got := Configured()
	if len(got) != 1 || got[0].Kind != first.Kind {
		t.Fatalf("want exactly %s configured, got %v", first.Kind, got)
	}
}

// TestMatrixEndpointsAreDistinct 验证矩阵里没有重复引擎或重复环境变量。
func TestMatrixEndpointsAreDistinct(t *testing.T) {
	seenKind := map[dbcore.DatabaseKind]bool{}
	seenEnv := map[string]bool{}
	for _, ep := range MatrixEndpoints() {
		if seenKind[ep.Kind] {
			t.Errorf("duplicate kind in matrix: %s", ep.Kind)
		}
		if seenEnv[ep.Env] {
			t.Errorf("duplicate env in matrix: %s", ep.Env)
		}
		seenKind[ep.Kind] = true
		seenEnv[ep.Env] = true
	}
}

// TestTierClassification 钉死 v4 #6 的分级策略：
//   - smoke 只含内存驱动（PR 秒级，无容器）；
//   - full = 可容器化矩阵端点（nightly）；
//   - exotic = 低频/授权镜像引擎（weekly，带成本报告）；
//   - smoke 与 full/exotic 不重叠；exotic 是「full 的低频子集（Oracle/Trino）
//   - 授权镜像驱动（DM）」——Oracle/Trino 在 nightly 已跑，weekly 再带成本
//     报告补跑；DM 只能外部授权，故不在 full 里。这符合 v4 §五「exotic 覆盖
//     频率下降有 weekly 报告兜底」。
func TestTierClassification(t *testing.T) {
	smoke := TierKinds(TierSmoke)
	full := TierKinds(TierFull)
	exotic := TierKinds(TierExotic)
	if len(smoke) == 0 || len(full) == 0 || len(exotic) == 0 {
		t.Fatalf("empty tier: smoke=%v full=%v exotic=%v", smoke, full, exotic)
	}

	fullSet := map[dbcore.DatabaseKind]bool{}
	for _, k := range full {
		fullSet[k] = true
	}
	// smoke 必须只含内存驱动，且不得与 full 重叠。
	for _, k := range smoke {
		if k != dbcore.KindSQLite && k != dbcore.KindDuckDB {
			t.Errorf("%s is not an in-memory driver; smoke tier must stay container-free", k)
		}
		if fullSet[k] {
			t.Errorf("%s appears in both smoke and full tiers", k)
		}
	}
	// exotic 的成员必须要么在 full 里（低频补跑），要么有书面 skip 理由
	// （DM：授权镜像拿不到，只能如实登记理由）。
	for _, k := range exotic {
		if fullSet[k] {
			continue
		}
		if _, ok := SkipReasonFor(k); !ok {
			t.Errorf("exotic member %s is neither in full tier nor has a skip reason", k)
		}
	}
	// exotic 成员必须属于 allKinds（防止新增引擎时忘记分级）。
	known := map[dbcore.DatabaseKind]bool{}
	for _, k := range allKinds {
		known[k] = true
	}
	for _, k := range exotic {
		if !known[k] {
			t.Errorf("exotic tier contains unknown kind %s", k)
		}
	}
	if got := AllTiers(); len(got) != 3 || got[0] != TierSmoke || got[1] != TierFull || got[2] != TierExotic {
		t.Errorf("unexpected AllTiers order: %v", got)
	}
}

// TestRuntimeDSNEnvMatchesLiveTests 验证矩阵环境变量映射到 live 测试真正读取
// 的变量名。v3 的 nightly workflow 只导出 POLYDB_MATRIX_*，而 live 测试读
// DBCORE_TEST_*_DSN，导致容器起来了却全 skip——这张表防止该缺口回归。
func TestRuntimeDSNEnvMatchesLiveTests(t *testing.T) {
	want := map[dbcore.DatabaseKind]string{
		dbcore.KindPostgres:   "DBCORE_TEST_PG_DSN",
		dbcore.KindMySQL:      "DBCORE_TEST_MYSQL_DSN",
		dbcore.KindClickHouse: "DBCORE_TEST_CLICKHOUSE_DSN",
		dbcore.KindTrino:      "DBCORE_TEST_TRINO_DSN",
		dbcore.KindMSSQL:      "DBCORE_TEST_MSSQL_DSN",
		dbcore.KindOracle:     "DBCORE_TEST_ORACLE_DSN",
		dbcore.KindDM:         "DBCORE_TEST_DM_DSN",
	}
	for kind, env := range want {
		got, ok := RuntimeDSNEnv(kind)
		if !ok || got != env {
			t.Errorf("RuntimeDSNEnv(%s) = %q, %v; want %q, true", kind, got, ok, env)
		}
	}
	// Redis 用 miniredis，不应声明外部 DSN 变量。
	if env, ok := RuntimeDSNEnv(dbcore.KindRedis); ok || env != "" {
		t.Errorf("Redis uses miniredis; RuntimeDSNEnv must not claim an external DSN, got %q, %v", env, ok)
	}
}
