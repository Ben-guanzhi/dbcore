package plugindriver

// The connection-oriented part of the plugin protocol, shared by the clients that
// host plugins (fynequery and TableProGo).
//
// The kernel protocol of proto.go is statement-oriented: one host, one
// connection, one statement per call. fynequery's plugin protocol was
// connection-oriented: one plugin process served several connections at once,
// identified by a conn id.
//
// Rather than keep two wire formats, the connection-oriented calls are expressed
// here as a *superset* over the same transport: a plugin that implements the
// kernel protocol answers the calls below by keeping the connections itself.
//
// A host that speaks only the kernel protocol never sends these calls, so a
// plugin written for one works with the other host unchanged.

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/Ben-guanzhi/dbcore"
)

// Connection-oriented method names. They are additive: a plugin that predates one
// answers ERR_NOT_SUPPORTED, and the host degrades to the capability it has.
const (
	// MethodOpenMeta asks the plugin to identify itself.
	MethodOpenMeta = "meta"
	// MethodOpen opens a connection and returns its id.
	MethodOpen = "open"
	// MethodCloseConn drops one connection.
	MethodCloseConn = "closeConn"
	// MethodListConnTables lists the objects of one connection.
	MethodListConnTables = "connTables"
	// MethodListConnColumns lists the columns of one object.
	MethodListConnColumns = "connColumns"
	// MethodConnIndexes lists one table's indexes (issue #4). The wire name is
	// the viva.* spelling the deployed plugins already answer: the channel is
	// now part of the kernel's contract, and a second kernel-side spelling
	// would only fragment it again. Params are ConnMetaRef; the answer is a
	// bare []dbcore.IndexInfo.
	MethodConnIndexes = "viva.indexes"
	// MethodConnForeignKeys lists one table's foreign keys (issue #4), same
	// params, answer a bare []dbcore.ForeignKeyInfo.
	MethodConnForeignKeys = "viva.foreignkeys"
	// MethodConnQuery runs one statement on one connection.
	MethodConnQuery = "connQuery"
	// MethodConnBrowse reads the first rows of one object.
	MethodConnBrowse = "connBrowse"
	// MethodConnCreateDB creates a database or schema.
	MethodConnCreateDB = "connCreateDB"
	// MethodConnUpdate changes one row.
	MethodConnUpdate = "connUpdate"
	// MethodConnInsert adds one row.
	MethodConnInsert = "connInsert"
	// MethodConnDelete removes one row.
	MethodConnDelete = "connDelete"
	// MethodConnApplyBatch applies a whole commit in one transaction.
	MethodConnApplyBatch = "connApplyBatch"
	// MethodConnBegin starts a transaction.
	MethodConnBegin = "connBegin"
	// MethodConnCommit commits it.
	MethodConnCommit = "connCommit"
	// MethodConnRollback discards it.
	MethodConnRollback = "connRollback"
	// MethodConnQueryStream streams a statement's rows in batches.
	MethodConnQueryStream = "connQueryStream"
	// MethodConnMetrics reads a connection's server metrics.
	MethodConnMetrics = "connMetrics"
	// MethodConnCancel stops every statement currently running on one
	// connection. Additive: the plugin serves each request in its own
	// goroutine, so a cancel reaches it while a query is still in flight, and
	// the query's context cancellation aborts the database/sql call. A plugin
	// that predates the method answers ERR_NOT_SUPPORTED (the host surfaces
	// that as "cancel is not supported"), and the in-flight statement runs to
	// completion.
	MethodConnCancel = "connCancel"
	// MethodConnListActions asks a plugin to declare the console actions it
	// offers on one connection. This is what makes a plugin able to expose a
	// NON-SQL console — a vector search, a message consume, a config publish —
	// without the host knowing what any of those mean. W17: the host stays a
	// generic console runner; every piece of domain knowledge is plugin-side.
	// Additive: a plugin that predates it answers ERR_NOT_SUPPORTED, and the
	// host shows "no console actions" rather than an error.
	MethodConnListActions = "connListActions"
	// MethodConnRunAction runs one declared console action and returns a result
	// shaped like a query result (columns + rows), so the host can render it in
	// the ordinary grid. Additive for the same reason as ListActions.
	MethodConnRunAction = "connRunAction"
)

// ConnectParams opens a connection on a plugin.
type ConnectParams struct {
	Name     string            `json:"name"`
	Host     string            `json:"host"`
	Port     string            `json:"port"`
	User     string            `json:"user"`
	Password string            `json:"password"`
	Database string            `json:"database"`
	Options  map[string]string `json:"options,omitempty"`
}

// OpenResult answers MethodOpen.
type OpenResult struct {
	ConnID string `json:"connId"`
	// Server is the server's identification string, shown in the status bar.
	Server string `json:"server,omitempty"`
}

// ConnRef identifies one connection on a plugin.
type ConnRef struct {
	ConnID string `json:"connId"`
	// Schema is the scope the caller asked for. The connection-oriented wire
	// used to carry no schema at all, so engines that do not resolve an empty
	// name to their default scope (DuckDB, ClickHouse, Trino) saw an empty
	// catalog. omitempty keeps old plugins working: they ignore unknown fields.
	Schema string `json:"schema,omitempty"`
}

// ConnTableRef names one object of one connection.
type ConnTableRef struct {
	ConnID string `json:"connId"`
	// Schema is the scope the caller asked for (see ConnRef.Schema).
	Schema string `json:"schema,omitempty"`
	Table  string `json:"table"`
}

// ConnObject is one object of a connection's catalog.
type ConnObject struct {
	Name       string `json:"name"`
	Kind       string `json:"kind"` // "table" | "view"
	Rows       int64  `json:"rows"`
	ApproxRows bool   `json:"approxRows"`
}

// ConnColumn is one column of an object.
type ConnColumn struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable bool   `json:"nullable"`
	// Key is "PK" when the column is part of the primary key.
	Key string `json:"key,omitempty"`
}

// ConnQueryParams runs one statement on one connection.
type ConnQueryParams struct {
	ConnID  string `json:"connId"`
	SQL     string `json:"sql"`
	MaxRows int    `json:"maxRows"`
	// Args carries bound values as tagged cells (see CellPayload). A plugin
	// that predates this field ignores it and executes a no-arg statement —
	// which is why a host must not rely on an old plugin for parameterized
	// writes. It is omitempty so a no-arg statement keeps the old wire shape.
	Args []CellPayload `json:"args,omitempty"`
}

// ConnQueryResult answers a connection-oriented query.
//
// The cells are read leniently: the kernel's tagged form (see CellPayload) and
// the plain strings the fynequery protocol uses are both accepted, so a plugin
// written for either client answers the same host.
type ConnQueryResult struct {
	Columns      []ConnColumn `json:"columns"`
	Rows         [][]any      `json:"rows"`
	RowsAffected int64        `json:"rowsAffected,omitempty"`
	DurationMS   int64        `json:"durationMs"`
}

// ConnBrowseParams reads the first rows of one object.
//
// Filter, Sort and After carry the kernel request's filter expressions, sort
// keys and keyset cursor so the plugin can apply them. A plugin that predates
// these fields ignores them (JSON omitempty keeps older payloads unchanged),
// but the host must not silently drop a non-empty filter — that would return
// rows the caller did not ask for. The plugin returns ERR_NOT_SUPPORTED when
// it receives filter/sort/after it cannot apply.
//
// Page and Offset are the paging leg (issue #6): without them every request
// read page 1 and a browse loop silently repeated the first page. Page is the
// 1-based page the caller asked for (a plugin with its own page math uses it
// directly); Offset is the row count to skip when the keyset cursor is not in
// play — the host computes it as (Page-1)*Limit. Both are omitempty so a
// plugin that predates them sees the exact payload it always saw.
type ConnBrowseParams struct {
	ConnID string        `json:"connId"`
	Table  string        `json:"table"`
	Limit  int           `json:"limit"`
	Filter []FilterArg   `json:"filter,omitempty"`
	Sort   []SortArg     `json:"sort,omitempty"`
	After  []CellPayload `json:"after,omitempty"`
	Page   int           `json:"page,omitempty"`
	Offset int           `json:"offset,omitempty"`
}

// ConnCreateDBParams creates a database or schema.
type ConnCreateDBParams struct {
	ConnID    string `json:"connId"`
	Name      string `json:"name"`
	Charset   string `json:"charset,omitempty"`
	Collation string `json:"collation,omitempty"`
}

// ConnDMLRow pairs a primary key with the changed columns of one update.
type ConnDMLRow struct {
	PK      map[string]CellPayload `json:"pk"`
	Changes map[string]CellPayload `json:"changes"`
}

// ConnDMLParams carries one update, insert or delete.
type ConnDMLParams struct {
	ConnID  string                 `json:"connId"`
	Table   string                 `json:"table"`
	PK      map[string]CellPayload `json:"pk,omitempty"`
	Changes map[string]CellPayload `json:"changes,omitempty"`
	Values  map[string]CellPayload `json:"values,omitempty"`
}

// ConnDMLBatchParams carries a whole commit: row edits, deletions, inserts and
// optional structural statements, applied atomically.
type ConnDMLBatchParams struct {
	ConnID  string                   `json:"connId"`
	Table   string                   `json:"table"`
	Updates []ConnDMLRow             `json:"updates,omitempty"`
	Deletes []map[string]CellPayload `json:"deletes,omitempty"`
	Inserts []map[string]CellPayload `json:"inserts,omitempty"`
	DDL     []string                 `json:"ddl,omitempty"`
}

// ConnDMLResult reports how many rows a change touched.
type ConnDMLResult struct {
	RowsAffected int64 `json:"rowsAffected"`
}

// ConnMetric is one labelled server metric.
type ConnMetric struct {
	Label string `json:"label"`
	Value string `json:"value"`
	Group string `json:"group,omitempty"`
}

// ConnMetricsResult answers MethodConnMetrics.
type ConnMetricsResult struct {
	Metrics []ConnMetric `json:"metrics"`
}

// ConnMetaRef names one object on one connection for the structure-metadata
// channels (MethodConnIndexes, MethodConnForeignKeys): {connId, schema, name},
// the same shape the viva.* metadata channels already deploy.
type ConnMetaRef struct {
	ConnID string `json:"connId"`
	Schema string `json:"schema"`
	Name   string `json:"name"`
}

// ConnStreamParams streams a statement's rows in batches.
type ConnStreamParams struct {
	ConnID string `json:"connId"`
	SQL    string `json:"sql"`
	// Batch is the maximum rows per frame (0 → the plugin's default).
	Batch int `json:"batch,omitempty"`
}

// ConnStreamFrame is one frame of a streaming reply. The first frame carries the
// column metadata; the terminal frame sets Done and the aggregate counters.
type ConnStreamFrame struct {
	Columns      []ConnColumn    `json:"columns,omitempty"`
	Rows         [][]CellPayload `json:"rows,omitempty"`
	RowsAffected int64           `json:"rowsAffected,omitempty"`
	DurationMS   int64           `json:"durationMs"`
}

// DecodeConnQueryResult turns a plugin's answer into the kernel's result.
//
// The cells are read in whichever form the plugin sent: the kernel's tagged
// cells, or the plain strings (nullable) the fynequery protocol uses. A plain
// string cell is a text cell; a null stays a null.
func DecodeConnQueryResult(raw json.RawMessage) (*dbcore.QueryResult, error) {
	var payload ConnQueryResult
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, fmt.Errorf("plugindriver: decode the result: %w", err)
	}
	out := &dbcore.QueryResult{AffectedRows: payload.RowsAffected}
	for _, col := range payload.Columns {
		out.Columns = append(out.Columns, dbcore.ColumnInfo{
			Name:         col.Name,
			Type:         col.Type,
			Nullable:     col.Nullable,
			IsPrimaryKey: col.Key == "PK",
		})
	}
	for _, row := range payload.Rows {
		cells := make([]dbcore.Value, len(row))
		for i, cell := range row {
			v, err := decodeLenientCell(cell)
			if err != nil {
				return nil, err
			}
			cells[i] = v
		}
		out.Rows = append(out.Rows, cells)
	}
	return out, nil
}

// decodeLenientCell reads one cell in whichever form the plugin sent it: the
// kernel's tagged cell, a plain string, or a null.
func decodeLenientCell(cell any) (dbcore.Value, error) {
	switch value := cell.(type) {
	case nil:
		return dbcore.Value{Kind: dbcore.ValNull}, nil
	case string:
		return dbcore.Value{Kind: dbcore.ValText, S: value}, nil
	case bool:
		return dbcore.Value{Kind: dbcore.ValBool, Bool: value}, nil
	case float64:
		// JSON has one number type: an integral value is an integer, because a
		// count that came back as 1.0 is a count.
		if value == float64(int64(value)) {
			return dbcore.Value{Kind: dbcore.ValInt, I: int64(value)}, nil
		}
		return dbcore.Value{Kind: dbcore.ValFloat, F: value}, nil
	case map[string]any:
		raw, err := json.Marshal(value)
		if err != nil {
			return dbcore.Value{}, fmt.Errorf("plugindriver: decode the cell: %w", err)
		}
		var payload CellPayload
		if err := json.Unmarshal(raw, &payload); err != nil {
			return dbcore.Value{}, fmt.Errorf("plugindriver: decode the cell: %w", err)
		}
		return DecodeValue(payload)
	default:
		return dbcore.Value{}, fmt.Errorf("plugindriver: unknown cell of type %T", cell)
	}
}

// DecodeConnObject turns a plugin's object list into the kernel's.
//
// Two shapes are accepted: a bare array (the kernel's own set) and an object
// list under an "objects" key (the fynequery one). A plugin is a plugin whichever
// host launched it.
func DecodeConnObject(raw json.RawMessage) ([]dbcore.TableInfo, error) {
	var payload []ConnObject
	if err := json.Unmarshal(raw, &payload); err != nil {
		var wrapped struct {
			Objects []ConnObject `json:"objects"`
		}
		if wrapErr := json.Unmarshal(raw, &wrapped); wrapErr != nil {
			return nil, fmt.Errorf("plugindriver: decode the objects: %w", err)
		}
		payload = wrapped.Objects
	}
	out := make([]dbcore.TableInfo, 0, len(payload))
	for _, obj := range payload {
		out = append(out, dbcore.TableInfo{
			Name:       obj.Name,
			Type:       obj.Kind,
			Rows:       obj.Rows,
			ApproxRows: obj.ApproxRows,
		})
	}
	return out, nil
}

// DecodeConnColumn turns a plugin's column list into the kernel's. As with the
// object list, both the bare array and the wrapped form are accepted.
func DecodeConnColumn(raw json.RawMessage) ([]dbcore.ColumnInfo, error) {
	var payload []ConnColumn
	if err := json.Unmarshal(raw, &payload); err != nil {
		var wrapped struct {
			Columns []ConnColumn `json:"columns"`
		}
		if wrapErr := json.Unmarshal(raw, &wrapped); wrapErr != nil {
			return nil, fmt.Errorf("plugindriver: decode the columns: %w", err)
		}
		payload = wrapped.Columns
	}
	out := make([]dbcore.ColumnInfo, 0, len(payload))
	for _, col := range payload {
		out = append(out, dbcore.ColumnInfo{
			Name:         col.Name,
			Type:         col.Type,
			Nullable:     col.Nullable,
			IsPrimaryKey: col.Key == "PK",
		})
	}
	return out, nil
}

// ConnActionParam describes one input a console action wants. The host renders a
// field for it and sends the value back by Name — it does not interpret Kind, which
// is only a hint for which control to draw ("text", "number", "textarea", "select",
// "checkbox"). Kind is a hint, never a security boundary: the plugin owns the
// action's contract and must validate every argument itself.
//
// Every field added after the original four is omitempty, so an old plugin's
// JSON decodes with zero values and an old host ignores a new plugin's hints.
// This is the additive-evolution contract of the action protocol.
type ConnActionParam struct {
	Name     string `json:"name"`
	Label    string `json:"label,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Required bool   `json:"required,omitempty"`
	Default  string `json:"default,omitempty"`
	// Options is the direct spelling of a select's choices. An older plugin
	// may put a JSON array in Default instead; the host accepts both.
	Options []string `json:"options,omitempty"`
	// Help is a one-line explanation rendered beside the field.
	Help string `json:"help,omitempty"`
	// Rows is the visible height of a textarea (0 = host default).
	Rows int `json:"rows,omitempty"`
	// Multiple lets a select return a JSON array of chosen values.
	Multiple bool `json:"multiple,omitempty"`
}

// ParamOptions resolves a select's choices from either the direct Options
// field or the legacy JSON-encoded Default. The latter keeps older plugins
// working without a protocol version bump.
func (p ConnActionParam) ParamOptions() []string {
	if len(p.Options) > 0 {
		return p.Options
	}
	if strings.TrimSpace(p.Default) == "" {
		return nil
	}
	var out []string
	if json.Unmarshal([]byte(p.Default), &out) == nil {
		return out
	}
	return nil
}

// ConnAction is one console action a plugin offers on a connection: a vector search,
// a message consume, a config publish. The host lists these and runs them by ID; it
// never learns what they mean. Group is a free-form label for grouping in the UI
// ("检索", "消息", "配置").
type ConnAction struct {
	ID     string            `json:"id"`
	Title  string            `json:"title"`
	Group  string            `json:"group,omitempty"`
	Danger bool              `json:"danger,omitempty"` // true = it can change remote state
	Params []ConnActionParam `json:"params,omitempty"`
}

// ConnRunActionParams runs one declared action. Args is the action's params keyed by
// Name, with values as JSON (string/number/bool). The host does not validate them —
// the plugin owns the action's contract and answers ERR_INVALID_ARG for a bad one.
type ConnRunActionParams struct {
	ConnID string         `json:"connId"`
	Action string         `json:"action"`
	Args   map[string]any `json:"args,omitempty"`
}
