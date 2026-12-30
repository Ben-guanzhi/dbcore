package dbcore

import (
	"context"
	"errors"
	"testing"
)

// purposeDriver is a plain SQLDriver: it records the provenance it sees on the
// context. The embedded SQLDriver supplies the remaining methods (never called
// here), so the fake stays minimal instead of re-implementing the whole
// interface.
type purposeDriver struct {
	SQLDriver
	ctxOpts ExecOptions
	calls   int
}

func (d *purposeDriver) Execute(ctx context.Context, query string, args ...Value) (*QueryResult, error) {
	d.calls++
	d.ctxOpts = ExecOptionsFromContext(ctx)
	return &QueryResult{}, nil
}

// purposeOptsDriver implements the optional SQLExecDriver capability: it reads
// provenance from the method argument, not from the context.
type purposeOptsDriver struct {
	purposeDriver
	got ExecOptions
}

func (d *purposeOptsDriver) ExecuteWithOptions(ctx context.Context, opts ExecOptions, query string, args ...Value) (*QueryResult, error) {
	d.calls++
	d.got = opts
	return &QueryResult{}, nil
}

// TestExecPurpose pins the P4 execution-provenance contract:
//  1. SQLExecDriver receives ExecOptions natively;
//  2. a plain SQLDriver still receives them via context;
//  3. zero options take the plain path and leave the context untouched;
//  4. the wire literals stay byte-identical to the L0 schema enum.
func TestExecPurpose(t *testing.T) {
	ctx := context.Background()

	t.Run("wire literals match L0 schema enum", func(t *testing.T) {
		if OriginUser != "user" {
			t.Fatalf("OriginUser = %q, want \"user\" (workspace-spec schema/session.schema.json)", OriginUser)
		}
		if OriginApp != "app" {
			t.Fatalf("OriginApp = %q, want \"app\" (workspace-spec schema/session.schema.json)", OriginApp)
		}
		if OriginUnspecified != "" {
			t.Fatalf("OriginUnspecified = %q, want empty zero value", OriginUnspecified)
		}
	})

	t.Run("implementing driver receives options directly", func(t *testing.T) {
		d := &purposeOptsDriver{}
		want := ExecOptions{Purpose: "metadata", Origin: OriginApp}
		if _, err := ExecuteWithOptions(ctx, d, want, "SELECT 1"); err != nil {
			t.Fatalf("ExecuteWithOptions: %v", err)
		}
		if d.calls != 1 {
			t.Fatalf("ExecuteWithOptions called %d times, want 1", d.calls)
		}
		if d.got != want {
			t.Fatalf("driver got %+v, want %+v", d.got, want)
		}
		if d.ctxOpts != (ExecOptions{}) {
			t.Fatalf("native path must not consult ctx, ctx carries %+v", d.ctxOpts)
		}
	})

	t.Run("plain driver reads options from context", func(t *testing.T) {
		d := &purposeDriver{}
		want := ExecOptions{Purpose: "interactive", Origin: OriginUser}
		if _, err := ExecuteWithOptions(ctx, d, want, "SELECT 1"); err != nil {
			t.Fatalf("ExecuteWithOptions: %v", err)
		}
		if d.calls != 1 {
			t.Fatalf("Execute called %d times, want 1", d.calls)
		}
		if d.ctxOpts != want {
			t.Fatalf("ctx carries %+v, want %+v", d.ctxOpts, want)
		}
	})

	t.Run("zero options stay zero-value compatible", func(t *testing.T) {
		d := &purposeDriver{}
		if _, err := ExecuteWithOptions(ctx, d, ExecOptions{}, "SELECT 1"); err != nil {
			t.Fatalf("ExecuteWithOptions: %v", err)
		}
		if d.ctxOpts != (ExecOptions{}) {
			t.Fatalf("zero opts must leave ctx clean, got %+v", d.ctxOpts)
		}
		if ExecOptionsFromContext(ctx) != (ExecOptions{}) {
			t.Fatal("ctx must not be mutated by a zero-opts call")
		}
		if !(ExecOptions{}).IsZero() {
			t.Fatal("zero ExecOptions must report IsZero")
		}
	})

	t.Run("nil driver fails with ErrNotSupported", func(t *testing.T) {
		_, err := ExecuteWithOptions(ctx, nil, ExecOptions{Origin: OriginUser}, "SELECT 1")
		if !errors.Is(err, ErrNotSupported) {
			t.Fatalf("err = %v, want ErrNotSupported", err)
		}
	})

	t.Run("round trip through context", func(t *testing.T) {
		want := ExecOptions{Purpose: "export", Origin: OriginApp}
		got := ExecOptionsFromContext(WithExecOptions(ctx, want))
		if got != want {
			t.Fatalf("round trip %+v, want %+v", got, want)
		}
		if got := ExecOptionsFromContext(context.Background()); got != (ExecOptions{}) {
			t.Fatalf("unattributed ctx yields %+v, want zero", got)
		}
	})
}
