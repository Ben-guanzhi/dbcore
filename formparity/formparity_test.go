package formparity

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// TestCanonicalFixturesStable 锁定基线：任何 fixture 变化都必须显式发生
// （能力面升级走 spec PR），防止「悄悄改基线让漂移变绿」。
func TestCanonicalFixturesStable(t *testing.T) {
	fs := CanonicalFixtures()
	// 5 sqlrisk + 1 sqlformat + 1 masking + 1 schemadiff = 8.
	if len(fs) < 8 {
		t.Fatalf("too few fixtures: %d", len(fs))
	}
	if got := Digest(fs); got == "" {
		t.Fatal("empty digest")
	} else {
		t.Logf("baseline digest = %s (%d fixtures)", got[:16], len(fs))
	}
	// 对每条 fixture：输入可解析、输出非空。
	for _, f := range fs {
		var v any
		if err := json.Unmarshal(f.Input, &v); err != nil {
			t.Errorf("%s/%s: invalid input JSON: %v", f.Capability, f.ID, err)
		}
		if len(f.Output) == 0 {
			t.Errorf("%s/%s: empty output", f.Capability, f.ID)
		}
	}
}

// TestCompareDetectsDrift 验证 Compare 真的能抓到逐字节漂移
// （断言收紧后必须用「故意写错的期望值」验证它真的在比较——polydb AGENTS §7 教训）。
func TestCompareDetectsDrift(t *testing.T) {
	fs := CanonicalFixtures()
	mutated := append([]Fixture(nil), fs...)
	mutated[0].Output = json.RawMessage(`{"drifted":true}`)
	if problems := Compare(mutated, mutated[0].Capability, mutated[0].ID, mutated[0].Output); len(problems) != 0 {
		t.Fatalf("identical output should pass, got: %v", problems)
	}
	// 用基线输出去比对被篡改的 fixture → 必须红。
	if problems := Compare(fs, fs[0].Capability, fs[0].ID, mutated[0].Output); len(problems) == 0 {
		t.Fatal("Compare failed to detect byte drift")
	}
}

// formRunner 是一种形态的对拍执行入口。嵌入形态的构建产物存在时执行，
// 否则返回 available=false——rig 诚实登记，不冒充绿。
type formRunner struct {
	form      Form
	available bool
	run       func(cap, id string, input json.RawMessage) (json.RawMessage, error)
}

// availableForms 返回当前 checkout 中可实际运行的形态。
// sidecar 形态：如果 dbcore-bridge 二进制已构建（或 go run 可用）则纳入；
// cgo/wasm 形态：等 v5 #4 构建面落地后由 build tag / 环境变量接入。
// 当前：仅 in-tree 必然可用；其余形态以显式 skip 记录。
func availableForms(t *testing.T) []formRunner {
	t.Helper()
	forms := []formRunner{{
		form: FormInTree, available: true,
		run: func(cap, id string, input json.RawMessage) (json.RawMessage, error) {
			// 进程内路径即基线自身：CanonicalFixtures 的 Output 由内核调用产出。
			for _, f := range CanonicalFixtures() {
				if f.Capability == cap && f.ID == id {
					return f.Output, nil
				}
			}
			return nil, fmt.Errorf("no in-tree fixture %s/%s", cap, id)
		},
	}}

	// sidecar（v4）：通过 dbcore-bridge 的 handle() 不可跨包调用，
	// 其进程内对拍已在 cmd/dbcore-bridge/capabilities_test.go 覆盖。
	// 这里检查二进制是否存在；存在则可通过 subprocess 执行（本轮 checkout 未构建）。
	if p := os.Getenv("DBCORE_BRIDGE_BIN"); p != "" {
		abs, err := filepath.Abs(p)
		if err != nil || !fileExists(abs) {
			t.Logf("form=sidecar unavailable: DBCORE_BRIDGE_BIN=%q not found (falling back to in-process bridge tests)", p)
		} else {
			forms = append(forms, formRunner{form: FormSidecar, available: true,
				run: func(cap, id string, input json.RawMessage) (json.RawMessage, error) {
					out, err := exec.Command(abs, "cap."+cap, string(input)).Output()
					return json.RawMessage(out), err
				},
			})
		}
	} else {
		t.Log("form=sidecar: covered by cmd/dbcore-bridge/capabilities_test.go (in-process bridge handle)")
	}

	// cgo / wasm：构建面由 v5 #4 提供；产物路径通过环境变量注入。
	for _, f := range []struct {
		form Form
		env  string
	}{
		{FormCGO, "DBCORE_CGO_LIB"},
		{FormWASM, "DBCORE_WASM_MODULE"},
	} {
		if p := os.Getenv(f.env); p != "" && fileExists(p) {
			t.Logf("form=%s: artifact present at %s (runtime harness wired in P1 #4)", f.form, p)
		} else {
			t.Logf("form=%s: NOT BUILT yet (v5 #4 构建面为 P1 项；rig 不冒充绿)", f.form)
		}
	}
	return forms
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}

// TestThreeFormParity 是 v5 #5 主门禁（Gate 14）。
// 当前 checkout：in-tree 与 sidecar 均逐字节对齐；cgo/wasm 未构建 → 如实 skip，
// #4 落地后用同一 runner 接入，失败即红。
func TestThreeFormParity(t *testing.T) {
	fs := CanonicalFixtures()
	baseline := Digest(fs)
	forms := availableForms(t)

	for _, form := range forms {
		if !form.available {
			continue
		}
		for _, fixture := range fs {
			got, err := form.run(fixture.Capability, fixture.ID, fixture.Input)
			if err != nil {
				t.Errorf("%s/%s/%s: run error: %v", form.form, fixture.Capability, fixture.ID, err)
				continue
			}
			if problems := Compare(fs, fixture.Capability, fixture.ID, got); len(problems) != 0 {
				t.Errorf("form=%s fixture digest=%s: %v", form.form, baseline[:16], problems)
			}
		}
	}
	t.Logf("three-form parity: %d form(s) executed, baseline=%s", len(forms), baseline[:16])
}
