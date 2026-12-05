package main

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/Ben-guanzhi/dbcore/masking"
	"github.com/Ben-guanzhi/dbcore/plugindriver"
	"github.com/Ben-guanzhi/dbcore/schemadiff"
	"github.com/Ben-guanzhi/dbcore/sqlformat"
	"github.com/Ben-guanzhi/dbcore/sqlrisk"
)

// TestCapabilitySidecarMatchesInProcess is the #5 acceptance criterion:
// process-out capability results must equal the direct kernel call, field by
// field. A drift here means a Rust/AI host would see different semantics.
func TestCapabilitySidecarMatchesInProcess(t *testing.T) {
	const sqlText = "DELETE FROM users" // destructive, unbounded - stable fixture
	cases := []struct {
		method string
		params any
		want   any
	}{
		{methodCapSQLRisk, capabilityRequest{SQL: sqlText}, sqlrisk.Assess(sqlText)},
		{methodCapSQLFormat, capabilityRequest{SQL: "select a,b from t where a=1"}, map[string]string{
			"sql": sqlformat.Format("select a,b from t where a=1"),
		}},
	}

	for _, tc := range cases {
		raw, err := json.Marshal(tc.params)
		if err != nil {
			t.Fatal(err)
		}
		resp := handle(plugindriver.Request{Method: tc.method, Params: raw})
		if resp.Error != "" {
			t.Fatalf("%s: %s", tc.method, resp.Error)
		}
		// Compare via JSON round-trip so field names and shapes match exactly.
		gotJSON, _ := json.Marshal(resp.Result)
		wantJSON, _ := json.Marshal(tc.want)
		if !reflect.DeepEqual(gotJSON, wantJSON) {
			t.Errorf("%s: sidecar = %s, in-process = %s", tc.method, gotJSON, wantJSON)
		}
	}
}

func TestCapabilityMaskingMatchesInProcess(t *testing.T) {
	cols := []string{"id", "email"}
	rows := [][]any{{1, "alice@example.com"}, {2, "bob@example.com"}}
	raw, _ := json.Marshal(capabilityRequest{Columns: cols, Rows: rows})
	resp := handle(plugindriver.Request{Method: methodCapMasking, Params: raw})
	if resp.Error != "" {
		t.Fatal(resp.Error)
	}
	var got struct {
		Rows [][]any `json:"rows"`
	}
	if err := json.Unmarshal(resp.Result, &got); err != nil {
		t.Fatal(err)
	}
	pol := masking.Default()
	wantRows := make([][]any, 0, len(rows))
	for _, row := range rows {
		wantRows = append(wantRows, pol.RowInterface(cols, row))
	}
	// Compare JSON bytes: the sidecar crosses a JSON boundary so ints become
	// float64 there; marshaling the in-process side to the same wire shape is
	// exactly what "field-by-field identical over the wire" means.
	gotJSON, _ := json.Marshal(got.Rows)
	wantJSON, _ := json.Marshal(wantRows)
	if !reflect.DeepEqual(gotJSON, wantJSON) {
		t.Errorf("masking sidecar = %s, in-process = %s", gotJSON, wantJSON)
	}
}

func TestCapabilitySchemaDiffMatchesInProcess(t *testing.T) {
	src := schemadiff.Snapshot{Tables: []schemadiff.Table{{Name: "users"}}}
	tgt := schemadiff.Snapshot{Tables: []schemadiff.Table{}}
	srcJSON, _ := json.Marshal(src)
	tgtJSON, _ := json.Marshal(tgt)
	raw, _ := json.Marshal(capabilityRequest{Source: srcJSON, Target: tgtJSON})
	resp := handle(plugindriver.Request{Method: methodCapSchemaDiff, Params: raw})
	if resp.Error != "" {
		t.Fatal(resp.Error)
	}
	var got []schemadiff.Entry
	if err := json.Unmarshal(resp.Result, &got); err != nil {
		t.Fatal(err)
	}
	want := schemadiff.Diff(&src, &tgt, schemadiff.Options{})
	if !reflect.DeepEqual(got, want) {
		t.Errorf("schemadiff sidecar = %+v, in-process = %+v", got, want)
	}
}

func TestCapabilityUnknownStillNotSupported(t *testing.T) {
	resp := handle(plugindriver.Request{Method: "definitely.not.a.method"})
	if resp.Code != v1ErrNotSupported {
		t.Fatalf("unknown method code = %q, want %s", resp.Code, v1ErrNotSupported)
	}
}
