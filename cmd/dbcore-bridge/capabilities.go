package main

// v4 #5: capability sidecar export.
//
// These methods expose the kernel's pure capability packages out-of-process
// over the SAME newline-JSON plugindriver frames the bridge already speaks.
// They reuse the kernel functions verbatim — zero reimplementation, zero IO
// except the caller's params, zero UI — so in-process and sidecar results are
// byte-identical (the acceptance criterion for #5).
//
// They are ADDITIVE v1 methods: an older host that never calls them sees no
// change; an unknown method still returns ERR_NOT_SUPPORTED (the v1 gate's
// hard requirement). No protocol version bump, no frame-shape change.

import (
	"encoding/json"

	"github.com/Ben-guanzhi/dbcore"
	"github.com/Ben-guanzhi/dbcore/masking"
	"github.com/Ben-guanzhi/dbcore/plugindriver"
	"github.com/Ben-guanzhi/dbcore/schemadiff"
	"github.com/Ben-guanzhi/dbcore/sqlformat"
	"github.com/Ben-guanzhi/dbcore/sqlrisk"
)

// Capability method names (additive to v1's method set).
const (
	methodCapList       = "capList"
	methodCapSQLFormat  = "cap.sqlformat"
	methodCapSQLRisk    = "cap.sqlrisk"
	methodCapMasking    = "cap.masking"
	methodCapSchemaDiff = "cap.schemadiff"
)

// capListNames is the capability inventory returned by capList. It mirrors
// capability.proto's Capability enum values that are exported out-of-process.
func capListNames() []string {
	return []string{"CAPABILITY_SQL_FORMAT", "CAPABILITY_SQL_RISK", "CAPABILITY_MASKING", "CAPABILITY_SCHEMA_DIFF", "CAPABILITY_DATA_GEN"}
}

// capabilityRequest is the shared param envelope for the pure capabilities.
// Params are flat JSON so a non-Go host can build them without generated types.
type capabilityRequest struct {
	SQL     string   `json:"sql"`
	Columns []string `json:"columns"`
	Rows    [][]any  `json:"rows"`
	// Source / Target are schemadiff snapshots (JSON round-trip of Snapshot).
	Source json.RawMessage `json:"source"`
	Target json.RawMessage `json:"target"`
	// Options is the schemadiff Options JSON (omitempty = zero options).
	Options json.RawMessage `json:"options"`
}

func parseCapabilityParams(req plugindriver.Request) (capabilityRequest, error) {
	var p capabilityRequest
	if len(req.Params) == 0 {
		return p, nil
	}
	err := json.Unmarshal(req.Params, &p)
	return p, err
}

// handleCapability dispatches an additive capability method. It returns
// (response, handled); handled=false means the caller should continue with
// the normal v1 method switch (and ultimately ERR_NOT_SUPPORTED).
func handleCapability(req plugindriver.Request) (plugindriver.Response, bool) {
	switch req.Method {
	case methodCapList:
		return plugindriver.Response{Result: mustJSON(map[string]any{
			"capabilities": capListNames(),
		})}, true

	case methodCapSQLFormat, methodCapSQLRisk, methodCapMasking, methodCapSchemaDiff:
		p, err := parseCapabilityParams(req)
		if err != nil {
			return plugindriver.Response{Error: "bad capability params: " + err.Error(), Code: v1ErrInvalidArgument}, true
		}
		switch req.Method {
		case methodCapSQLFormat:
			// Pure kernel function, same bytes as an in-process call.
			return plugindriver.Response{Result: mustJSON(map[string]string{
				"sql": sqlformat.Format(p.SQL),
			})}, true
		case methodCapSQLRisk:
			return plugindriver.Response{Result: mustJSON(sqlrisk.Assess(p.SQL))}, true
		case methodCapMasking:
			if len(p.Columns) == 0 || len(p.Rows) == 0 {
				return plugindriver.Response{Error: "masking requires columns and rows", Code: v1ErrInvalidArgument}, true
			}
			// Row-by-row masks each row through the kernel policy; results are
			// byte-identical to an in-process Policy.RowInterface call.
			pol := masking.Default()
			masked := make([][]any, 0, len(p.Rows))
			for _, row := range p.Rows {
				masked = append(masked, pol.RowInterface(p.Columns, row))
			}
			return plugindriver.Response{Result: mustJSON(map[string]any{"rows": masked})}, true
		case methodCapSchemaDiff:
			return handleSchemaDiff(p), true
		}
	}
	return plugindriver.Response{}, false
}

// handleSchemaDiff runs the pure schemadiff.Diff over two Snapshot JSON blobs.
// Snapshot's fields have JSON tags, so a non-Go host can build them from its
// own catalog view; the diff semantics are the kernel's, not a sidecar copy.
func handleSchemaDiff(p capabilityRequest) plugindriver.Response {
	if len(p.Source) == 0 || len(p.Target) == 0 {
		return plugindriver.Response{Error: "schemadiff requires source and target snapshots", Code: v1ErrInvalidArgument}
	}
	var src, tgt schemadiff.Snapshot
	if err := json.Unmarshal(p.Source, &src); err != nil {
		return plugindriver.Response{Error: "bad source snapshot: " + err.Error(), Code: v1ErrInvalidArgument}
	}
	if err := json.Unmarshal(p.Target, &tgt); err != nil {
		return plugindriver.Response{Error: "bad target snapshot: " + err.Error(), Code: v1ErrInvalidArgument}
	}
	var opts schemadiff.Options
	if len(p.Options) > 0 {
		if err := json.Unmarshal(p.Options, &opts); err != nil {
			return plugindriver.Response{Error: "bad schemadiff options: " + err.Error(), Code: v1ErrInvalidArgument}
		}
	}
	return plugindriver.Response{Result: mustJSON(schemadiff.Diff(&src, &tgt, opts))}
}

// inProcessRisk is the reference path kept in the sidecar binary's own tests:
// it proves sidecar output matches a direct kernel call field-by-field.
func inProcessRisk(sqlText string) sqlrisk.Risk { return sqlrisk.Assess(sqlText) }

// ensure the root dbcore package is used (capability packages are subpackages,
// but the import keeps the sidecar's kernel linkage explicit for reviewers).
var _ = dbcore.ErrNotSupported
