package plugindriver

// The connection-oriented host: one plugin process serving several
// connections, the way fynequery's plugin host does.
//
// The kernel's statement-oriented Driver (driver.go) is one connection per
// process. This one is the other shape: the plugin keeps the connections, the
// host addresses them by id. A plugin that implements the connection-oriented
// method set (see connproto.go) works with both hosts.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/Ben-guanzhi/dbcore"
)

// ConnDriver is a dbcore.SQLDriver over a plugin that serves several
// connections.
type ConnDriver struct {
	proc *Driver

	mu    sync.Mutex
	conns map[string]connState
}

type connState struct {
	id     string
	server string
	// inTx mirrors the manual transaction this connection holds. The plugin is
	// the source of truth for BEGIN/COMMIT/ROLLBACK; the mirror lets a caller
	// ask without a round trip, and lets a transaction left open on disconnect
	// be rolled back.
	inTx bool
}

// NewConnDriver returns a driver over an already-started plugin process.
func NewConnDriver(proc *Driver) *ConnDriver {
	return &ConnDriver{proc: proc, conns: map[string]connState{}}
}

// Open adds a connection to the plugin and returns its id.
func (d *ConnDriver) Open(ctx context.Context, params ConnectParams) (string, string, error) {
	raw, err := d.callConn(ctx, connMethodOpen, params)
	if err != nil {
		return "", "", err
	}
	var result OpenResult
	if err := json.Unmarshal(raw, &result); err != nil {
		return "", "", fmt.Errorf("plugindriver: decode the open result: %w", err)
	}
	if result.ConnID == "" {
		return "", "", fmt.Errorf("plugindriver: the plugin returned no connection id")
	}
	d.mu.Lock()
	d.conns[result.ConnID] = connState{id: result.ConnID, server: result.Server}
	d.mu.Unlock()
	return result.ConnID, result.Server, nil
}

// CloseConn drops one connection.
//
// The kernel spelling goes out first: "close" is process-wide shutdown
// (os.Exit(0)) in a kernel-style plugin — sending it to drop one connection
// would kill every other connection on the same process. "closeConn" is the
// per-connection call both kernel-style plugins answer.
//
// The fynequery name is the fallback, and only when the plugin does not know
// "closeConn": a deployed fynequery-era binary routes "close" per
// CloseParams.ConnID, so the fallback still drops exactly one connection. Any
// other error returns as-is — escalating it into a name kernel-style plugins
// treat as shutdown would turn a failed close into a process kill.
func (d *ConnDriver) CloseConn(ctx context.Context, connID string) error {
	_, err := d.proc.call(ctx, MethodCloseConn, ConnRef{ConnID: connID})
	if err != nil && isUnknownMethod(err) {
		_, err = d.proc.call(ctx, connMethodClose, ConnRef{ConnID: connID})
	}
	if err == nil {
		d.mu.Lock()
		delete(d.conns, connID)
		d.mu.Unlock()
	}
	return err
}

// ConnIDs lists the connections the plugin holds.
func (d *ConnDriver) ConnIDs() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]string, 0, len(d.conns))
	for id := range d.conns {
		out = append(out, id)
	}
	return out
}

// Kind reports the engine the plugin implements.
func (d *ConnDriver) Kind() dbcore.DatabaseKind { return d.proc.kind }

// Call reaches the process for a single-shot method the kernel has no view of
// — transactions, DML batches, metrics, meta — with the connection id inside
// the params. A client with a wider session surface (fynequery's) keeps its
// vocabulary while the process plumbing stays here.
func (d *ConnDriver) Call(ctx context.Context, method string, params, result interface{}) error {
	return d.proc.Call(ctx, method, params, result)
}

// CallStream is Call for a streaming method: frames arrive until the terminal
// (Done) one, each handed to onFrame; a false return stops early.
func (d *ConnDriver) CallStream(
	ctx context.Context,
	method string,
	params interface{},
	onFrame func(StreamFrame) (bool, error),
	final interface{},
) error {
	return d.proc.CallStream(ctx, method, params, onFrame, final)
}

// Ping asks the plugin whether it is alive. A plugin that predates the method
// answers "unknown method", which is reported as ErrNotSupported.
func (d *ConnDriver) Ping(ctx context.Context) error {
	_, err := d.proc.call(ctx, MethodPing, nil)
	return err
}

// CancelConn asks the plugin to stop every statement currently running on one
// connection. The call goes out while the statement's own request is still in
// flight — the plugin answers each request from its own goroutine — and the
// plugin cancels the statement's context, which aborts the database/sql call.
// A plugin that predates the cancel method answers ERR_NOT_SUPPORTED; the
// statement then runs to completion and the caller reports cancel as
// unsupported.
func (d *ConnDriver) CancelConn(ctx context.Context, connID string) error {
	_, err := d.callConn(ctx, connMethodCancel, ConnRef{ConnID: connID})
	return err
}

// ListActions asks the plugin to declare the console actions it offers on one
// connection — a vector search, a message consume, a config publish. The host stays a
// generic runner: it lists these and runs them by ID, never interpreting them.
//
// Additive: a plugin that predates the method answers ERR_NOT_SUPPORTED, which the
// caller treats as "this connection offers no console actions" rather than a failure —
// an ordinary SQL plugin should not be penalized for not having a console.
func (d *ConnDriver) ListActions(ctx context.Context, connID string) ([]ConnAction, error) {
	raw, err := d.callConn(ctx, MethodConnListActions, ConnRef{ConnID: connID})
	if err != nil {
		return nil, err
	}
	var actions []ConnAction
	if err := json.Unmarshal(raw, &actions); err != nil {
		return nil, fmt.Errorf("plugindriver: decode the actions: %w", err)
	}
	return actions, nil
}

// RunAction runs one declared console action and returns a query-shaped result the
// host renders in the ordinary grid. args are the action's params keyed by Name; the
// plugin owns the action's contract and answers ERR_INVALID_ARG for a bad one, so the
// host does not validate them here.
func (d *ConnDriver) RunAction(
	ctx context.Context,
	connID, action string,
	args map[string]any,
) (*dbcore.QueryResult, error) {
	raw, err := d.callConn(ctx, MethodConnRunAction, ConnRunActionParams{
		ConnID: connID,
		Action: action,
		Args:   args,
	})
	if err != nil {
		return nil, err
	}
	return DecodeConnQueryResult(raw)
}

// Close shuts the plugin process down.
func (d *ConnDriver) Close() error { return d.proc.Close() }

// AsSQL is false: the process is not a driver by itself — a connection of it
// is, and Bind returns that.
func (d *ConnDriver) AsSQL() (dbcore.SQLDriver, bool) { return nil, false }
func (d *ConnDriver) AsKV() (dbcore.KVDriver, bool)   { return nil, false }

// The connection-oriented method names, as the deployed plugin binaries answer
// them (fynequery's). The kernel's own names for the same calls live in
// connproto.go; a plugin written for the kernel answers those instead.
//
// The host sends the fynequery name first and falls back to the kernel name: the
// kernel's own host (and any plugin written for it) speaks the kernel names, so a
// call is retried under the other spelling when the first answers "unknown
// method". One plugin, either vocabulary. The one exception is close (see
// CloseConn): its two spellings are not interchangeable, so the kernel name
// goes first there and the fallback only fires on unknown-method.
const (
	connMethodOpen    = "open"
	connMethodClose   = "close"
	connMethodTables  = "tables"
	connMethodColumns = "columns"
	connMethodQuery   = "query"
	connMethodBrowse  = "browse"
	// The wide session: what a session does beyond running statements. These
	// are the names the deployed (fynequery) plugins answer; the kernel's own
	// spelling is the fallback on the right.
	connMethodBegin       = "begin"
	connMethodCommit      = "commit"
	connMethodRollback    = "rollback"
	connMethodUpdate      = "update"
	connMethodInsert      = "insert"
	connMethodDelete      = "delete"
	connMethodApplyBatch  = "applyBatch"
	connMethodQueryStream = "queryStream"
	connMethodMetrics     = "metrics"
	connMethodCreateDB    = "createDatabase"
	connMethodCancel      = "cancel"
)

// connFallbacks maps a fynequery method name onto the kernel's equivalent, used
// when a plugin answers "unknown method".
//
// "close" is deliberately absent: the two spellings carry different semantics
// (closeConn drops one connection; "close" is process-wide shutdown in a
// kernel-style plugin), so CloseConn sends the kernel name first and falls back
// only on unknown-method rather than joining this map.
var connFallbacks = map[string]string{
	connMethodOpen:    MethodOpen,
	connMethodTables:  MethodListConnTables,
	connMethodColumns: MethodListConnColumns,
	connMethodQuery:   MethodConnQuery,
	connMethodBrowse:  MethodConnBrowse,

	connMethodBegin:       MethodConnBegin,
	connMethodCommit:      MethodConnCommit,
	connMethodRollback:    MethodConnRollback,
	connMethodUpdate:      MethodConnUpdate,
	connMethodInsert:      MethodConnInsert,
	connMethodDelete:      MethodConnDelete,
	connMethodApplyBatch:  MethodConnApplyBatch,
	connMethodQueryStream: MethodConnQueryStream,
	connMethodMetrics:     MethodConnMetrics,
	connMethodCreateDB:    MethodConnCreateDB,
	connMethodCancel:      MethodConnCancel,
}

// callConn sends one connection-oriented call, trying the fynequery name first and
// the kernel's name when the plugin does not know it. The cost is one extra round
// trip on the first call, which happens once per method per process.
func (d *ConnDriver) callConn(ctx context.Context, method string, params interface{}) (json.RawMessage, error) {
	raw, err := d.proc.call(ctx, method, params)
	if err == nil {
		return raw, nil
	}
	fallback, ok := connFallbacks[method]
	if !ok || !isUnknownMethod(err) {
		return nil, err
	}
	return d.proc.call(ctx, fallback, params)
}

// isUnknownMethod reports whether an error is the plugin's "no such method".
func isUnknownMethod(err error) bool {
	return err != nil && strings.Contains(err.Error(), "unknown method")
}

// callStreamConn is callConn for a streaming method: the fynequery name goes
// first, the kernel's when the plugin does not know it. The retry is only safe
// before any frame reaches the caller, which is where it happens — a plugin
// answers an unknown method with an error rather than a first frame.
func (d *ConnDriver) callStreamConn(
	ctx context.Context,
	method string,
	params interface{},
	onFrame func(StreamFrame) (bool, error),
	final interface{},
) error {
	err := d.CallStream(ctx, method, params, onFrame, final)
	if err == nil {
		return nil
	}
	fallback, ok := connFallbacks[method]
	if !ok || !isUnknownMethod(err) {
		return err
	}
	return d.CallStream(ctx, fallback, params, onFrame, final)
}

// Dead reports whether the plugin process underneath is gone (see Driver.Dead).
// A host that restarts plugins lazily consults this before every use.
func (d *ConnDriver) Dead() bool { return d.proc.Dead() }

// setInTx records the mirrored transaction state of one connection.
func (d *ConnDriver) setInTx(connID string, value bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	state := d.conns[connID]
	state.inTx = value
	d.conns[connID] = state
}

// inTxOf reports the mirrored transaction state of one connection.
func (d *ConnDriver) inTxOf(connID string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.conns[connID].inTx
}

// Conn is one connection of a plugin, bound so the dbcore.SQLDriver methods do
// not have to name it every time.
type Conn struct {
	driver   *ConnDriver
	connID   string
	database string
}

// Bind returns the dbcore.SQLDriver view of one connection. database is the name
// the host associates with this connection (the SQLite file, the selected
// database, …); it becomes the single schema the connection reports, because a
// connection-oriented plugin is already bound to exactly one database.
func (d *ConnDriver) Bind(connID, database string) dbcore.SQLDriver {
	return d.Wide(connID, database)
}

// Wide returns the wide session view of one connection: the same driver Bind
// hands out, with the transaction / DML / metrics / streaming calls typed as
// well (see connsession.go). Bind widens to dbcore.SQLDriver because that is the
// narrow contract every consumer needs; a client that also drives the session
// asks for this one instead of re-spelling the protocol over raw Call.
func (d *ConnDriver) Wide(connID, database string) *Conn {
	return &Conn{driver: d, connID: connID, database: database}
}

func (c *Conn) Kind() dbcore.DatabaseKind { return c.driver.Kind() }
func (c *Conn) Ping(ctx context.Context) error {
	_, err := c.driver.proc.call(ctx, MethodPing, nil)
	return err
}

// Close is bounded like the process-level Close (closeGrace): a hung plugin
// must not hold the session's pool slot forever.
func (c *Conn) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), closeGrace)
	defer cancel()
	return c.driver.CloseConn(ctx, c.connID)
}
func (c *Conn) AsSQL() (dbcore.SQLDriver, bool) { return c, true }
func (c *Conn) AsKV() (dbcore.KVDriver, bool)   { return nil, false }

// Dead reports whether the plugin process this connection lives on is gone
// (see Driver.Dead). The database connection died with the process; a host
// that restarts plugins re-opens the connection instead of reusing this view.
func (c *Conn) Dead() bool { return c.driver.Dead() }

// CancelQuery stops every statement running on this connection (see
// CancelConn). It is the wide-session surface's cancel: safe to call from
// another goroutine while a Query/QueryStream on this connection is in flight.
func (c *Conn) CancelQuery(ctx context.Context) error {
	return c.driver.CancelConn(ctx, c.connID)
}

// Execute runs one statement on this connection.
func (c *Conn) Execute(ctx context.Context, query string, args ...dbcore.Value) (*dbcore.QueryResult, error) {
	return c.ExecuteIn(nil, ctx, query, args...)
}

// ExecuteIn runs one statement on this connection. A non-nil exec is a
// programming error: a plugin's transaction lives inside the plugin.
func (c *Conn) ExecuteIn(exec dbcore.SQLTx, ctx context.Context, query string, args ...dbcore.Value) (*dbcore.QueryResult, error) {
	if exec != nil {
		return nil, fmt.Errorf("%w: a plugin connection cannot run a statement on a kernel transaction", dbcore.ErrNotSupported)
	}
	cells := make([]CellPayload, len(args))
	for i, arg := range args {
		cells[i] = EncodeValue(arg)
	}
	raw, err := c.driver.callConn(ctx, connMethodQuery, ConnQueryParams{
		ConnID: c.connID,
		SQL:    query,
		// 0 = the plugin's own default cap. It used to be len(args)+1 — a row
		// limit derived from the argument count, which truncated a no-arg
		// SELECT to one row in any plugin that honors the field.
		MaxRows: 0,
		// Bind values travel as tagged cells. Encoding them but leaving them
		// out of the payload silently dropped every parameter, so a bound
		// INSERT reached the server with placeholders and no values.
		Args: cells,
	})
	if err != nil {
		return nil, err
	}
	return DecodeConnQueryResult(raw)
}

func (c *Conn) ListSchemas(ctx context.Context) ([]dbcore.SchemaInfo, error) {
	// The connection-oriented protocol opens the database at connect time, so the
	// connection is already bound to one database. The kernel's catalog path asks
	// for a schema list to populate the navigator; answering with the database this
	// connection holds is honest, where a harder-wired empty name would leave the
	// navigator blank and break the schema-scoped table/column lookups that follow.
	return []dbcore.SchemaInfo{{Name: c.database}}, nil
}

func (c *Conn) ListTables(ctx context.Context, schema string) ([]dbcore.TableInfo, error) {
	// The schema the caller passed is forwarded verbatim (see ConnRef.Schema):
	// the statement-oriented path has always done this (SchemaArgs), and the
	// two wires must not disagree about the same contract.
	raw, err := c.driver.callConn(ctx, connMethodTables, ConnRef{ConnID: c.connID, Schema: schema})
	if err != nil {
		return nil, err
	}
	return DecodeConnObject(raw)
}

func (c *Conn) ListColumns(ctx context.Context, schema, table string) ([]dbcore.ColumnInfo, error) {
	raw, err := c.driver.callConn(ctx, connMethodColumns, ConnTableRef{
		ConnID: c.connID,
		Schema: schema,
		Table:  table,
	})
	if err != nil {
		return nil, err
	}
	return DecodeConnColumn(raw)
}

// ListIndexes reads one table's indexes over the viva.indexes channel (issue
// #4): the {connId, schema, name} params and the bare []dbcore.IndexInfo
// answer the deployed plugins already serve. A plugin that predates the
// channel answers unknown-method; that refusal surfaces as ErrNotSupported —
// never a hang, never a host-side invention of an empty list.
func (c *Conn) ListIndexes(ctx context.Context, schema, table string) ([]dbcore.IndexInfo, error) {
	raw, err := c.driver.callConn(ctx, MethodConnIndexes, ConnMetaRef{
		ConnID: c.connID,
		Schema: schema,
		Name:   table,
	})
	if err != nil {
		return nil, metaRefusal(err)
	}
	var out []dbcore.IndexInfo
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("plugindriver: decode indexes: %w", err)
	}
	return out, nil
}

// ListForeignKeys reads one table's foreign keys over the viva.foreignkeys
// channel (issue #4); same params and refusal semantics as ListIndexes.
func (c *Conn) ListForeignKeys(ctx context.Context, schema, table string) ([]dbcore.ForeignKeyInfo, error) {
	raw, err := c.driver.callConn(ctx, MethodConnForeignKeys, ConnMetaRef{
		ConnID: c.connID,
		Schema: schema,
		Name:   table,
	})
	if err != nil {
		return nil, metaRefusal(err)
	}
	var out []dbcore.ForeignKeyInfo
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("plugindriver: decode foreign keys: %w", err)
	}
	return out, nil
}

// metaRefusal reports a plugin's unknown-method answer as ErrNotSupported.
// Two plugin families answer an unknown method: the kernel-style ones carry
// ERR_NOT_SUPPORTED in the reply (pluginError already mapped it), fynequery-lib
// plugins reply with the text only and no code. Both mean the same thing — the
// plugin does not have this channel — and the caller is entitled to the
// sentinel either way. Anything else is a real error and passes through.
func metaRefusal(err error) error {
	if err == nil || !isUnknownMethod(err) || errors.Is(err, dbcore.ErrNotSupported) {
		return err
	}
	return fmt.Errorf("%w: %v", dbcore.ErrNotSupported, err)
}

func (c *Conn) CreateTableSQL(ctx context.Context, schema, table string) (string, error) {
	return "", fmt.Errorf("%w: a plugin connection does not build DDL", dbcore.ErrNotSupported)
}

func (c *Conn) BrowseRows(ctx context.Context, schema, table string, req *dbcore.TableRowsRequest) (*dbcore.TableRowsResult, error) {
	limit := 0
	page := 0
	if req != nil {
		limit = req.PageSize
		page = req.Page
	}
	// P1-1 回归：Filter/Sort/After 必须翻译进 ConnBrowseParams 下发，
	// 不能静默丢弃。旧写法只传 Limit，调用方构造的过滤条件被忽略，
	// 插件返回未过滤的行——用户看到自己没要求的数据。
	//
	// Page/Offset carry the paging leg (issue #6): without them every request
	// read page 1 and a browse loop silently repeated the first page. The
	// offset rule mirrors AppendSortLimit — a keyset request (one cursor, one
	// sort key) skips by cursor, not by row count, so no offset is sent and
	// the plugin cannot double-apply it.
	params := ConnBrowseParams{
		ConnID: c.connID,
		Table:  table,
		Limit:  limit,
		Page:   page,
	}
	if req != nil {
		if page > 1 && !(len(req.After) == 1 && len(req.Sort) == 1) {
			params.Offset = (page - 1) * limit
		}
		for _, key := range req.Sort {
			params.Sort = append(params.Sort, SortArg{Column: key.Column, Desc: key.Desc})
		}
		for _, filter := range req.Filter {
			params.Filter = append(params.Filter, FilterArg{
				Column: filter.Column,
				Op:     string(filter.Op),
				Value:  EncodeValue(filter.Value),
			})
		}
		for _, v := range req.After {
			params.After = append(params.After, EncodeValue(v))
		}
	}
	raw, err := c.driver.callConn(ctx, connMethodBrowse, params)
	if err != nil {
		return nil, err
	}
	result, err := DecodeConnQueryResult(raw)
	if err != nil {
		return nil, err
	}
	return &dbcore.TableRowsResult{Columns: result.Columns, Rows: result.Rows}, nil
}

func (c *Conn) BrowseRowsCount(ctx context.Context, schema, table string, req *dbcore.TableRowsRequest) (uint64, error) {
	return 0, fmt.Errorf("%w: a plugin connection does not count rows", dbcore.ErrNotSupported)
}
