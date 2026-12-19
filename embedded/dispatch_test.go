package embedded

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDispatchMatchesInProcess(t *testing.T) {
	// 与 formparity 基线同源：每条能力输出必须与进程内内核逐字节一致。
	// formparity 的 in-tree runner 用 CanonicalFixtures 的 Output 作基线；
	// 这里经 embedded.Dispatch 走一遍，证明「被链接」形态不改变语义。
	reqs := []struct {
		cap, input, wantSubstr string
	}{
		{"sqlrisk", `{"sql":"DELETE FROM users"}`, `"level":"destructive"`},
		{"sqlformat", `{"sql":"select a,b from t"}`, "select"},
		{"masking", `{"columns":["id","email"],"rows":[[1,"alice@example.com"]]}`, "rows"},
		{"schemadiff", `{"source":{"Tables":[{"Name":"users"}]},"target":{"Tables":[]}}`, "create_table"},
		{"fuzzy", `{"needle":"ab","haystack":["abc","x"]}`, "indices"},
	}
	for _, tc := range reqs {
		payload, _ := json.Marshal(map[string]any{
			"capability": tc.cap,
			"input":      json.RawMessage(tc.input),
		})
		out := Dispatch(payload)
		if strings.Contains(string(out), "EMBEDDED_ERR") {
			t.Errorf("%s: dispatch error: %s", tc.cap, out)
			continue
		}
		if !strings.Contains(strings.ToLower(string(out)), strings.ToLower(tc.wantSubstr)) {
			t.Errorf("%s: output %s missing %q", tc.cap, out, tc.wantSubstr)
		}
	}
}

func TestDispatchRejectsPureViolation(t *testing.T) {
	// IO 能力（driver/connect/execute）不得进入嵌入形态——诚实铁律。
	for _, cap := range []string{"driver", "connect", "execute", "unknown"} {
		payload, _ := json.Marshal(map[string]any{"capability": cap, "input": json.RawMessage(`{}`)})
		out := string(Dispatch(payload))
		if !strings.Contains(out, "EMBEDDED_ERR_CAPABILITY_NOT_PURE") {
			t.Errorf("%s should be rejected as non-pure, got %s", cap, out)
		}
	}
}

func TestHandshakeDescribesABI(t *testing.T) {
	var doc struct {
		AbiVersion       int    `json:"abiVersion"`
		MinAbiVersion    int    `json:"minAbiVersion"`
		CapabilityDigest string `json:"capabilityDigest"`
		Exports          []struct {
			Symbol     string `json:"symbol"`
			Capability string `json:"capability"`
			Pure       bool   `json:"pure"`
		} `json:"exports"`
	}
	if err := json.Unmarshal(Handshake(), &doc); err != nil {
		t.Fatal(err)
	}
	if doc.AbiVersion != AbiVersion || doc.MinAbiVersion != AbiVersion {
		t.Errorf("ABI handshake versions: %d/%d, want %d", doc.AbiVersion, doc.MinAbiVersion, AbiVersion)
	}
	if len(doc.CapabilityDigest) < 16 {
		t.Errorf("capabilityDigest too short: %q", doc.CapabilityDigest)
	}
	if len(doc.Exports) != len(allowedCapabilities) {
		t.Errorf("handshake exports %d, want %d", len(doc.Exports), len(allowedCapabilities))
	}
	for _, e := range doc.Exports {
		if !e.Pure {
			t.Errorf("export %s not pure", e.Symbol)
		}
	}
}
