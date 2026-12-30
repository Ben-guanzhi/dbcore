package dbcore

import "context"

// ExecutionOrigin mirrors the L0 enum in workspace-spec/proto/session.proto
// (ExecutionOrigin): WHO initiated a statement. The wire literals are pinned by
// the shared conformance cases (workspace-spec/conformance/execution-origin.json)
// and by TestExecPurpose below — they must stay byte-identical with the schema
// enum in workspace-spec/schema/session.schema.json ("user", "app").
type ExecutionOrigin string

const (
	// OriginUnspecified is the zero value: the caller did not attribute the
	// execution. It must never be logged as OriginUser or OriginApp.
	OriginUnspecified ExecutionOrigin = ""
	// OriginUser is an interactive human-initiated statement.
	OriginUser ExecutionOrigin = "user"
	// OriginApp is product/agent-generated work (metadata introspection,
	// automation, MCP calls).
	OriginApp ExecutionOrigin = "app"
)

// ExecOptions carries optional execution provenance for a single statement:
// Purpose is a free-form reason (e.g. "interactive", "metadata"), Origin is
// the machine-readable user/app classification. The zero value means
// "unattributed" — identical to the pre-P4 behaviour, so every existing call
// site is unaffected.
//
// freeze-exception (v6 kernel freeze): P4 execution provenance would otherwise
// be re-invented per host (each product inventing its own purpose/origin
// fields). This is additive and zero-value compatible: SQLDriver.Execute's
// signature is untouched, no driver changes, no behaviour change when unused.
type ExecOptions struct {
	Purpose string
	Origin  ExecutionOrigin
}

// IsZero reports whether opts carries no attribution (the pre-P4 state).
func (o ExecOptions) IsZero() bool {
	return o.Purpose == "" && o.Origin == OriginUnspecified
}

type execOptionsKey struct{}

// WithExecOptions returns a ctx carrying opts. Prefer SQLExecDriver or the
// package-level ExecuteWithOptions helper over calling this directly; it exists
// so provenance can cross the SQLDriver.Execute boundary unchanged.
func WithExecOptions(ctx context.Context, opts ExecOptions) context.Context {
	return context.WithValue(ctx, execOptionsKey{}, opts)
}

// ExecOptionsFromContext returns the provenance attached to ctx, or the zero
// ExecOptions when none was set.
func ExecOptionsFromContext(ctx context.Context) ExecOptions {
	if ctx == nil {
		return ExecOptions{}
	}
	opts, _ := ctx.Value(execOptionsKey{}).(ExecOptions)
	return opts
}

// SQLExecDriver is an optional capability: a driver that accepts execution
// provenance natively instead of reading it back from the context. Drivers that
// do not implement it keep working through the context fallback in
// ExecuteWithOptions below.
type SQLExecDriver interface {
	SQLDriver
	ExecuteWithOptions(ctx context.Context, opts ExecOptions, query string, args ...Value) (*QueryResult, error)
}

// ExecuteWithOptions runs query with execution provenance attached. It
// dispatches to SQLExecDriver.ExecuteWithOptions when the driver implements it,
// and otherwise stashes opts on the context and calls the plain Execute — so
// provenance crosses the unchanged SQLDriver.Execute boundary without widening
// it. Zero opts takes the plain path with no context allocation.
func ExecuteWithOptions(ctx context.Context, d SQLDriver, opts ExecOptions, query string, args ...Value) (*QueryResult, error) {
	if d == nil {
		return nil, ErrNotSupported
	}
	if opts.IsZero() {
		return d.Execute(ctx, query, args...)
	}
	if full, ok := d.(SQLExecDriver); ok {
		return full.ExecuteWithOptions(ctx, opts, query, args...)
	}
	return d.Execute(WithExecOptions(ctx, opts), query, args...)
}
